/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Leaving the pull path without taking the address away from what still names it.
//
// `Managed` -> `Unmanaged` used to be immediate: the mode changed, the storage and the node agent went,
// and the in-cluster address stopped answering. But that address is named by rendered manifests all
// over the cluster, and those move to the upstream registry only as the operator re-renders each
// module's release, one at a time. Until then they name an address that answers nothing — the
// platform's own included, so the one component able to rewrite those references is itself unable to
// pull, and the cluster has no way back without hand-editing an image reference.
//
// So the two halves are separated. Withdrawing the ADDRESS is immediate: the ConfigMap goes at once,
// and from then on renders name what `deckhouse-registry` names. The drain points that secret at the
// configured upstream only once the module's check has accepted it and every node pulls from it.
// Until then the secret keeps naming the in-cluster address, which the module keeps serving, and
// D8RegistryDrainWaitsForUpstream says why. There are two ways on: the upstream passes the check,
// which the controller keeps retrying, or the user asks for `Managed` again with one that works.
// Withdrawing the SERVICE waits until nothing names the in-cluster address any more, and in between
// the module keeps serving the configuration it was managing with, which the RegistryConfig resource
// still carries.
//
// The deliberate consequence is that `Unmanaged` is reached when the drain finishes rather than when
// the ModuleConfig is written, so a cluster runs the module's components while its ModuleConfig says
// `Unmanaged`. Hence the metrics and the alerts to say why. The alternative is a documented outage of
// minutes on a routine configuration change.
//
// NOT covered: disabling the module outright (`enabled: false`) instead of asking for `Unmanaged`.
// Then there is no release to render from and helm removes everything in one pass, so the window is
// back. The way through is to reach `Unmanaged` first and let the drain finish.
package v2

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	v1meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	registry_primary "github.com/deckhouse/deckhouse/go_lib/registry/apis/primary"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	registry_helpers "github.com/deckhouse/deckhouse/go_lib/registry/helpers"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

const (
	// DrainSecretName marks a drain in progress and keeps its counters.
	//
	// In a secret rather than in values, because values do not survive a restart of the module and this
	// state has to: a drain lasts minutes, an operator restart takes seconds, and forgetting mid-drain
	// would tear the registry down under the workloads still pulling from it — the exact failure this
	// hook exists to prevent. Its existence is also what the global registry discovery watches: while
	// it is there, that hook takes the cluster's registry from `deckhouse-registry`, which this hook
	// points at the destination (global-hooks/discovery/deckhouse_registry.go).
	//
	// It holds no configuration and no credentials: a drain serves the RegistryConfig resource as it
	// is. A record written by an earlier release also carries the configuration with its credentials,
	// or a destination beside it; the first write of this release replaces the data with the record
	// alone.
	//
	// Written and removed by this hook, never by helm: helm renders from values, and the whole point of
	// this record is to outlive them.
	DrainSecretName = "registry-drain"

	// DrainReferencesMetric is how many workloads still name the in-cluster registry.
	DrainReferencesMetric = "d8_registry_drain_references"

	// DrainSecondsMetric is how long the drain has been going on.
	DrainSecondsMetric = "d8_registry_drain_seconds"

	// DrainWaitingUpstreamMetric is 1 while the drain keeps the in-cluster address because the
	// configured upstream is not one to send the cluster to yet, with the reason as a label.
	DrainWaitingUpstreamMetric = "d8_registry_drain_waiting_upstream"

	// registryIdentitySecretName is where the cluster records which registry it belongs to.
	//
	// Spelled out rather than imported from the module that renders it: this module deliberately shares
	// no code with that one.
	registryIdentitySecretName = "deckhouse-registry"

	drainSnapName                 = "drain-record"
	registryIdentitySnapName      = "registry-identity"
	registryConfigSnapName        = "registry-config-resource"
	imageAddressPublishedSnapName = "image-address-published"
	drainLayoutsSnapName          = "drain-layouts"
	drainNodesSnapName            = "drain-nodes"
	drainMetricGroup              = "registry_drain"

	// referenceExamples is how many names are logged and no more. The count is the decision; the names
	// are there to make an alert actionable, and a list of sixteen in a log line is neither.
	referenceExamples = 5
)

// Why a drain keeps the in-cluster address: the `reason` label of DrainWaitingUpstreamMetric, which
// D8RegistryDrainWaitsForUpstream explains one by one.
const (
	// waitNoUpstream: no upstream is configured. Air-gap is asked for or in effect, or the cluster was
	// installed without one, and there is no registry to go back to.
	waitNoUpstream = "no_upstream"

	// waitNotProbed: the controller has not checked the upstream of this configuration yet.
	waitNotProbed = "not_probed"

	// waitProbeFailed: it has, and the upstream did not pass.
	waitProbeFailed = "probe_failed"

	// waitNotConverged: the upstream passed, and not every node pulls from it yet.
	waitNotConverged = "not_converged"

	// waitAddressNotPublished: the drain began while the in-cluster image address was not published, and
	// `deckhouse-registry` names the in-cluster registry (identityPostponed). Renders still resolve
	// images through that secret, so it is not repointed, and the address is never published during a
	// drain, so this does not clear by itself: the way out is Managed until the address is published.
	waitAddressNotPublished = "address_not_published"
)

// drainRecord is what survives a restart.
type drainRecord struct {
	// AddressPublished records that the in-cluster image address had been published on a pass of
	// this drain: image references named it, and `deckhouse-registry` was no longer what renders
	// resolve images through, so the drain may point that secret at its destination (see
	// identityAction).
	//
	// Kept rather than read off the ConfigMap on every pass, because the release withdraws the
	// ConfigMap right after the pass that starts the drain, while the destination may be accepted on a
	// later one. Read off the ConfigMap alone, that pass would postpone the restore for good, and the
	// drain would leave `deckhouse-registry` naming the in-cluster address for as long as nothing
	// else rewrote it. A cluster still on the previous implementation never had the address published,
	// so for it this stays false and the restore stays postponed, as it has to.
	AddressPublished bool `json:"addressPublished,omitempty"`

	// StartedAt is when the user asked to leave, and what the alert measures from.
	StartedAt time.Time `json:"startedAt"`

	// ZeroScans counts consecutive scans that found nothing. Two are required rather than one: a
	// Deployment re-rendered onto the upstream registry has its old pods for a moment longer, and a
	// scan that lands in that moment sees a clean cluster that is not yet clean.
	ZeroScans int `json:"zeroScans"`

	// Finished records that the withdrawal has been decided and only the render that removes the
	// components is outstanding.
	//
	// Without it the whole thing loops. The configuration a drain serves is the RegistryConfig
	// resource, and that resource is rendered from the values this hook writes — so it outlives the
	// decision by exactly one render. A hook pass landing in that gap sees `Unmanaged` plus a resource
	// that says `Managed`, reads it as "still serving", and starts the drain over.
	Finished bool `json:"finished,omitempty"`

	// LastZeroAt is when the last empty scan was counted, and it is what makes "two scans" mean time
	// rather than repetition. This hook runs on a schedule AND before every render of the module, and a
	// drain changes the values on every pass — so two passes can land seconds apart, which is exactly
	// the width of the gap between one module release being rendered and the next. Two zeroes inside
	// that gap would prove nothing at all.
	LastZeroAt time.Time `json:"lastZeroAt,omitempty"`
}

// quietGap is how far apart two empty scans have to be before they count as two.
//
// Half a minute: the gap being guarded against is a single module release's render, which is shorter
// than that, while the platform as a whole needs dozens of renders to move.
const quietGap = 30 * time.Second

var _ = sdk.RegisterFunc(
	&go_hook.HookConfig{
		// Before the hook that resolves the configuration, which reads the decision made here.
		OnBeforeHelm: &go_hook.OrderedConfig{Order: 9},
		Queue:        "/modules/registry/v2",
		Schedule: []go_hook.ScheduleConfig{
			{
				// Every minute, and the scan itself runs only while a drain is in progress — the check
				// before it is one read of this module's own values. A drain lasts minutes, so a minute
				// of granularity costs at most one extra minute of the module serving an address nobody
				// needs, which is the harmless direction. The same minute is how soon a drain waiting
				// for its upstream notices the nodes have converged on it.
				Name:    "registry-drain",
				Crontab: "* * * * *",
			},
		},
		Kubernetes: []go_hook.KubernetesConfig{
			{
				Name:       drainSnapName,
				ApiVersion: "v1",
				Kind:       "Secret",
				NameSelector: &types.NameSelector{
					MatchNames: []string{DrainSecretName},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				FilterFunc: filterDrainSecret,
			},
			{
				// The cluster's registry identity, watched so that restoring it happens once and only
				// when it has to. Its `address` is the whole question: while this module manages a
				// cluster that was bootstrapped into it, that field names the in-cluster registry and
				// nothing anywhere else remembers the upstream.
				Name:       registryIdentitySnapName,
				ApiVersion: "v1",
				Kind:       "Secret",
				NameSelector: &types.NameSelector{
					MatchNames: []string{registryIdentitySecretName},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				FilterFunc: filterRegistryIdentity,
			},
			{
				// Watched for its own existence, which is the cluster's record that image
				// references have moved to the in-cluster address — published only once every
				// node's agent is applying the layout it was given. See `imageAddressState.switched`.
				Name:       imageAddressPublishedSnapName,
				ApiVersion: "v1",
				Kind:       "ConfigMap",
				NameSelector: &types.NameSelector{
					MatchNames: []string{ImageAddressConfigMapName},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
					return obj.GetName(), nil
				},
			},
			{
				// The resolved configuration as the controller has it, which is what a drain serves.
				// Watched rather than reconstructed: the ModuleConfig it came from has already been
				// changed by the time this hook needs it. With the controller's verdict on its upstream,
				// which decides whether the drain has somewhere to go, and a change of which is worth
				// a pass at once.
				Name:       registryConfigSnapName,
				ApiVersion: "deckhouse.io/v1alpha1",
				Kind:       "RegistryConfig",
				NameSelector: &types.NameSelector{
					MatchNames: []string{registryv1alpha1.SingletonName},
				},
				FilterFunc: filterRegistryConfigResource,
			},
			{
				// Every node's layout, and below every node: whether they all pull from the configured
				// upstream, which is when a drain may send the cluster there (see checkDestination).
				// Read on the passes a drain runs anyway, so a change here is no reason for a pass.
				Name:                         drainLayoutsSnapName,
				ApiVersion:                   registryv1alpha1.GroupVersion.String(),
				Kind:                         "RegistryNode",
				ExecuteHookOnEvents:          ptr.To(false),
				ExecuteHookOnSynchronization: ptr.To(false),
				FilterFunc:                   filterDrainLayout,
			},
			{
				Name:                         drainNodesSnapName,
				ApiVersion:                   "v1",
				Kind:                         "Node",
				ExecuteHookOnEvents:          ptr.To(false),
				ExecuteHookOnSynchronization: ptr.To(false),
				FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
					return obj.GetName(), nil
				},
			},
		},
	},
	dependency.WithExternalDependencies(handleDrain),
)

// drainSecret is the record as the snapshot keeps it, by the name of the secret it was read from.
type drainSecret struct {
	Name   string `json:"name"`
	Record []byte `json:"record,omitempty"`
}

func filterDrainSecret(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var secret v1core.Secret
	if err := sdk.FromUnstructured(obj, &secret); err != nil {
		return nil, fmt.Errorf("converting the drain secret: %w", err)
	}

	return drainSecret{Name: secret.Name, Record: secret.Data[drainRecordKey]}, nil
}

// drainRecordKey is the key the record is kept under, and the only key of the secret.
const drainRecordKey = "record"

func filterRegistryConfigResource(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	return keptRegistryConfig(obj)
}

// keptRegistryConfig is the resource as the drain keeps it: the spec, which a drain serves, the uid
// the layouts of this Managed period are stamped with, the generation, and the controller's verdict on
// the upstream.
//
// The rest of the status is left out, and so are the condition's timestamps: the controller rewrites
// them, and every rewrite would be a pass of this hook for nothing.
func keptRegistryConfig(obj *unstructured.Unstructured) (registryv1alpha1.RegistryConfig, error) {
	var resource registryv1alpha1.RegistryConfig
	if err := sdk.FromUnstructured(obj, &resource); err != nil {
		return resource, fmt.Errorf("converting the registry configuration: %w", err)
	}

	kept := registryv1alpha1.RegistryConfig{
		ObjectMeta: v1meta.ObjectMeta{Name: resource.Name, UID: resource.UID, Generation: resource.Generation},
		Spec:       resource.Spec,
	}
	if condition := apimeta.FindStatusCondition(resource.Status.Conditions,
		registryv1alpha1.ConditionUpstreamValid); condition != nil {
		kept.Status.Conditions = []v1meta.Condition{{
			Type:               condition.Type,
			Status:             condition.Status,
			Reason:             condition.Reason,
			Message:            condition.Message,
			ObservedGeneration: condition.ObservedGeneration,
		}}
	}

	return kept, nil
}

// drainLayout is a node's layout as a drain reads it: what the image address goes by, and the
// address of the upstream backend without credentials, nil when the layout has none.
type drainLayout struct {
	nodeConvergence

	Upstream *registryv1alpha1.Endpoint `json:"upstream,omitempty"`
}

func filterDrainLayout(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var node registryv1alpha1.RegistryNode
	if err := sdk.FromUnstructured(obj, &node); err != nil {
		return nil, fmt.Errorf("converting the registry node: %w", err)
	}

	layout := drainLayout{nodeConvergence: convergenceOf(&node)}
	if upstream := registry_primary.NodeUpstream(&node.Spec); upstream != nil {
		layout.Upstream = &upstream.Endpoint
	}

	return layout, nil
}

func handleDrain(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	values := accessor(input)
	current := values.Get()

	if !current.Enabled {
		// The previous implementation owns the cluster: nothing of ours is on the pull path, so there is
		// nothing that could be taken away from anything.
		return finishDrain(input, values, current, "the current implementation is not active")
	}

	parsed, err := readSettings(input)
	if err != nil {
		// The settings are unreadable. Left exactly as it is rather than guessed at: every outcome here
		// is a change to what the cluster pulls through.
		return fmt.Errorf("reading the settings: %w", err)
	}

	mode := parsed.Mode
	if mode == "" {
		mode = string(registryv1alpha1.ModeManaged)
	}

	record, err := readDrainRecord(input)
	if err != nil {
		return err
	}

	if mode == string(registryv1alpha1.ModeManaged) {
		// Managing again — either it never stopped, or a drain was interrupted by the user changing
		// their mind. Nothing has to be torn down in either case.
		return finishDrain(input, values, current, "the module manages the pull path")
	}

	if record == nil {
		// The snapshot says there is no drain. Confirmed against the API before believing it, because
		// the snapshot is an informer and an informer is empty for a moment after the module starts —
		// and a module restarts mid-drain routinely, since the platform moving its own image reference
		// off the in-cluster registry is what restarts it.
		//
		// Without that confirmation the record is rewritten mid-drain. Nothing breaks, because a fresh
		// record still keeps the registry serving — but the clock the alert measures from and the count
		// of quiet scans both go back to zero, so a drain that never finishes could restart its way out
		// of being reported.
		record, err = existingDrainRecord(ctx, dc)
		if err != nil {
			return err
		}
	}

	resource, err := liveRegistryConfig(ctx, input, dc)
	if err != nil {
		return err
	}
	captured, err := capturedConfig(resource)
	if err != nil {
		return err
	}
	if captured != nil && captured.Mode != string(registryv1alpha1.ModeManaged) {
		// A resource that says `Unmanaged` describes a module that was not serving anything, so there is
		// nothing to drain. Flattened to "no configuration" here rather than checked again below: one
		// answer to "was this module on the pull path" is easier to keep right than two.
		captured = nil
	}

	if record != nil && !record.Finished && captured == nil {
		if current.Drain == nil || current.Drain.Config == nil {
			// A drain in progress, and nothing to serve it from: a restart, with values gone. Taken as
			// "nothing to serve", it would render the module `Unmanaged` and remove the registry under the
			// workloads still naming it, so the pass fails instead and the release stays as it is.
			return fmt.Errorf("the registry module is leaving the pull path, and the RegistryConfig it serves " +
				"from is gone: set the module to Managed again to keep the in-cluster registry, then Unmanaged " +
				"once it is back")
		}

		// The resource went, or stopped saying `Managed`, under a drain this process is serving: a hand
		// edit. What was served is still in values, and serving it again renders the resource back, so
		// the drain goes on. The controller checks the re-rendered resource from the start, and the
		// destination waits for that (checkDestination).
		captured = current.Drain.Config
		resource = nil
	}

	// Scanned only when the answer can change anything: a decided withdrawal is waiting for a render,
	// not for the cluster, and there is nothing to count for a drain that has not started.
	count, examples := -1, []string(nil)
	if record != nil && !record.Finished {
		var scanErr error
		count, examples, scanErr = scanReferences(ctx, dc)
		if scanErr != nil {
			// Unknown is not zero. A scan that could not be made says nothing about what still needs the
			// address, and the only harmful action available here is tearing the registry down, so the
			// drain continues on the last thing that was known.
			input.Logger.Warn("cannot tell what still needs the in-cluster registry, so the drain continues",
				"error", scanErr.Error())
			count, examples = -1, nil
		}
	}

	step, next, reason := nextDrainStep(record, captured != nil, count, time.Now().UTC())

	switch step {
	case drainForget:
		return finishDrain(input, values, current, reason)

	case drainWithdrawn:
		// Nothing to do but stay out of the way of the render that finishes this.
		if current.Drain != nil {
			current.Drain = nil
			values.Set(current)
		}
		input.MetricsCollector.Expire(drainMetricGroup)

		return nil

	case drainWithdraw:
		input.Logger.Info("the module leaves the pull path", "reason", reason,
			"draining", drainedFor(record))
		if err := writeDrainRecord(input, next); err != nil {
			return err
		}
		if current.Drain != nil {
			current.Drain = nil
			values.Set(current)
		}
		input.MetricsCollector.Expire(drainMetricGroup)

		return nil
	}

	// What is served is the resource as it is, on every pass: it is rendered from these values, so
	// serving it changes nothing, and the controller keeps acting on, and probing, the configuration it
	// already has. Serving is what `Managed` means, and the drain is a cluster that has been asked to
	// stop and has not finished stopping. Every template gates on this one value, so saying it here is
	// what keeps the storage, the controller and the node agent in place without a second gate in each
	// of them.
	served := *captured
	served.Mode = string(registryv1alpha1.ModeManaged)

	// Noted on every serving pass, before the release takes the ConfigMap away (see
	// drainRecord.AddressPublished).
	next.AddressPublished = next.AddressPublished || theClusterRendersTheInClusterAddress(input)

	// The destination, before anything is asked to move towards it.
	waiting, err := leaveForTheUpstream(input, resource, served.Primary.Upstream, next.AddressPublished)
	if err != nil {
		return err
	}

	if record == nil {
		input.Logger.Info(
			"asked to leave the pull path; the in-cluster registry keeps serving until nothing needs it",
			"address", registry_const.Host, "references", count)
	} else if count != 0 {
		input.Logger.Info("still serving the in-cluster registry while the platform moves off it",
			"references", count,
			"examples", strings.Join(examples, ", "),
			"draining", drainedFor(record))
	}

	if err := writeDrainRecord(input, next); err != nil {
		return err
	}

	current.Drain = &DrainState{
		Active:     true,
		References: count,
		StartedAt:  next.StartedAt.Format(time.RFC3339),
		Config:     &served,
	}
	values.Set(current)

	publishDrainMetrics(input, count, time.Since(next.StartedAt), waiting)

	return nil
}

// drainStep is what has to happen to a drain, and the four of them are the whole state machine.
type drainStep int

const (
	// drainServe keeps the in-cluster registry up and serving from the RegistryConfig resource.
	drainServe drainStep = iota

	// drainWithdraw stops serving and remembers that it happened, so the render that removes the
	// components cannot be mistaken for the module still managing.
	drainWithdraw

	// drainWithdrawn is the wait for that render. Nothing is served and nothing is decided again.
	drainWithdrawn

	// drainForget removes the record: either it was never needed, or its work is done.
	drainForget
)

// nextDrainStep is the whole decision, kept away from the reads and writes around it.
//
// `serving` says that there is a configuration to serve: the RegistryConfig resource, saying
// `Managed`. `count` is how many workloads still need the in-cluster registry, or -1 when that could
// not be established — and -1 is not zero: an unknown must never end a drain, because the only harmful
// action available here is taking a registry away from something that is still pulling from it.
func nextDrainStep(
	record *drainRecord,
	serving bool,
	count int,
	now time.Time,
) (drainStep, *drainRecord, string) {
	if record == nil {
		if !serving {
			return drainForget, nil, "the module was not serving the pull path"
		}
		// Started even when the scan found nothing, and finished on the next pass if it stays that way.
		// Starting costs one secret and one extra minute of serving; not starting because a single scan
		// came back empty is how a cluster mid-render loses the address under it.
		return drainServe, &drainRecord{StartedAt: now}, ""
	}

	if record.Finished {
		if !serving {
			// The release has removed the resource, so there is nothing left to be confused by.
			return drainForget, nil, "the withdrawal is complete"
		}
		return drainWithdrawn, record, "waiting for the release to remove the components"
	}

	next := *record
	switch {
	case count > 0:
		// Progress, or a workload that has just appeared. Either way the count of consecutive empty
		// scans is no longer consecutive.
		next.ZeroScans = 0
		next.LastZeroAt = time.Time{}

	case count == 0 && (next.LastZeroAt.IsZero() || now.Sub(next.LastZeroAt) >= quietGap):
		next.ZeroScans++
		next.LastZeroAt = now

		// A count of -1 falls through both: an unknown is neither, and the counter stands still.
	}

	if next.ZeroScans >= zeroScansToFinish {
		next.Finished = true
		return drainWithdraw, &next, "nothing needs the in-cluster registry any more"
	}

	return drainServe, &next, ""
}

// drainedFor is how long a drain has been going on, for a log line. Empty for one that starts now.
func drainedFor(record *drainRecord) string {
	if record == nil {
		return "0s"
	}

	return time.Since(record.StartedAt).Round(time.Second).String()
}

// zeroScansToFinish is how many consecutive empty scans end a drain. See drainRecord.ZeroScans.
const zeroScansToFinish = 2

// finishDrain removes the record and the state, and says in the log why.
//
// Idempotent on purpose: it is the answer to every path that is not "still draining", and those paths
// are the common case — a cluster that never left `Managed` reaches this on every reconciliation.
func finishDrain(
	input *go_hook.HookInput,
	values helpers.ValuesAccessor[Values],
	current Values,
	because string,
) error {
	if current.Drain != nil {
		current.Drain = nil
		values.Set(current)
	}

	input.MetricsCollector.Expire(drainMetricGroup)

	record, err := readDrainRecord(input)
	if err != nil {
		return err
	}
	if record == nil {
		return nil
	}

	input.Logger.Info("removing the drain record", "reason", because)
	input.PatchCollector.Delete("v1", "Secret", "d8-system", DrainSecretName)

	return nil
}

// readDrainRecord is the record from the snapshot, nil when there is none.
//
// Picked by name as well as by the binding's selector, which not every client applies: the module's
// other secrets in the namespace hold no record.
func readDrainRecord(input *go_hook.HookInput) (*drainRecord, error) {
	found, err := helpers.SnapshotToList[drainSecret](input, drainSnapName)
	if err != nil {
		return nil, fmt.Errorf("reading the drain record: %w", err)
	}

	var raw []byte
	for i := range found {
		if found[i].Name == DrainSecretName {
			raw = found[i].Record
		}
	}
	if len(raw) == 0 {
		// Absent is the ordinary case, not a failure.
		return nil, nil
	}

	var record drainRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("decoding the drain record: %w", err)
	}

	return &record, nil
}

// existingDrainRecord reads the record straight from the API, for the moment when the informer behind
// the snapshot has not caught up. Absent is not an error: on almost every cluster there is no drain.
func existingDrainRecord(ctx context.Context, dc dependency.Container) (*drainRecord, error) {
	client, err := dc.GetK8sClient()
	if err != nil {
		return nil, fmt.Errorf("getting the kubernetes client: %w", err)
	}

	secret, err := client.CoreV1().Secrets("d8-system").Get(ctx, DrainSecretName, v1meta.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading the drain record: %w", err)
	}

	raw := secret.Data[drainRecordKey]
	if len(raw) == 0 {
		return nil, nil
	}

	var record drainRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("decoding the drain record: %w", err)
	}

	return &record, nil
}

// writeDrainRecord writes the secret with the record as its only key. Updated whole rather than
// patched, so what a record of an earlier release kept beside it, credentials included, goes with the
// first write.
func writeDrainRecord(input *go_hook.HookInput, record *drainRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encoding the drain record: %w", err)
	}

	secret := &v1core.Secret{
		TypeMeta: v1meta.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: v1meta.ObjectMeta{
			Name:      DrainSecretName,
			Namespace: "d8-system",
			Labels: map[string]string{
				"heritage": "deckhouse",
				"module":   "registry",
			},
		},
		Data: map[string][]byte{drainRecordKey: raw},
	}

	object, err := sdk.ToUnstructured(secret)
	if err != nil {
		return fmt.Errorf("converting the drain secret: %w", err)
	}

	input.PatchCollector.CreateOrUpdate(object)
	return nil
}

// liveRegistryConfig is the RegistryConfig resource, nil when there is none.
//
// From the snapshot, and confirmed against the API when the snapshot is empty, for the reason
// existingDrainRecord is: the informer is empty for a moment after the module starts. Believed then,
// the drain has nothing to serve, the module renders `Unmanaged`, and helm removes the registry in the
// middle of the drain.
func liveRegistryConfig(
	ctx context.Context, input *go_hook.HookInput, dc dependency.Container,
) (*registryv1alpha1.RegistryConfig, error) {
	if resource, err := helpers.SnapshotToSingle[registryv1alpha1.RegistryConfig](
		input, registryConfigSnapName); err == nil {
		return &resource, nil
	}

	return existingRegistryConfig(ctx, dc)
}

// existingRegistryConfig reads the RegistryConfig resource straight from the API, kept as the snapshot
// keeps it. Absent is not an error, and neither is a cluster without the kind.
func existingRegistryConfig(ctx context.Context, dc dependency.Container) (*registryv1alpha1.RegistryConfig, error) {
	client, err := dc.GetK8sClient()
	if err != nil {
		return nil, fmt.Errorf("getting the kubernetes client: %w", err)
	}

	object, err := client.Dynamic().Resource(registryv1alpha1.GroupVersion.WithResource("registryconfigs")).
		Get(ctx, registryv1alpha1.SingletonName, v1meta.GetOptions{})
	switch {
	case apierrors.IsNotFound(err), apimeta.IsNoMatchError(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading the registry configuration: %w", err)
	}

	resource, err := keptRegistryConfig(object)
	if err != nil {
		return nil, err
	}

	return &resource, nil
}

// capturedConfig is the configuration a drain serves: the resource's spec as this module's
// configuration, nil without the resource.
func capturedConfig(resource *registryv1alpha1.RegistryConfig) (*RegistryConfig, error) {
	if resource == nil {
		// No resource means nothing was being served.
		return nil, nil
	}

	// Through JSON rather than field by field, because what a drain has to serve is this module's
	// resolved configuration and the two are the same document — the resource is rendered from it
	// field by field. A credential reference, which the resource's spec never carries, is dropped.
	raw, err := json.Marshal(resource.Spec)
	if err != nil {
		return nil, fmt.Errorf("encoding the registry configuration: %w", err)
	}

	var config RegistryConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, fmt.Errorf("decoding the registry configuration: %w", err)
	}

	// An `auth` with nothing in it, which a hand edit can leave, is dropped, so that what a drain serves
	// is the configuration the module resolved: the node configuration is built from it, and an empty
	// `auth` there is a different document, which would run bashible on every node at the start of every
	// drain.
	if upstream := config.Primary.Upstream; upstream != nil {
		upstream.Auth = credentialsOrNone(upstream.Auth)
		for i := range upstream.Mirrors {
			upstream.Mirrors[i].Auth = credentialsOrNone(upstream.Mirrors[i].Auth)
		}
	}

	return &config, nil
}

// credentialsOrNone is nil for credentials with nothing in them.
func credentialsOrNone(auth *ConfigAuth) *ConfigAuth {
	if auth == nil || (auth.Username == "" && auth.Password == "" && auth.Auth == "") {
		return nil
	}

	return auth
}

// leaveForTheUpstream points `deckhouse-registry` at the configured upstream once it is a destination,
// and returns why it is not one yet, for the metric: empty when nothing waits on it.
//
// Asked only when a restore is due, on every serving pass: a secret that already names another
// registry waits on no upstream. A restore postponed is reported as a wait of its own: nothing in this
// drain can end it, and without the reason it would hold the withdrawal with no word but
// D8RegistryDrainStuck, whose advice is about workloads.
func leaveForTheUpstream(
	input *go_hook.HookInput,
	resource *registryv1alpha1.RegistryConfig,
	upstream *ConfigUpstream,
	rendersInCluster bool,
) (string, error) {
	switch identityAction(currentRegistryIdentity(input), rendersInCluster) {
	case identityLeaveAlone:
		return "", nil

	case identityPostponed:
		input.Logger.Warn("the drain keeps the in-cluster registry: it began before the in-cluster image "+
			"address was published, and image references still resolve through deckhouse-registry",
			"reason", waitAddressNotPublished,
			"help", "ask for Managed, wait for the ConfigMap d8-system/"+ImageAddressConfigMapName+
				", then ask for Unmanaged again; see the D8RegistryDrainWaitsForUpstream alert")
		return waitAddressNotPublished, nil
	}

	layouts, err := helpers.SnapshotToList[drainLayout](input, drainLayoutsSnapName)
	if err != nil {
		return "", fmt.Errorf("reading the node layouts: %w", err)
	}
	nodes, err := helpers.SnapshotToList[string](input, drainNodesSnapName)
	if err != nil {
		return "", fmt.Errorf("reading the nodes: %w", err)
	}

	check := checkDestination(resource, nodes, layouts)
	if check.Wait != "" {
		input.Logger.Warn("the drain keeps the in-cluster registry: the configured upstream is not one to send the cluster to yet",
			"reason", check.Wait, "detail", check.Detail,
			"help", "see the D8RegistryDrainWaitsForUpstream alert, or ask for Managed again")
		return check.Wait, nil
	}

	return "", restoreRegistryIdentity(input, upstream)
}

// destinationCheck is the verdict on the configured upstream as a drain's destination. Wait is one of
// the wait reasons, empty when the upstream is the destination, and Detail says the same in words.
type destinationCheck struct {
	Wait   string
	Detail string
}

// checkDestination decides whether a drain may send the cluster to the configured upstream: only once
// the module's check has accepted it and every node pulls from it.
//
// The nodes may pull from another upstream: a configured one that fails its probe leaves them on the
// last one that passed, and the node agent authenticates to that one alone. A cluster sent to the
// configured upstream then re-pulls its control plane images from a host the agents pass through
// without credentials. Nor does the drain leave for the one held: it may be the very registry the
// user is moving away from. It waits instead, and the module keeps serving.
//
// The condition is enough to tell an accepted upstream: the controller probes an upstream only when
// it changed (unchangedUpstream in the controller's layout reconciler), so `True` at the current
// generation means this upstream with these credentials passed, and an outage of the registry since
// does not reset it. `True` for `AirGap` is no upstream at all. The controller sets the condition once
// it has written the layouts, not once the agents applied them, hence the nodes are checked as the
// image address checks them on the way in (convergence), and so is the upstream every layout names,
// for layouts read before the controller rewrote them.
//
// Mirrors are not compared: the controller does not probe them, and RegistryMirror objects are laid
// out apart from the upstream.
//
// Without the resource, which a drain serves back after a hand edit, there is no verdict to go by.
func checkDestination(
	resource *registryv1alpha1.RegistryConfig, nodes []string, layouts []drainLayout,
) destinationCheck {
	if resource == nil {
		return destinationCheck{Wait: waitNotProbed, Detail: "the RegistryConfig is being rendered again"}
	}

	upstream := resource.Spec.Primary.Upstream
	if upstream == nil || upstream.Host == "" {
		return destinationCheck{Wait: waitNoUpstream, Detail: "no upstream is configured"}
	}

	condition := apimeta.FindStatusCondition(resource.Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
	switch {
	case condition == nil:
		return destinationCheck{Wait: waitNotProbed, Detail: "the controller has not checked the upstream yet"}
	case condition.ObservedGeneration != resource.Generation:
		return destinationCheck{Wait: waitNotProbed, Detail: fmt.Sprintf(
			"the controller has checked generation %d of the configuration, not %d",
			condition.ObservedGeneration, resource.Generation)}
	case condition.Status != v1meta.ConditionTrue:
		return destinationCheck{Wait: waitProbeFailed, Detail: condition.Reason + ": " + condition.Message}
	case condition.Reason != registryv1alpha1.ReasonProbed:
		return destinationCheck{Wait: waitNotProbed, Detail: "the upstream was not probed: " + condition.Reason}
	}

	byNode := make(map[string]drainLayout, len(layouts))
	converging := make([]nodeConvergence, 0, len(layouts))
	for _, layout := range layouts {
		byNode[layout.Name] = layout
		converging = append(converging, layout.nodeConvergence)
	}

	if state := convergence(string(resource.UID), nodes, converging); !state.switched() {
		return destinationCheck{Wait: waitNotConverged, Detail: state.blockedReason()}
	}

	want := upstream.Endpoint.DeepCopy()
	want.Auth = nil
	var elsewhere []string
	for _, name := range nodes {
		if !equality.Semantic.DeepEqual(byNode[name].Upstream, want) {
			elsewhere = append(elsewhere, name)
		}
	}
	if len(elsewhere) > 0 {
		sort.Strings(elsewhere)
		return destinationCheck{Wait: waitNotConverged, Detail: fmt.Sprintf(
			"%d of %d nodes are laid out for another upstream than %s; waiting for %s",
			len(elsewhere), len(nodes), upstream.Host+upstream.Path, namedExamples(elsewhere))}
	}

	return destinationCheck{}
}

// publishDrainMetrics reports a serving pass. `waiting` is why the drain keeps the in-cluster address,
// empty when nothing waits on the upstream; only one reason is ever reported, since the group is
// expired first.
func publishDrainMetrics(input *go_hook.HookInput, references int, elapsed time.Duration, waiting string) {
	input.MetricsCollector.Expire(drainMetricGroup)

	// A negative count means the scan failed, and a gauge cannot say "unknown". Reported as the
	// duration alone: the alert is about a drain that does not end, and a drain whose scans keep failing
	// is exactly that.
	if references >= 0 {
		input.MetricsCollector.Set(DrainReferencesMetric, float64(references), nil,
			metrics.WithGroup(drainMetricGroup))
	}

	input.MetricsCollector.Set(DrainSecondsMetric, elapsed.Seconds(), nil,
		metrics.WithGroup(drainMetricGroup))

	if waiting != "" {
		input.MetricsCollector.Set(DrainWaitingUpstreamMetric, 1, map[string]string{"reason": waiting},
			metrics.WithGroup(drainMetricGroup))
	}
}

// scanReferences counts the workloads that still name the in-cluster registry.
//
// Listed on demand rather than watched. A watch on every pod in the cluster would be paid for
// permanently, by every cluster, to answer a question that only matters during the minutes after a
// mode change — and this hook checks its own values before scanning, so a cluster that is not draining
// pays nothing at all.
//
// Both running pods and the templates of what creates them are counted, and the templates are the more
// important half: a Deployment that has not been re-rendered will create a pod naming the old address
// the moment the current one restarts, long after the pod list looks clean.
//
// Only the platform's own namespaces. Those references come from Deckhouse renders, so those are the
// namespaces they are in; a workload of the user's that hardcodes the in-cluster address would keep the
// module serving forever, which is what the alert is for rather than something to wait on silently.
func scanReferences(ctx context.Context, dc dependency.Container) (int, []string, error) {
	client, err := dc.GetK8sClient()
	if err != nil {
		return 0, nil, fmt.Errorf("getting the kubernetes client: %w", err)
	}

	var found []string
	note := func(kind, namespace, name string) {
		found = append(found, fmt.Sprintf("%s %s/%s", kind, namespace, name))
	}

	pods, err := client.CoreV1().Pods("").List(ctx, v1meta.ListOptions{})
	if err != nil {
		return 0, nil, fmt.Errorf("listing pods: %w", err)
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if platformNamespace(pod.Namespace) && podCouldStillPull(pod) {
			note("pod", pod.Namespace, pod.Name)
		}
	}

	deployments, err := client.AppsV1().Deployments("").List(ctx, v1meta.ListOptions{})
	if err != nil {
		return 0, nil, fmt.Errorf("listing deployments: %w", err)
	}
	for i := range deployments.Items {
		item := &deployments.Items[i]
		if platformNamespace(item.Namespace) && namesInClusterRegistry(&item.Spec.Template.Spec) {
			note("deployment", item.Namespace, item.Name)
		}
	}

	daemonSets, err := client.AppsV1().DaemonSets("").List(ctx, v1meta.ListOptions{})
	if err != nil {
		return 0, nil, fmt.Errorf("listing daemonsets: %w", err)
	}
	for i := range daemonSets.Items {
		item := &daemonSets.Items[i]
		if platformNamespace(item.Namespace) && namesInClusterRegistry(&item.Spec.Template.Spec) {
			note("daemonset", item.Namespace, item.Name)
		}
	}

	statefulSets, err := client.AppsV1().StatefulSets("").List(ctx, v1meta.ListOptions{})
	if err != nil {
		return 0, nil, fmt.Errorf("listing statefulsets: %w", err)
	}
	for i := range statefulSets.Items {
		item := &statefulSets.Items[i]
		if platformNamespace(item.Namespace) && namesInClusterRegistry(&item.Spec.Template.Spec) {
			note("statefulset", item.Namespace, item.Name)
		}
	}

	cronJobs, err := client.BatchV1().CronJobs("").List(ctx, v1meta.ListOptions{})
	if err != nil {
		return 0, nil, fmt.Errorf("listing cronjobs: %w", err)
	}
	for i := range cronJobs.Items {
		item := &cronJobs.Items[i]
		spec := &item.Spec.JobTemplate.Spec.Template.Spec
		if platformNamespace(item.Namespace) && namesInClusterRegistry(spec) {
			note("cronjob", item.Namespace, item.Name)
		}
	}

	examples := found
	if len(examples) > referenceExamples {
		examples = examples[:referenceExamples]
	}

	return len(found), examples, nil
}

// registryIdentity is the part of the cluster identity that decides whether it has to be restored.
type registryIdentity struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

func filterRegistryIdentity(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var secret v1core.Secret
	if err := sdk.FromUnstructured(obj, &secret); err != nil {
		return nil, fmt.Errorf("converting the registry identity: %w", err)
	}

	return registryIdentity{Name: secret.Name, Address: string(secret.Data["address"])}, nil
}

// currentRegistryIdentity reads what the cluster currently says about which registry it belongs to.
//
// Absent is an answer rather than a failure: a cluster mid-bootstrap has no such secret yet, and there is
// nothing there to restore.
//
// Picked by name as well as by the binding's selector, which not every client applies: the module's
// other secrets in the namespace must not be read as the cluster's registry.
func currentRegistryIdentity(input *go_hook.HookInput) *registryIdentity {
	found, err := helpers.SnapshotToList[registryIdentity](input, registryIdentitySnapName)
	if err != nil {
		return nil
	}
	for i := range found {
		if found[i].Name == registryIdentitySecretName {
			return &found[i]
		}
	}

	return nil
}

// identityDecision is what to do about the cluster's recorded registry on a serving pass.
type identityDecision int

const (
	// identityLeaveAlone: the address is not this module's to change. Either it already names
	// somewhere else — an operator's edit is not overruled — or there is no secret at all, which
	// is what a cluster mid-bootstrap looks like.
	identityLeaveAlone identityDecision = iota

	// identityPostponed: the address is this module's to change, and it is too early to change it.
	identityPostponed

	// identityRestore: write the upstream, so a withdrawal has somewhere to move to, once there is one
	// (see checkDestination).
	identityRestore
)

// identityAction decides between them.
//
// `rendersInCluster` is the half that was missing, and the whole reason this is a function rather
// than a condition: the in-cluster address in the secret does not by itself mean this module put
// it there. The previous implementation writes the same address, so on a cluster migrating from it
// this looked like "a cluster bootstrapped into the module, ready to be given a destination" while
// it was really "a cluster whose every render still resolves images through this secret, and whose
// nodes have no way to reach the upstream yet".
func identityAction(identity *registryIdentity, rendersInCluster bool) identityDecision {
	if identity == nil || identity.Address != registry_const.Host {
		return identityLeaveAlone
	}
	if !rendersInCluster {
		return identityPostponed
	}

	return identityRestore
}

// theClusterRendersTheInClusterAddress answers whether the pull path has finished changing hands.
//
// Read off the ConfigMap the address hook publishes, because that object IS the cluster's record
// of the answer: it appears only when every node's agent is applying the layout it was given, and
// it is sticky by design. So its presence means image references already name the in-cluster
// address, and the `deckhouse-registry` secret has stopped being what renders resolve images
// through — which is precisely the condition under which that secret may be repointed.
//
// Absent is a no, including on a cluster where it is absent because this module never published
// it. Such a cluster is one where every render still reads the secret, which is the case where
// repointing it does the most damage.
func theClusterRendersTheInClusterAddress(input *go_hook.HookInput) bool {
	_, err := helpers.SnapshotToSingle[string](input, imageAddressPublishedSnapName)
	return err == nil
}

// restoreRegistryIdentity points the cluster at the upstream the drain leaves for: the configured one,
// with the credentials the configuration gives for it.
//
// This is what makes `Unmanaged` reachable on a cluster bootstrapped INTO this module: there the
// installer writes the in-cluster registry into `deckhouse-registry`, so the upstream exists only in
// this module's configuration — which the user has to empty in order to ask for `Unmanaged`. So the
// module restores what the installer overwrote, from the configuration it was serving, being the one
// removing itself from the path and already holding the credentials.
//
// Written on every serving pass while the secret names the in-cluster address, rather than once. The
// platform re-renders from this, and nothing can move off the in-cluster registry until it points
// elsewhere; and the deckhouse module renders this secret from the global values, so a render from
// values taken before the write puts the in-cluster address back. The next pass writes it again, and
// the global registry discovery follows the secret.
//
// Idempotent by its own condition rather than by a flag, so an operator editing the secret by hand
// afterwards is not overruled. That condition cannot say WHEN, though, and the caller adds the other
// half: the in-cluster address is also what the previous implementation writes, so on a cluster
// migrating from it this reads as "something to do" while the nodes still pull through that
// implementation's proxy — where pointing them at the upstream names a host they have nothing for.
func restoreRegistryIdentity(input *go_hook.HookInput, upstream *ConfigUpstream) error {
	credentials, err := upstreamCredentials(upstream)
	if err != nil {
		return err
	}

	encode := func(value string) string { return base64.StdEncoding.EncodeToString([]byte(value)) }
	data := map[string]interface{}{
		"address": encode(upstream.Host),
		"path":    encode(upstream.Path),
		// Lower-cased, because the two spellings belong to different schemas: the module's own
		// configuration says `HTTPS`, and the global values this lands in accept `http` or `https` only.
		// The wrong spelling fails the values schema of a global hook, which wedges the main queue.
		"scheme": encode(strings.ToLower(schemeOrDefault(upstream.Scheme))),
		// The registry as anything outside the cluster sees it, which from here on is the upstream.
		"imagesRegistry": encode(upstream.Host + upstream.Path),
		// And where the controller inside the cluster fetches from. The same, now that the module is
		// leaving: there is no in-cluster registry to prefer any more.
		"fetchRegistry":     encode(upstream.Host + upstream.Path),
		".dockerconfigjson": base64.StdEncoding.EncodeToString(credentials),
		// Removed rather than left, when the upstream needs no authority of its own. What is in there now
		// is the authority of the in-cluster registry, and verifying a public upstream against it fails
		// every pull — a leftover that is worse than an absence.
		"ca": nil,
	}
	if upstream.CA != "" {
		data["ca"] = encode(upstream.CA)
	}

	patch := map[string]interface{}{"data": data}

	input.Logger.Info("pointing the cluster at the upstream the module leaves the pull path for",
		"registry", upstream.Host+upstream.Path)
	input.PatchCollector.PatchWithMerge(patch, "v1", "Secret", "d8-system", registryIdentitySecretName)

	return nil
}

// upstreamCredentials builds the credentials document in the form kubelet and every out-of-cluster
// caller expect, keyed by the host they will be asked for.
//
// Built by the shared helper rather than by hand: it normalises the host, and a document keyed by a host
// spelled differently from the one in the image reference is silently ignored by kubelet — a failure that
// looks like missing credentials rather than like a mismatch.
func upstreamCredentials(upstream *ConfigUpstream) ([]byte, error) {
	username, password := "", ""
	if auth := upstream.Auth; auth != nil {
		username, password = auth.Username, auth.Password

		if auth.Auth != "" {
			// A pre-encoded pair, which is what a user who typed `auth` directly gave us. It wins over a
			// username and a password beside it, as in Auth.Encoded: that is what the nodes were given
			// and what the recorded digests are taken over, and a hand edit of the resource can leave
			// both. Split rather than passed through, because the helper encodes the pair itself, and
			// one without a colon is no credentials, as Auth.BasicCredentials reads it, rather than the
			// pair beside it.
			decoded, err := base64.StdEncoding.DecodeString(auth.Auth)
			if err != nil {
				return nil, fmt.Errorf("decoding the upstream credentials: %w", err)
			}
			username, password = "", ""
			if user, pass, found := strings.Cut(string(decoded), ":"); found {
				username, password = user, pass
			}
		}
	}

	document, err := registry_helpers.DockerCfgFromCreds(username, password, upstream.Host)
	if err != nil {
		return nil, fmt.Errorf("building the upstream credentials: %w", err)
	}

	return document, nil
}

func schemeOrDefault(scheme string) string {
	if scheme == "" {
		return "HTTPS"
	}

	return scheme
}

// podCouldStillPull reports whether this pod could still have to fetch from the in-cluster registry.
//
// Naming the address is not the same as needing it. A container that has already started holds its image
// in the node's content store, and a restart of it does not go back to a registry — unless its pull
// policy is `Always`, which is the one case where every start is a fetch. So what has to be waited on is
// a container that names the address AND either has not started yet, or will fetch again when it does.
//
// This is the difference between a withdrawal that completes and one that hangs. A rollout stuck for
// reasons of its own keeps the superseded pod alive; that pod names the in-cluster address and pulled
// it long ago, so waiting on it would hold the module on the pull path for as long as the rollout is
// stuck — and any stuck rollout anywhere in the cluster would do the same.
//
// What is still waited on, deliberately: anything not yet started. A pod pulling right now is the case
// the whole mechanism exists for.
func podCouldStillPull(pod *v1core.Pod) bool {
	started := make(map[string]bool, len(pod.Spec.Containers)+len(pod.Spec.InitContainers))
	for _, statuses := range [][]v1core.ContainerStatus{
		pod.Status.ContainerStatuses,
		pod.Status.InitContainerStatuses,
		pod.Status.EphemeralContainerStatuses,
	} {
		for i := range statuses {
			status := &statuses[i]
			started[status.Name] = status.State.Running != nil || status.State.Terminated != nil
		}
	}

	needs := func(container *v1core.Container) bool {
		if !strings.HasPrefix(container.Image, registry_const.Host+"/") {
			return false
		}
		if container.ImagePullPolicy == v1core.PullAlways {
			return true
		}

		return !started[container.Name]
	}

	for i := range pod.Spec.Containers {
		if needs(&pod.Spec.Containers[i]) {
			return true
		}
	}
	for i := range pod.Spec.InitContainers {
		if needs(&pod.Spec.InitContainers[i]) {
			return true
		}
	}
	for i := range pod.Spec.EphemeralContainers {
		common := v1core.Container(pod.Spec.EphemeralContainers[i].EphemeralContainerCommon)
		if needs(&common) {
			return true
		}
	}

	return false
}

// platformNamespace answers whether a namespace is one Deckhouse renders into.
func platformNamespace(namespace string) bool {
	return namespace == "kube-system" || strings.HasPrefix(namespace, "d8-")
}

// namesInClusterRegistry answers whether anything in a pod specification pulls from the in-cluster
// registry.
//
// The storage and the controller of this module are excluded by their namespace being asked about
// somewhere else — they pull from the upstream registry, not from themselves. Everything a pod can pull
// is checked, including init containers: the platform's own Deployment names the in-cluster address in
// one of those, which makes it the reference easiest to miss.
func namesInClusterRegistry(spec *v1core.PodSpec) bool {
	prefix := registry_const.Host + "/"

	for i := range spec.Containers {
		if strings.HasPrefix(spec.Containers[i].Image, prefix) {
			return true
		}
	}
	for i := range spec.InitContainers {
		if strings.HasPrefix(spec.InitContainers[i].Image, prefix) {
			return true
		}
	}
	for i := range spec.EphemeralContainers {
		if strings.HasPrefix(spec.EphemeralContainers[i].Image, prefix) {
			return true
		}
	}

	return false
}
