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

package v2

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	v1core "k8s.io/api/core/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	v1meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kjson "k8s.io/apimachinery/pkg/util/json"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/modules/038-registry/crds/crdschema"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// TestADrainStartsEvenWhenTheFirstScanIsEmpty is the case that decides whether this is worth having.
//
// The user asks for `Unmanaged`, and at that instant a scan can easily come back empty — the platform's
// own references live in Deployments that are about to be re-rendered, and a scan landing between two
// renders sees a clean cluster. Ending there is the old behaviour, which leaves the platform naming a
// registry that no longer exists and workloads unable to pull.
func TestADrainStartsEvenWhenTheFirstScanIsEmpty(t *testing.T) {
	now := time.Now().UTC()

	step, record, done := nextDrainStep(nil, true, 0, now)

	require.NotNil(t, record, "a drain has to start: %s", done)
	assert.Equal(t, drainServe, step)
	assert.Equal(t, 0, record.ZeroScans, "the first pass counts as nothing observed yet")
	assert.Equal(t, now, record.StartedAt)
}

// TestADrainNeedsTwoEmptyScansToFinish is about the same window from the other side: one empty scan is
// not proof, two consecutive ones are enough.
func TestADrainNeedsTwoEmptyScansToFinish(t *testing.T) {
	now := time.Now().UTC()
	started := &drainRecord{StartedAt: now.Add(-2 * time.Minute)}

	step, first, done := nextDrainStep(started, true, 0, now)
	require.NotNil(t, first, "one empty scan must not end it: %s", done)
	assert.Equal(t, drainServe, step)
	assert.Equal(t, 1, first.ZeroScans)

	// A gap later, because two scans have to be two moments — see quietGap.
	step, second, done := nextDrainStep(first, true, 0, now.Add(quietGap))
	assert.Equal(t, drainWithdraw, step, "two consecutive empty scans end it")
	require.NotNil(t, second)
	assert.True(t, second.Finished, "and the record remembers it, or the drain starts over")
	assert.Contains(t, done, "nothing needs the in-cluster registry")
}

// TestAReferenceThatComesBackResetsTheCount covers a render that puts a workload back onto the
// in-cluster address after an empty scan — a rollback, or a module converging late. The counter has to
// be consecutive to mean anything.
func TestAReferenceThatComesBackResetsTheCount(t *testing.T) {
	now := time.Now().UTC()
	record := &drainRecord{StartedAt: now, ZeroScans: 1}

	step, next, done := nextDrainStep(record, true, 3, now)

	require.NotNil(t, next, "the drain continues: %s", done)
	assert.Equal(t, drainServe, step)
	assert.Equal(t, 0, next.ZeroScans)
}

// TestAFailedScanKeepsTheDrainGoing is the fail-safe direction, spelled out as a test because the
// harmful action is available here and cheap to take by accident. A scan that could not be made
// reports -1, and -1 must never be read as "nothing references it".
func TestAFailedScanKeepsTheDrainGoing(t *testing.T) {
	now := time.Now().UTC()
	record := &drainRecord{StartedAt: now, ZeroScans: 1}

	step, next, done := nextDrainStep(record, true, -1, now)

	require.NotNil(t, next, "an unknown count must not end a drain: %s", done)
	assert.Equal(t, drainServe, step)
	assert.Equal(t, 1, next.ZeroScans,
		"an unknown count is neither progress nor a reference, so the counter stands still")
}

// TestNothingToDrainWhenTheModuleWasNotServing keeps `Unmanaged` immediate on the clusters where it
// always was: enabled, never used. Those must not grow a secret and a minute of waiting.
func TestNothingToDrainWhenTheModuleWasNotServing(t *testing.T) {
	step, record, done := nextDrainStep(nil, false, 0, time.Now().UTC())

	assert.Equal(t, drainForget, step)
	assert.Nil(t, record)
	assert.Contains(t, done, "not serving")
}

// TestAFinishedDrainDoesNotStartItselfAgain is the loop the record carries `Finished` for.
//
// The configuration a drain serves is the RegistryConfig resource, and that resource is rendered from
// the values this hook writes — so it outlives the decision by exactly one render. A pass landing in
// that gap sees `Unmanaged` plus a resource saying `Managed`. Read as "still serving", it starts the
// drain over and the module never leaves the pull path — `startedAt` moving on every pass while
// nothing in the cluster references the registry at all.
func TestAFinishedDrainDoesNotStartItselfAgain(t *testing.T) {
	now := time.Now().UTC()
	withdrawn := &drainRecord{StartedAt: now.Add(-5 * time.Minute), Finished: true}

	// The render has not happened yet, so the resource is still there.
	step, kept, why := nextDrainStep(withdrawn, true, 0, now)
	assert.Equal(t, drainWithdrawn, step, "a decided withdrawal is not a reason to serve again: %s", why)
	require.NotNil(t, kept)
	assert.True(t, kept.Finished)

	// And once it has, the record has nothing left to protect against.
	step, gone, why := nextDrainStep(withdrawn, false, 0, now)
	assert.Equal(t, drainForget, step, why)
	assert.Nil(t, gone)
}

// TestWhatCountsAsNamingTheInClusterRegistry is a test about the prefix, because that is where this
// can be wrong in both directions: missing an init container leaves a reference behind and takes the
// address away from it, and matching too broadly keeps a module serving forever.
func TestWhatCountsAsNamingTheInClusterRegistry(t *testing.T) {
	inCluster := registry_const.Host + "/system/deckhouse:v1"
	upstream := "registry.deckhouse.io/deckhouse/ee:v1"

	cases := []struct {
		name  string
		spec  v1core.PodSpec
		names bool
	}{
		{
			name:  "a container",
			spec:  v1core.PodSpec{Containers: []v1core.Container{{Image: inCluster}}},
			names: true,
		},
		{
			// The reference easiest to miss: the platform's Deployment names the in-cluster registry
			// in `init-downloaded-modules`, so patching only the main container leaves the pod in
			// Init:ImagePullBackOff.
			name:  "an init container",
			spec:  v1core.PodSpec{InitContainers: []v1core.Container{{Image: inCluster}}},
			names: true,
		},
		{
			name: "an ephemeral container",
			spec: v1core.PodSpec{EphemeralContainers: []v1core.EphemeralContainer{{
				EphemeralContainerCommon: v1core.EphemeralContainerCommon{Image: inCluster},
			}}},
			names: true,
		},
		{
			name:  "the upstream registry",
			spec:  v1core.PodSpec{Containers: []v1core.Container{{Image: upstream}}},
			names: false,
		},
		{
			// A host that merely starts with the same characters is a different registry, and reading it
			// as ours would keep the module serving an address nobody asked it to.
			name: "a host that only looks like it",
			spec: v1core.PodSpec{Containers: []v1core.Container{
				{Image: registry_const.Host + ".example.com/system/deckhouse:v1"},
			}},
			names: false,
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.names, namesInClusterRegistry(&test.spec))
		})
	}
}

// TestAPodThatHasAlreadyPulledDoesNotHoldTheWithdrawal is the rule that decides whether a withdrawal
// can finish at all.
//
// A rollout stuck for reasons of its own keeps the superseded ReplicaSet's pod alive: it names the
// in-cluster address, pulled it long ago and serves nothing. Waiting on such a pod would hold the
// module on the pull path for as long as the rollout is stuck, and any stuck rollout anywhere in the
// cluster would do the same.
func TestAPodThatHasAlreadyPulledDoesNotHoldTheWithdrawal(t *testing.T) {
	image := registry_const.Host + "/system/deckhouse@sha256:abc"

	running := &v1core.Pod{
		Spec: v1core.PodSpec{Containers: []v1core.Container{
			{Name: "trickster", Image: image, ImagePullPolicy: v1core.PullIfNotPresent},
		}},
		Status: v1core.PodStatus{ContainerStatuses: []v1core.ContainerStatus{
			{Name: "trickster", State: v1core.ContainerState{Running: &v1core.ContainerStateRunning{}}},
		}},
	}
	assert.False(t, podCouldStillPull(running),
		"a started container holds its image on the node, so it will not go back to the registry")

	// The case the whole mechanism exists for: a pod that has not started yet is pulling now.
	pulling := running.DeepCopy()
	pulling.Status.ContainerStatuses = []v1core.ContainerStatus{{
		Name:  "trickster",
		State: v1core.ContainerState{Waiting: &v1core.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
	}}
	assert.True(t, podCouldStillPull(pulling), "a container that has not started still needs the registry")

	// And `Always` means every start is a fetch, started or not — the platform's own Deployment uses it.
	always := running.DeepCopy()
	always.Spec.Containers[0].ImagePullPolicy = v1core.PullAlways
	assert.True(t, podCouldStillPull(always), "with Always, a restart fetches again")

	// An init container that has finished is finished; one that has not, is not.
	initDone := &v1core.Pod{
		Spec: v1core.PodSpec{InitContainers: []v1core.Container{
			{Name: "init", Image: image, ImagePullPolicy: v1core.PullIfNotPresent},
		}},
		Status: v1core.PodStatus{InitContainerStatuses: []v1core.ContainerStatus{
			{Name: "init", State: v1core.ContainerState{
				Terminated: &v1core.ContainerStateTerminated{ExitCode: 0},
			}},
		}},
	}
	assert.False(t, podCouldStillPull(initDone))

	// A pod on the upstream registry is nothing to do with this either way.
	upstream := &v1core.Pod{Spec: v1core.PodSpec{Containers: []v1core.Container{
		{Name: "c", Image: "registry.deckhouse.io/deckhouse/ee:v1"},
	}}}
	assert.False(t, podCouldStillPull(upstream))
}

// TestTheWithdrawalGivesTheClusterSomewhereToGo is the finding this exists for, in the form of a test.
//
// A cluster bootstrapped INTO this module has the in-cluster registry written into
// `deckhouse-registry` — address, path, credentials, all of it — and the upstream then lives in exactly
// one place: this module's configuration, which has to be emptied to ask for `Unmanaged`. Without this,
// every container specification in the cluster goes on naming the in-cluster registry with nowhere to
// move to, because the platform's own registry address WAS the in-cluster one.
func TestTheWithdrawalGivesTheClusterSomewhereToGo(t *testing.T) {
	upstream := &ConfigUpstream{
		Scheme: "HTTPS",
		Host:   "registry.deckhouse.io",
		Path:   "/deckhouse/ee",
		Auth:   &ConfigAuth{Username: "license-token", Password: "secret"},
	}

	credentials, err := upstreamCredentials(upstream)
	require.NoError(t, err)

	var document struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	require.NoError(t, json.Unmarshal(credentials, &document))

	entry, ok := document.Auths["registry.deckhouse.io"]
	require.True(t, ok, "the credentials have to be keyed by the host that will be asked for: %s", credentials)
	pair, err := base64.StdEncoding.DecodeString(entry.Auth)
	require.NoError(t, err)
	assert.Equal(t, "license-token:secret", string(pair))
}

// TestCredentialsGivenAlreadyEncodedAreNotEncodedTwice covers the other form the user can type: `auth`
// instead of a username and a password. Encoded again, it becomes credentials for nobody.
func TestCredentialsGivenAlreadyEncodedAreNotEncodedTwice(t *testing.T) {
	pair := base64.StdEncoding.EncodeToString([]byte("robot$ci:token"))

	credentials, err := upstreamCredentials(&ConfigUpstream{
		Host: "harbor.example.com",
		Auth: &ConfigAuth{Auth: pair},
	})
	require.NoError(t, err)

	var document struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	require.NoError(t, json.Unmarshal(credentials, &document))
	decoded, err := base64.StdEncoding.DecodeString(document.Auths["harbor.example.com"].Auth)
	require.NoError(t, err)
	assert.Equal(t, "robot$ci:token", string(decoded))
}

// TestTheEncodedFormWinsAsItDoesForTheNodes: a hand edit of the resource can leave an `auth` beside a
// username and a password. The nodes are given `auth` (Auth.Encoded), so the cluster leaving for the
// upstream has to be given it too, and not the pair beside it, which nothing authenticates with.
func TestTheEncodedFormWinsAsItDoesForTheNodes(t *testing.T) {
	// base64("username:password").
	const pair = "dXNlcm5hbWU6cGFzc3dvcmQ="

	tests := []struct {
		name string
		auth *ConfigAuth
		want string
	}{{
		name: "both forms",
		auth: &ConfigAuth{Username: "license-token", Password: "dh-test-secret-0123456789abcdef", Auth: pair},
		want: "username:password",
	}, {
		name: "a password beside the encoded form",
		auth: &ConfigAuth{Password: "dh-test-secret-0123456789abcdef", Auth: pair},
		want: "username:password",
	}, {
		// base64("test-value"): no colon, so no pair, and not the pair beside it either, as
		// Auth.BasicCredentials reads it.
		name: "an encoded form that holds no pair",
		auth: &ConfigAuth{Username: "license-token", Password: "dh-test-secret-0123456789abcdef", Auth: "dGVzdC12YWx1ZQ=="},
		want: "",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			credentials, err := upstreamCredentials(&ConfigUpstream{Host: "harbor.example.com", Auth: tt.auth})
			require.NoError(t, err)

			var document struct {
				Auths map[string]struct {
					Auth string `json:"auth"`
				} `json:"auths"`
			}
			require.NoError(t, json.Unmarshal(credentials, &document))
			require.Contains(t, document.Auths, "harbor.example.com")
			decoded, err := base64.StdEncoding.DecodeString(document.Auths["harbor.example.com"].Auth)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(decoded))
		})
	}
}

// TestAnUpstreamWithNoCredentialsIsStillADestination: a public registry needs none, and a document with
// an empty entry is what says so.
func TestAnUpstreamWithNoCredentialsIsStillADestination(t *testing.T) {
	credentials, err := upstreamCredentials(&ConfigUpstream{Host: "registry.example.com", Path: "/public"})

	require.NoError(t, err)
	assert.Contains(t, string(credentials), "registry.example.com")
}

// TestTheSchemeIsWrittenAsTheGlobalValuesAcceptIt is a one-word test for an easy mistake: the module's
// configuration says `HTTPS`, the global values accept `http` or `https`, and writing the first
// spelling fails a global hook and wedges the main queue for every module.
func TestTheSchemeIsWrittenAsTheGlobalValuesAcceptIt(t *testing.T) {
	assert.Equal(t, "https", strings.ToLower(schemeOrDefault("HTTPS")))
	assert.Equal(t, "https", strings.ToLower(schemeOrDefault("")), "an unset scheme is HTTPS, not empty")
	assert.Equal(t, "http", strings.ToLower(schemeOrDefault("HTTP")))
}

// TestWhichNamespacesAreScanned records the scope, which is a deliberate limit rather than an
// oversight: the references being waited on come from Deckhouse renders.
func TestWhichNamespacesAreScanned(t *testing.T) {
	assert.True(t, platformNamespace("d8-system"))
	assert.True(t, platformNamespace("d8-monitoring"))
	assert.True(t, platformNamespace("kube-system"), "control-plane static pods are mirrored here")
	assert.False(t, platformNamespace("default"),
		"a workload of the user's that hardcodes the address is what the alert is for, not what the "+
			"withdrawal waits on")
}

// TestTheScanFindsEveryKindThatCanRecreateAPod is the coverage test for the list of kinds. A pod that
// is missed loses its registry; a controller that is missed re-creates the pod after the registry is
// gone, which is worse because it happens later.
func TestTheScanFindsEveryKindThatCanRecreateAPod(t *testing.T) {
	ctx := context.Background()
	// A fresh mocked container per test: it holds a fake cluster, and one shared between tests would
	// make the count depend on what ran before it.
	dc := dependency.NewMockedContainer()
	client, err := dc.GetK8sClient()
	require.NoError(t, err)

	image := registry_const.Host + "/system/deckhouse:v1"
	spec := v1core.PodSpec{Containers: []v1core.Container{{Name: "c", Image: image}}}
	meta := func(name string) v1meta.ObjectMeta {
		return v1meta.ObjectMeta{Name: name, Namespace: "d8-monitoring"}
	}

	// No status, so no container has started: a pod that still has to pull, which is what is waited on.
	_, err = client.CoreV1().Pods("d8-monitoring").Create(ctx,
		&v1core.Pod{ObjectMeta: meta("grafana"), Spec: spec}, v1meta.CreateOptions{})
	require.NoError(t, err)
	_, err = client.AppsV1().Deployments("d8-monitoring").Create(ctx,
		&appsv1.Deployment{ObjectMeta: meta("grafana"), Spec: appsv1.DeploymentSpec{
			Template: v1core.PodTemplateSpec{Spec: spec},
		}}, v1meta.CreateOptions{})
	require.NoError(t, err)
	_, err = client.AppsV1().DaemonSets("d8-monitoring").Create(ctx,
		&appsv1.DaemonSet{ObjectMeta: meta("node-exporter"), Spec: appsv1.DaemonSetSpec{
			Template: v1core.PodTemplateSpec{Spec: spec},
		}}, v1meta.CreateOptions{})
	require.NoError(t, err)
	_, err = client.AppsV1().StatefulSets("d8-monitoring").Create(ctx,
		&appsv1.StatefulSet{ObjectMeta: meta("prometheus"), Spec: appsv1.StatefulSetSpec{
			Template: v1core.PodTemplateSpec{Spec: spec},
		}}, v1meta.CreateOptions{})
	require.NoError(t, err)
	_, err = client.BatchV1().CronJobs("d8-monitoring").Create(ctx,
		&batchv1.CronJob{ObjectMeta: meta("cleanup"), Spec: batchv1.CronJobSpec{
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{
				Template: v1core.PodTemplateSpec{Spec: spec},
			}},
		}}, v1meta.CreateOptions{})
	require.NoError(t, err)

	// And one outside the scanned namespaces, which must not hold a withdrawal open.
	_, err = client.CoreV1().Pods("default").Create(ctx,
		&v1core.Pod{
			ObjectMeta: v1meta.ObjectMeta{Name: "mine", Namespace: "default"},
			Spec:       spec,
		}, v1meta.CreateOptions{})
	require.NoError(t, err)

	count, examples, err := scanReferences(ctx, dc)
	require.NoError(t, err)
	assert.Equal(t, 5, count, "one of each kind in a platform namespace, and nothing from default")
	assert.Len(t, examples, 5)
}

// TestARestartDoesNotRestartTheDrain covers the informer warm-up race directly.
//
// A module restarts mid-drain routinely — the platform moving its own image reference off the in-cluster
// registry is what restarts it — and for a moment after that the snapshot behind the record is empty.
// A pass landing there rewrites the record, taking the alert clock and the quiet-scan counter back to
// zero with it.
func TestARestartDoesNotRestartTheDrain(t *testing.T) {
	ctx := context.Background()
	dc := dependency.NewMockedContainer()
	client, err := dc.GetK8sClient()
	require.NoError(t, err)

	started := time.Date(2026, 8, 21, 13, 54, 42, 0, time.UTC)
	raw, err := json.Marshal(drainRecord{StartedAt: started, ZeroScans: 1})
	require.NoError(t, err)

	_, err = client.CoreV1().Secrets("d8-system").Create(ctx, &v1core.Secret{
		ObjectMeta: v1meta.ObjectMeta{Name: DrainSecretName, Namespace: "d8-system"},
		Data:       map[string][]byte{drainRecordKey: raw},
	}, v1meta.CreateOptions{})
	require.NoError(t, err)

	found, err := existingDrainRecord(ctx, dc)
	require.NoError(t, err)
	require.NotNil(t, found, "the record is in the cluster, so an empty snapshot must not be believed")
	assert.Equal(t, started, found.StartedAt, "the clock the alert measures has to survive a restart")
	assert.Equal(t, 1, found.ZeroScans)
}

// TestARestartDoesNotLoseWhatIsServed is the same race for the configuration: with the snapshot of
// the RegistryConfig empty and nothing to confirm it against, the drain would have nothing to serve,
// the module would render `Unmanaged`, and helm would remove the registry mid-drain. Read from the API,
// it is kept as the snapshot keeps it, without the timestamps the controller rewrites.
func TestARestartDoesNotLoseWhatIsServed(t *testing.T) {
	ctx := context.Background()
	dc := dependency.NewMockedContainer()

	absent, err := existingRegistryConfig(ctx, dc)
	require.NoError(t, err)
	assert.Nil(t, absent, "no resource is no configuration, not a failure")

	client, err := dc.GetK8sClient()
	require.NoError(t, err)
	resource := &registryv1alpha1.RegistryConfig{
		TypeMeta:   v1meta.TypeMeta{APIVersion: registryv1alpha1.GroupVersion.String(), Kind: "RegistryConfig"},
		ObjectMeta: v1meta.ObjectMeta{Name: registryv1alpha1.SingletonName, UID: "registry-config-current", Generation: 3},
		Spec: registryv1alpha1.RegistryConfigSpec{
			Mode: registryv1alpha1.ModeManaged,
			Primary: registryv1alpha1.PrimarySource{Upstream: &registryv1alpha1.Upstream{Endpoint: registryv1alpha1.Endpoint{
				Scheme: "HTTPS", Host: "registry.deckhouse.io", Path: "/deckhouse/ee",
			}}},
		},
		Status: registryv1alpha1.RegistryConfigStatus{Conditions: []v1meta.Condition{{
			Type:               registryv1alpha1.ConditionUpstreamValid,
			Status:             v1meta.ConditionTrue,
			Reason:             registryv1alpha1.ReasonProbed,
			ObservedGeneration: 3,
			LastTransitionTime: v1meta.Now(),
		}}},
	}
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(resource)
	require.NoError(t, err)
	_, err = client.Dynamic().Resource(registryv1alpha1.GroupVersion.WithResource("registryconfigs")).
		Create(ctx, &unstructured.Unstructured{Object: object}, v1meta.CreateOptions{})
	require.NoError(t, err)

	found, err := existingRegistryConfig(ctx, dc)
	require.NoError(t, err)
	require.NotNil(t, found, "the resource is in the cluster, so an empty snapshot must not be believed")
	assert.Equal(t, "registry.deckhouse.io", found.Spec.Primary.Upstream.Host)
	assert.Equal(t, int64(3), found.Generation)
	require.Len(t, found.Status.Conditions, 1)
	assert.Equal(t, registryv1alpha1.ReasonProbed, found.Status.Conditions[0].Reason)
	assert.True(t, found.Status.Conditions[0].LastTransitionTime.IsZero())
}

// TestNoRecordIsNotAnError keeps the ordinary case ordinary: almost every cluster has no drain, and the
// absence must not turn a reconciliation into a failure.
func TestNoRecordIsNotAnError(t *testing.T) {
	found, err := existingDrainRecord(context.Background(), dependency.NewMockedContainer())

	require.NoError(t, err)
	assert.Nil(t, found)
}

// TestTheScanIsEmptyOnceEverythingMoved is the other end: the state the withdrawal is waiting for has
// to actually be reachable, and an image on the upstream registry must not be counted.
func TestTheScanIsEmptyOnceEverythingMoved(t *testing.T) {
	ctx := context.Background()
	// A fresh mocked container per test: it holds a fake cluster, and one shared between tests would
	// make the count depend on what ran before it.
	dc := dependency.NewMockedContainer()
	client, err := dc.GetK8sClient()
	require.NoError(t, err)

	_, err = client.AppsV1().Deployments("d8-system").Create(ctx,
		&appsv1.Deployment{
			ObjectMeta: v1meta.ObjectMeta{Name: "deckhouse", Namespace: "d8-system"},
			Spec: appsv1.DeploymentSpec{Template: v1core.PodTemplateSpec{Spec: v1core.PodSpec{
				Containers: []v1core.Container{
					{Name: "deckhouse", Image: "registry.deckhouse.io/deckhouse/ee:v1"},
				},
				InitContainers: []v1core.Container{
					{Name: "init", Image: "registry.deckhouse.io/deckhouse/ee@sha256:abc"},
				},
			}}},
		}, v1meta.CreateOptions{})
	require.NoError(t, err)

	count, _, err := scanReferences(ctx, dc)
	require.NoError(t, err)
	assert.Zero(t, count)
}

// TestWhenTheClusterMayBePointedBackAtTheUpstream is the ordering a migrating cluster's control plane
// depends on.
//
// Pointing the cluster at the upstream re-renders every image reference onto it, and the nodes can
// only follow once the agent answers for a registry they hold no credentials or authority for. The
// cluster's record of that is the published image address: while it is absent, this secret is what
// renders resolve images through, and moving it moves the ground out from under the nodes.
//
// Without the second half of the condition, a cluster migrating from the legacy `Direct` mode reads as
// ready to be given a destination — the legacy implementation wrote the in-cluster address too — and
// the etcd manifest is then rewritten to an upstream the nodes cannot pull from, taking the apiserver
// down behind etcd.
func TestWhenTheClusterMayBePointedBackAtTheUpstream(t *testing.T) {
	inCluster := &registryIdentity{Address: registry_const.Host}

	tests := []struct {
		name             string
		identity         *registryIdentity
		rendersInCluster bool
		want             identityDecision
	}{{
		name:             "the agent serves the address the cluster renders: the upstream may be written",
		identity:         inCluster,
		rendersInCluster: true,
		want:             identityRestore,
	}, {
		name:     "the same cluster before the agent got there, which is the migration window",
		identity: inCluster,
		want:     identityPostponed,
	}, {
		name:             "the address already names somewhere else, which is an operator's business",
		identity:         &registryIdentity{Address: "registry.example.com"},
		rendersInCluster: true,
		want:             identityLeaveAlone,
	}, {
		name:             "no secret at all, which is what a cluster mid-bootstrap looks like",
		identity:         nil,
		rendersInCluster: true,
		want:             identityLeaveAlone,
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, identityAction(tt.identity, tt.rendersInCluster))
		})
	}
}

// TestWhereADrainMayGo is the gate between a drain and `deckhouse-registry`: the configured upstream,
// once the module's check has accepted it for the current configuration and every node pulls from it,
// and nowhere before that. Getting it wrong in the permissive direction sends the control plane to a
// registry the node agents pass through without credentials; in the other, a drain waits for good.
func TestWhereADrainMayGo(t *testing.T) {
	const uid = "registry-config-current"

	configured := &registryv1alpha1.Upstream{Endpoint: registryv1alpha1.Endpoint{
		Scheme: "HTTPS", Host: "dev-registry.deckhouse.io", Path: "/sys/deckhouse-oss",
		Auth: &registryv1alpha1.Auth{Username: "license-token", Password: "dh-test-secret-0123456789abcdef"},
	}}
	address := func(upstream *registryv1alpha1.Upstream) *registryv1alpha1.Endpoint {
		endpoint := upstream.Endpoint.DeepCopy()
		endpoint.Auth = nil
		return endpoint
	}
	harbor := &registryv1alpha1.Endpoint{
		Scheme: "HTTPS", Host: "harbor.example.com", Path: "/deckhouse/sys/deckhouse-oss", CA: "HARBOR-CA",
	}

	verdict := func(status v1meta.ConditionStatus, reason string, generation int64) *v1meta.Condition {
		return &v1meta.Condition{
			Type: registryv1alpha1.ConditionUpstreamValid, Status: status, Reason: reason,
			Message: "what the controller said", ObservedGeneration: generation,
		}
	}
	accepted := verdict(v1meta.ConditionTrue, registryv1alpha1.ReasonProbed, 3)

	resource := func(upstream *registryv1alpha1.Upstream, condition *v1meta.Condition) *registryv1alpha1.RegistryConfig {
		out := &registryv1alpha1.RegistryConfig{
			ObjectMeta: v1meta.ObjectMeta{Name: registryv1alpha1.SingletonName, UID: uid, Generation: 3},
			Spec: registryv1alpha1.RegistryConfigSpec{
				Mode:    registryv1alpha1.ModeManaged,
				Primary: registryv1alpha1.PrimarySource{Upstream: upstream},
			},
		}
		if condition != nil {
			out.Status.Conditions = []v1meta.Condition{*condition}
		}
		return out
	}
	layout := func(name, configUID string, applied bool, upstream *registryv1alpha1.Endpoint) drainLayout {
		return drainLayout{
			nodeConvergence: nodeConvergence{Name: name, ConfigUID: configUID, Applied: applied},
			Upstream:        upstream,
		}
	}
	nodes := []string{"master-0", "worker-1"}
	on := func(upstream *registryv1alpha1.Endpoint) []drainLayout {
		return []drainLayout{layout("master-0", uid, true, upstream), layout("worker-1", uid, true, upstream)}
	}

	withMirror := configured.DeepCopy()
	withMirror.Mirrors = []registryv1alpha1.Endpoint{{Scheme: "HTTPS", Host: "mirror.example.com"}}
	otherCA := address(configured)
	otherCA.CA = "ANOTHER-CA"

	many := make([]string, 0, 8)
	var manyOnHarbor []drainLayout
	for i := range 8 {
		name := fmt.Sprintf("worker-%d", i)
		many = append(many, name)
		manyOnHarbor = append(manyOnHarbor, layout(name, uid, true, harbor))
	}

	tests := []struct {
		name     string
		resource *registryv1alpha1.RegistryConfig
		nodes    []string
		layouts  []drainLayout
		wait     string
		detail   string
	}{{
		name:     "accepted, and every node pulls from it",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts:  on(address(configured)),
	}, {
		// Neither the layouts nor anything else the drain reads carries the credentials: the verdict on
		// them is the controller's, through the generation.
		name:     "the layouts name it without credentials",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts:  on(&registryv1alpha1.Endpoint{Scheme: "HTTPS", Host: "dev-registry.deckhouse.io", Path: "/sys/deckhouse-oss"}),
	}, {
		name:     "its mirrors are not what the drain waits on",
		resource: resource(withMirror, accepted),
		nodes:    nodes,
		layouts:  on(address(configured)),
	}, {
		name:     "air-gap asked for or in effect",
		resource: resource(nil, verdict(v1meta.ConditionTrue, registryv1alpha1.ReasonAirGap, 3)),
		nodes:    nodes,
		layouts:  on(harbor),
		wait:     waitNoUpstream,
	}, {
		name:     "an upstream without a host",
		resource: resource(&registryv1alpha1.Upstream{}, accepted),
		nodes:    nodes,
		layouts:  on(address(configured)),
		wait:     waitNoUpstream,
	}, {
		name:     "not checked yet",
		resource: resource(configured, nil),
		nodes:    nodes,
		layouts:  on(address(configured)),
		wait:     waitNotProbed,
	}, {
		// A verdict on the configuration before the last change: what passed may not be what is
		// configured now.
		name:     "checked for an earlier generation",
		resource: resource(configured, verdict(v1meta.ConditionTrue, registryv1alpha1.ReasonProbed, 2)),
		nodes:    nodes,
		layouts:  on(address(configured)),
		wait:     waitNotProbed,
		detail:   "generation 2",
	}, {
		name:     "refused",
		resource: resource(configured, verdict(v1meta.ConditionFalse, registryv1alpha1.ReasonProbeFailed, 3)),
		nodes:    nodes,
		layouts:  on(harbor),
		wait:     waitProbeFailed,
		detail:   "what the controller said",
	}, {
		name:     "true, but for air-gap",
		resource: resource(configured, verdict(v1meta.ConditionTrue, registryv1alpha1.ReasonAirGap, 3)),
		nodes:    nodes,
		layouts:  on(address(configured)),
		wait:     waitNotProbed,
	}, {
		name:     "no nodes known",
		resource: resource(configured, accepted),
		layouts:  on(address(configured)),
		wait:     waitNotConverged,
	}, {
		name:     "a node without a layout",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts:  on(address(configured))[:1],
		wait:     waitNotConverged,
		detail:   "worker-1",
	}, {
		name:     "a layout of an earlier configuration",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts: []drainLayout{
			layout("master-0", uid, true, address(configured)),
			layout("worker-1", "registry-config-earlier", true, address(configured)),
		},
		wait:   waitNotConverged,
		detail: "worker-1",
	}, {
		name:     "a layout its agent has not applied",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts: []drainLayout{
			layout("master-0", uid, true, address(configured)),
			layout("worker-1", uid, false, address(configured)),
		},
		wait:   waitNotConverged,
		detail: "worker-1",
	}, {
		// Layouts read before the controller rewrote them for the upstream it just accepted.
		name:     "layouts that still name the upstream held before",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts:  []drainLayout{layout("master-0", uid, true, address(configured)), layout("worker-1", uid, true, harbor)},
		wait:     waitNotConverged,
		detail:   "1 of 2 nodes are laid out for another upstream than dev-registry.deckhouse.io/sys/deckhouse-oss; waiting for worker-1",
	}, {
		name:     "the same host with another authority",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts:  on(otherCA),
		wait:     waitNotConverged,
	}, {
		name:     "layouts that pull from the store alone",
		resource: resource(configured, accepted),
		nodes:    nodes,
		layouts:  on(nil),
		wait:     waitNotConverged,
	}, {
		name:     "many nodes elsewhere are named a few at a time",
		resource: resource(configured, accepted),
		nodes:    many,
		layouts:  manyOnHarbor,
		wait:     waitNotConverged,
		detail:   "worker-0, worker-1, worker-2, worker-3, worker-4 and 3 more",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := checkDestination(tt.resource, tt.nodes, tt.layouts)
			assert.Equal(t, tt.wait, check.Wait, check.Detail)
			assert.Contains(t, check.Detail, tt.detail)
		})
	}
}

// TestALayoutIsReadWithoutCredentials: the drain compares addresses, and keeps nothing else of the
// upstream backend, the reference to the controller's Secret included.
func TestALayoutIsReadWithoutCredentials(t *testing.T) {
	node := &registryv1alpha1.RegistryNode{
		ObjectMeta: v1meta.ObjectMeta{Name: "master-0", Generation: 2},
		Spec: registryv1alpha1.RegistryNodeSpec{
			ConfigUID: "registry-config-current",
			Backends: []registryv1alpha1.Backend{{
				Name: registryv1alpha1.BackendUpstream,
				Endpoint: registryv1alpha1.Endpoint{
					Scheme: "HTTPS", Host: "harbor.example.com", CA: "HARBOR-CA",
					Auth: &registryv1alpha1.Auth{SecretRef: &registryv1alpha1.AuthSecretRef{
						Name: registry_const.AuthSecretName, Key: "upstream",
					}},
				},
			}},
		},
		Status: registryv1alpha1.RegistryNodeStatus{Reconciled: true, ObservedGeneration: 2},
	}
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(node)
	require.NoError(t, err)

	result, err := filterDrainLayout(&unstructured.Unstructured{Object: raw})
	require.NoError(t, err)
	assert.Equal(t, drainLayout{
		nodeConvergence: nodeConvergence{Name: "master-0", ConfigUID: "registry-config-current", Applied: true},
		Upstream:        &registryv1alpha1.Endpoint{Scheme: "HTTPS", Host: "harbor.example.com", CA: "HARBOR-CA"},
	}, result)

	node.Spec.Backends = []registryv1alpha1.Backend{{
		Name: registryv1alpha1.BackendStorage, Endpoint: registryv1alpha1.Endpoint{Host: "10.0.0.1:4281"},
	}}
	raw, err = runtime.DefaultUnstructuredConverter.ToUnstructured(node)
	require.NoError(t, err)
	result, err = filterDrainLayout(&unstructured.Unstructured{Object: raw})
	require.NoError(t, err)
	assert.Nil(t, result.(drainLayout).Upstream, "a layout that pulls from the store alone names no upstream")
}

// Leaving Managed, end to end through the hook: where `deckhouse-registry` is pointed, what is served,
// what the drain's secret keeps, and why the drain waits when it does.
var _ = Describe("Modules :: registry :: hooks :: v2 :: drain :: destination ::", func() {
	f := HookExecutionConfigInit(
		`{"registry":{"mode":"Unmanaged","internal":{"v2":{"enabled":true}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryNode", false)

	const (
		harborCA = "HARBOR-CA"
		// base64("username:password"): the robot's credentials, given in the encoded form.
		harborRobot = "dXNlcm5hbWU6cGFzc3dvcmQ="
		licence     = "dh-test-secret-0123456789abcdef"
	)
	b64 := func(value string) string { return base64.StdEncoding.EncodeToString([]byte(value)) }
	licenceEncoded := b64("license-token:" + licence)

	// The upstreams as the resource's spec configures them, and their addresses as a layout names
	// them: without credentials.
	devRegistry := fmt.Sprintf(`
      scheme: HTTPS
      host: dev-registry.deckhouse.io
      path: /sys/deckhouse-oss
      auth:
        username: license-token
        password: %s`, licence)
	devRegistryAddress := `
    scheme: HTTPS
    host: dev-registry.deckhouse.io
    path: /sys/deckhouse-oss`
	harbor := fmt.Sprintf(`
      scheme: HTTPS
      host: harbor.example.com
      path: /deckhouse/sys/deckhouse-oss
      ca: %s
      auth:
        auth: %s`, harborCA, harborRobot)
	harborAddress := fmt.Sprintf(`
    scheme: HTTPS
    host: harbor.example.com
    path: /deckhouse/sys/deckhouse-oss
    ca: %s`, harborCA)

	// The storage of the resource: the cache alone, as a cluster with an upstream has it; the cache with
	// the image set it is expected to hold, which air-gap requires; and none.
	const (
		cacheOnly     = "\n  storage:\n    cache: true"
		airGapStorage = cacheOnly + "\n    source:\n      bundleRef: d8-mirror-bundle\n      expectedDigests: 459"
		noCache       = "\n  storage:\n    cache: false"
	)

	// The controller's verdict on the upstream.
	verdict := func(status, reason, message string, generation int) string {
		return fmt.Sprintf(`
  - type: UpstreamValid
    status: %q
    reason: %s
    message: %s
    observedGeneration: %d
    lastTransitionTime: "2026-11-30T10:00:00Z"`, status, reason, message, generation)
	}
	accepted := verdict("True", "Probed", "the configured upstream answered", 3)
	refused := verdict("False", "ProbeFailed", "the configured upstream refused the credentials", 3)

	// registryConfigWith is the resource at generation 3: what the release rendered, and the
	// controller's verdict on it.
	registryConfigWith := func(primary, storage, conditions string) string {
		if conditions == "" {
			conditions = " []"
		}
		return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
  uid: registry-config-current
  generation: 3
spec:
  mode: Managed
%s%s
status:
  conditions:%s
`, primary, storage, conditions)
	}
	withUpstream := func(upstream string) string {
		return "  primary:\n    upstream:" + upstream
	}
	registryConfig := func(upstream, conditions string) string {
		return registryConfigWith(withUpstream(upstream), cacheOnly, conditions)
	}

	// The cluster has two nodes, and each a layout: for the configuration `uid`, with `backends`, and
	// applied by its agent or not.
	nodeNames := []string{"master-0", "worker-1"}
	var nodes strings.Builder
	for _, name := range nodeNames {
		fmt.Fprintf(&nodes, "\n---\napiVersion: v1\nkind: Node\nmetadata:\n  name: %s\n", name)
	}
	layout := func(name, uid, backends string, applied bool) string {
		observed := 2
		if !applied {
			observed = 1
		}
		return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryNode
metadata:
  name: %s
  generation: 2
spec:
  configUID: %q
  backends:%s
status:
  reconciled: true
  observedGeneration: %d
`, name, uid, backends, observed)
	}
	upstreamBackend := func(address string) string {
		return `
  - name: Upstream` + address + `
    auth:
      secretRef:
        name: registry-resolved-auth
        key: upstream`
	}
	storeBackend := `
  - name: Storage
    host: 10.0.0.1:4281`
	// laidOut is every node with an applied layout of the current configuration.
	laidOut := func(backends string) string {
		out := nodes.String()
		for _, name := range nodeNames {
			out += layout(name, "registry-config-current", backends, true)
		}
		return out
	}
	convergedOn := func(address string) string { return laidOut(upstreamBackend(address)) }

	// inClusterSecret is `deckhouse-registry` of a cluster bootstrapped into the module.
	inClusterSecret := fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  address: %s
  path: %s
  scheme: %s
  ca: %s
  .dockerconfigjson: %s
`, b64(registry_const.Host), b64(registry_const.Path), b64("https"), b64("STORE-CA"),
		b64(`{"auths":{"registry.d8-system.svc:5001":{}}}`))
	// inClusterIdentity is that secret with the address published: the state a drain restores the
	// cluster's registry from. The release withdraws the address right after the pass that starts the
	// drain, so a later pass sees inClusterSecret alone.
	inClusterIdentity := inClusterSecret + `
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: registry-image-address
  namespace: d8-system
data:
  base: registry.d8-system.svc:5001/system/deckhouse
`
	// elsewhereIdentity is `deckhouse-registry` that names a registry of its own.
	elsewhereIdentity := fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: deckhouse-registry
  namespace: d8-system
type: kubernetes.io/dockerconfigjson
data:
  address: %s
  path: %s
  scheme: %s
  .dockerconfigjson: %s
`, b64("registry.example.com"), b64("/deckhouse"), b64("https"),
		b64(`{"auths":{"registry.example.com":{}}}`))

	// drainSecretWith is the drain's secret holding `record`, plus `extra` keys already encoded.
	drainSecretWith := func(record, extra string) string {
		return fmt.Sprintf(`
---
apiVersion: v1
kind: Secret
metadata:
  name: registry-drain
  namespace: d8-system
data:
  record: %s%s
`, b64(record), extra)
	}
	started := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	recordOf := func(record drainRecord) string {
		raw, err := json.Marshal(record)
		Expect(err).ShouldNot(HaveOccurred())
		return string(raw)
	}

	// nextPass runs the hook again on `state`, with the drain's own secret as the last pass left it.
	//
	// The cluster is emptied first, the secret included: a state set on top of the last one is applied
	// as a difference from it, which knows nothing of a secret the hook created, and nothing of what the
	// hook changed in one the test set.
	secrets := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	nextPass := func(state string) {
		carried := "\n---\n" + f.KubernetesResource("Secret", "d8-system", DrainSecretName).ToYaml()

		f.KubeStateSet("")
		err := f.KubeClient().Dynamic().Resource(secrets).Namespace("d8-system").
			Delete(context.Background(), DrainSecretName, v1meta.DeleteOptions{})
		if !apierrors.IsNotFound(err) {
			Expect(err).ShouldNot(HaveOccurred())
		}

		f.BindingContexts.Set(f.KubeStateSet(carried + state))
		f.RunHook()
	}

	secretField := func(name, key string) string {
		raw := f.KubernetesResource("Secret", "d8-system", name).Field("data." + strings.ReplaceAll(key, ".", `\.`)).String()
		decoded, err := base64.StdEncoding.DecodeString(raw)
		Expect(err).ShouldNot(HaveOccurred())
		return string(decoded)
	}
	dockerAuth := func(name, host string) string {
		var document struct {
			Auths map[string]struct {
				Auth string `json:"auth"`
			} `json:"auths"`
		}
		Expect(json.Unmarshal([]byte(secretField(name, ".dockerconfigjson")), &document)).To(Succeed())
		Expect(document.Auths).To(HaveKey(host))
		return document.Auths[host].Auth
	}
	record := func() drainRecord {
		var out drainRecord
		Expect(json.Unmarshal([]byte(secretField(DrainSecretName, drainRecordKey)), &out)).To(Succeed())
		return out
	}
	// drainSecretHoldsTheRecordAlone: no configuration, no credentials, no destination.
	drainSecretHoldsTheRecordAlone := func() {
		data := f.KubernetesResource("Secret", "d8-system", DrainSecretName).Field("data").Map()
		Expect(data).To(HaveLen(1))
		Expect(data).To(HaveKey(drainRecordKey))

		var raw map[string]any
		Expect(json.Unmarshal([]byte(secretField(DrainSecretName, drainRecordKey)), &raw)).To(Succeed())
		Expect(raw).NotTo(HaveKey("config"))
		Expect(raw).NotTo(HaveKey("pinned"))
	}
	servedUpstream := func() string {
		return f.ValuesGet("registry.internal.v2.drain.config.primary.upstream.host").String()
	}
	// waitingFor is the reasons the drain reported waiting for, sorted: one at most.
	waitingFor := func() []string {
		var reasons []string
		for _, metric := range f.MetricsCollector.CollectedMetrics() {
			if metric.Name != DrainWaitingUpstreamMetric {
				continue
			}
			Expect(metric.Group).To(Equal(drainMetricGroup))
			Expect(*metric.Value).To(Equal(1.0))
			reasons = append(reasons, metric.Labels["reason"])
		}
		sort.Strings(reasons)
		return reasons
	}
	identityAddress := func() string { return secretField("deckhouse-registry", "address") }

	// Whatever a drain serves is rendered into the RegistryConfig, and the API server holds it to the
	// CRD's rules: a spec they refuse fails the release on every run instead of holding the drain. A
	// second check, on the values rather than on what the template renders from them.
	var registryConfigSchema *structuralschema.Structural
	AfterEach(func() {
		served := f.ValuesGet("registry.internal.v2.drain.config")
		if !served.Exists() {
			return
		}

		if registryConfigSchema == nil {
			crd, err := crdschema.Load("../../crds/registryconfig.yaml")
			Expect(err).ShouldNot(HaveOccurred())
			registryConfigSchema, err = crdschema.Structural(crd, "v1alpha1")
			Expect(err).ShouldNot(HaveOccurred())
		}

		var spec map[string]any
		Expect(kjson.Unmarshal([]byte(served.Raw), &spec)).To(Succeed())
		errs, err := crdschema.ValidateSpec(registryConfigSchema, spec)
		Expect(err).ShouldNot(HaveOccurred())
		Expect(errs).To(BeEmpty(), "the CRD's rules refuse the configuration the drain serves: %s", served.Raw)
	})

	Context("the configured upstream is accepted and every node pulls from it", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterIdentity))
			f.RunHook()
		})

		It("points the cluster at it, with the credentials as they were given", func() {
			Expect(f).To(ExecuteSuccessfully())

			Expect(identityAddress()).To(Equal("dev-registry.deckhouse.io"))
			Expect(secretField("deckhouse-registry", "path")).To(Equal("/sys/deckhouse-oss"))
			Expect(secretField("deckhouse-registry", "scheme")).To(Equal("https"))
			Expect(dockerAuth("deckhouse-registry", "dev-registry.deckhouse.io")).To(Equal(licenceEncoded))
			Expect(f.KubernetesResource("Secret", "d8-system", "deckhouse-registry").Field("data.ca").Exists()).
				To(BeFalse(), "the store's authority is no authority for dev-registry")
			Expect(waitingFor()).To(BeEmpty())
		})

		It("serves the resource as it is, and keeps only the record in its secret", func() {
			inSnapshot := false
			for _, generated := range f.BindingContexts.BindingContexts {
				inSnapshot = inSnapshot || len(generated.Snapshots[registryConfigSnapName]) > 0
			}
			Expect(inSnapshot).To(BeTrue(), "read from the snapshot, not only through the API")

			Expect(f.ValuesGet("registry.internal.v2.drain.active").Bool()).To(BeTrue())
			Expect(f.ValuesGet("registry.internal.v2.drain.config.mode").String()).To(Equal("Managed"))
			upstream := f.ValuesGet("registry.internal.v2.drain.config.primary.upstream")
			Expect(upstream.Get("host").String()).To(Equal("dev-registry.deckhouse.io"))
			Expect(upstream.Get("auth.username").String()).To(Equal("license-token"))
			Expect(upstream.Get("auth.auth").Exists()).To(BeFalse())

			drainSecretHoldsTheRecordAlone()
			Expect(record().AddressPublished).To(BeTrue())
		})

		// The deckhouse module renders `deckhouse-registry` from the global values, and a render from
		// values taken before the write puts the in-cluster address back.
		It("points it there again when the secret names the in-cluster address again", func() {
			nextPass(registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterSecret)

			Expect(f).To(ExecuteSuccessfully())
			Expect(identityAddress()).To(Equal("dev-registry.deckhouse.io"),
				"written again although the address is withdrawn: it was published when the drain started")
			Expect(dockerAuth("deckhouse-registry", "dev-registry.deckhouse.io")).To(Equal(licenceEncoded))
		})

		It("leaves a secret that names another registry alone", func() {
			nextPass(registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + elsewhereIdentity)

			Expect(f).To(ExecuteSuccessfully())
			Expect(identityAddress()).To(Equal("registry.example.com"))
			Expect(waitingFor()).To(BeEmpty())
		})
	})

	Context("the configured upstream is given in the encoded form, with an authority of its own", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(harbor, accepted) + convergedOn(harborAddress) + inClusterIdentity))
			f.RunHook()
		})

		It("points the cluster at it, with the robot's credentials and its authority", func() {
			Expect(f).To(ExecuteSuccessfully())

			Expect(identityAddress()).To(Equal("harbor.example.com"))
			Expect(secretField("deckhouse-registry", "path")).To(Equal("/deckhouse/sys/deckhouse-oss"))
			Expect(secretField("deckhouse-registry", "ca")).To(Equal(harborCA))
			Expect(dockerAuth("deckhouse-registry", "harbor.example.com")).To(Equal(harborRobot))

			upstream := f.ValuesGet("registry.internal.v2.drain.config.primary.upstream")
			Expect(upstream.Get("auth.auth").String()).To(Equal(harborRobot))
			Expect(upstream.Get("ca").String()).To(Equal(harborCA))
		})
	})

	// A hand edit of the resource can leave an `auth` beside the username and password. The nodes and
	// the controller go by `auth`, as Auth.Encoded does, so the cluster leaving for the upstream has to
	// as well: the pair beside it is not what anything authenticates with.
	Context("the configured upstream has an auth beside a username and a password", func() {
		// The `auth` is base64("username:password"), the licence's pair is beside it.
		both := fmt.Sprintf(`
      scheme: HTTPS
      host: dev-registry.deckhouse.io
      path: /sys/deckhouse-oss
      auth:
        username: license-token
        password: %s
        auth: %s`, licence, harborRobot)

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(both, accepted) + convergedOn(devRegistryAddress) + inClusterIdentity))
			f.RunHook()
		})

		It("points the cluster at it with the credentials the nodes use", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(identityAddress()).To(Equal("dev-registry.deckhouse.io"))
			Expect(dockerAuth("deckhouse-registry", "dev-registry.deckhouse.io")).To(Equal(harborRobot))
		})
	})

	// A hand edit can leave an anonymous upstream with an empty `auth` in the resource. The drain serves
	// it as none, as the module resolved it: an empty `auth` would change the node configuration and
	// run bashible on every node.
	Context("an anonymous upstream with an empty auth", func() {
		community := `
      scheme: HTTPS
      host: registry.deckhouse.io
      path: /deckhouse/ce
      ca: ""
      auth:
        username: ""
        password: ""
        auth: ""
      mirrors: []`
		communityAddress := `
    scheme: HTTPS
    host: registry.deckhouse.io
    path: /deckhouse/ce
    ca: ""`

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(community, accepted) + convergedOn(communityAddress) + inClusterIdentity))
			f.RunHook()
		})

		It("serves it without credentials, and points the cluster at it anonymously", func() {
			Expect(f).To(ExecuteSuccessfully())

			upstream := f.ValuesGet("registry.internal.v2.drain.config.primary.upstream")
			Expect(upstream.Get("host").String()).To(Equal("registry.deckhouse.io"))
			Expect(upstream.Get("auth").Exists()).To(BeFalse(), "no credentials, rather than empty ones")

			Expect(identityAddress()).To(Equal("registry.deckhouse.io"))
			Expect(dockerAuth("deckhouse-registry", "registry.deckhouse.io")).To(BeEmpty())
		})
	})

	// Every state in which the configured upstream is not a destination: the in-cluster address stays,
	// the metric says why, and what is served is the resource as it is, so the controller keeps acting
	// on the configuration it has.
	waits := []struct {
		name    string
		state   string
		reason  string
		served  string
		cache   bool
		storage string
	}{{
		// The configured upstream refused its probe, and the controller keeps the nodes on Harbor,
		// the last one that passed: e2e 950874. The agents authenticate to Harbor alone, and Harbor may
		// be the registry the user is moving away from.
		name:   "the configured upstream failed its probe while the controller holds Harbor",
		state:  registryConfig(devRegistry, refused) + convergedOn(harborAddress),
		reason: waitProbeFailed,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		name:   "the controller has not checked the configured upstream yet",
		state:  registryConfig(devRegistry, "") + convergedOn(devRegistryAddress),
		reason: waitNotProbed,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		name:   "the verdict is on an earlier generation",
		state:  registryConfig(devRegistry, verdict("True", "Probed", "the upstream answered", 2)) + convergedOn(devRegistryAddress),
		reason: waitNotProbed,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		name: "a node has no layout of this configuration yet",
		state: registryConfig(devRegistry, accepted) + nodes.String() +
			layout("master-0", "registry-config-current", upstreamBackend(devRegistryAddress), true) +
			layout("worker-1", "registry-config-earlier", upstreamBackend(devRegistryAddress), true),
		reason: waitNotConverged,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		name: "an agent has not applied its layout yet",
		state: registryConfig(devRegistry, accepted) + nodes.String() +
			layout("master-0", "registry-config-current", upstreamBackend(devRegistryAddress), true) +
			layout("worker-1", "registry-config-current", upstreamBackend(devRegistryAddress), false),
		reason: waitNotConverged,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		// The controller accepted dev-registry and records it last; the layouts read still name Harbor.
		name:   "the layouts still name the upstream held before",
		state:  registryConfig(devRegistry, accepted) + convergedOn(harborAddress),
		reason: waitNotConverged,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		// Air-gapped all the way, then dev-registry configured and refused by its probe. The spec has no
		// source: served without the upstream, it would ask for air-gap with no source of images, which
		// the CRD refuses.
		name:   "air-gap is in effect and the configured upstream failed its probe",
		state:  registryConfig(devRegistry, refused) + laidOut(storeBackend),
		reason: waitProbeFailed,
		served: "dev-registry.deckhouse.io",
		cache:  true,
	}, {
		// Leaving air-gap with `cache: false` while the upstream fails its probe leaves every node without
		// a backend for a pass of the controller.
		name:   "air-gap is in effect without the cache and the configured upstream failed its probe",
		state:  registryConfigWith(withUpstream(devRegistry), noCache, refused) + laidOut(" []"),
		reason: waitProbeFailed,
		served: "dev-registry.deckhouse.io",
	}, {
		// Air-gap asked for, and then Unmanaged, before the cache was complete: the controller still
		// holds the upstream being removed, which is not where the user is sending the cluster.
		name: "air-gap was asked for while the controller still holds Harbor",
		state: registryConfigWith("", airGapStorage, verdict("True", "AirGap", "no upstream", 3)) +
			convergedOn(harborAddress),
		reason:  waitNoUpstream,
		cache:   true,
		storage: "d8-mirror-bundle",
	}}

	for _, wait := range waits {
		Context(wait.name, func() {
			BeforeEach(func() {
				f.BindingContexts.Set(f.KubeStateSet(wait.state + inClusterIdentity))
				f.RunHook()
			})

			It("keeps the in-cluster address, says why, and serves the resource as it is", func() {
				Expect(f).To(ExecuteSuccessfully())

				Expect(identityAddress()).To(Equal(registry_const.Host))
				Expect(waitingFor()).To(Equal([]string{wait.reason}))

				Expect(f.ValuesGet("registry.internal.v2.drain.active").Bool()).To(BeTrue())
				Expect(servedUpstream()).To(Equal(wait.served))
				Expect(f.ValuesGet("registry.internal.v2.drain.config.storage.cache").Bool()).To(Equal(wait.cache))
				Expect(f.ValuesGet("registry.internal.v2.drain.config.storage.source.bundleRef").String()).
					To(Equal(wait.storage))

				drainSecretHoldsTheRecordAlone()
				Expect(record().AddressPublished).To(BeTrue(), "noted before the release withdraws the address")
			})
		})
	}

	// The way out of the first of them without the user: the controller keeps probing the configured
	// upstream, and once it passes and the nodes are laid out on it, the drain goes on. By then the
	// release has withdrawn the address, which was published when the drain started.
	Context("the configured upstream passes its probe after the drain started", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(devRegistry, refused) + convergedOn(harborAddress) + inClusterIdentity))
			f.RunHook()
		})

		It("points the cluster at it once the nodes pull from it", func() {
			Expect(waitingFor()).To(Equal([]string{waitProbeFailed}))

			nextPass(registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterSecret)

			Expect(f).To(ExecuteSuccessfully())
			Expect(identityAddress()).To(Equal("dev-registry.deckhouse.io"))
			Expect(dockerAuth("deckhouse-registry", "dev-registry.deckhouse.io")).To(Equal(licenceEncoded))
			Expect(waitingFor()).To(BeEmpty())
			Expect(record().StartedAt).To(BeTemporally("~", time.Now(), time.Minute),
				"the clock the alert measures from is the drain's")
		})
	})

	// A cluster migrating from the previous implementation never had the address published: every
	// render still resolves images through `deckhouse-registry`, which that implementation also points
	// at the in-cluster address. So does a cluster asked for Unmanaged again before the address was
	// published after a return to Managed. The restore is postponed, and since the address is not
	// published during a drain, nothing in this drain ends the wait: it has to be said.
	Context("the address was never published", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterSecret))
			f.RunHook()
		})

		It("leaves `deckhouse-registry` as it is, and says what it waits for", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(identityAddress()).To(Equal(registry_const.Host))
			Expect(waitingFor()).To(Equal([]string{waitAddressNotPublished}))
			Expect(record().AddressPublished).To(BeFalse())
		})

		It("keeps waiting on a later pass, whatever the upstream and the nodes", func() {
			nextPass(registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterSecret)

			Expect(f).To(ExecuteSuccessfully())
			Expect(identityAddress()).To(Equal(registry_const.Host))
			Expect(waitingFor()).To(Equal([]string{waitAddressNotPublished}))
		})
	})

	// The way out the alert gives for every wait: Managed again. The drain is abandoned, its record goes,
	// and nothing reports a wait any more.
	Context("the module is set to Managed again while the drain waits", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(
				registryConfig(devRegistry, refused) + convergedOn(harborAddress) + inClusterIdentity))
			f.RunHook()
		})

		It("removes the drain record and stops reporting the wait", func() {
			Expect(waitingFor()).To(Equal([]string{waitProbeFailed}))

			f.ValuesSet("registry.mode", "Managed")
			f.ValuesSetFromYaml("registry.primary",
				[]byte(`{"upstream":{"scheme":"HTTPS","host":"dev-registry.deckhouse.io","path":"/sys/deckhouse-oss"}}`))
			nextPass(registryConfig(devRegistry, refused) + convergedOn(harborAddress) + inClusterSecret)

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesResource("Secret", "d8-system", DrainSecretName).Exists()).To(BeFalse())
			Expect(f.ValuesGet("registry.internal.v2.drain.active").Bool()).To(BeFalse())
			Expect(waitingFor()).To(BeEmpty())
			Expect(identityAddress()).To(Equal(registry_const.Host))
		})
	})

	// A record of a released version, as it is: the configuration with its credentials, and no
	// `addressPublished`, which only this release writes.
	Context("a drain started by a released version", func() {
		released := `{"config":{"mode":"Managed","primary":{"upstream":{"scheme":"HTTPS",` +
			`"host":"harbor.example.com","path":"/deckhouse/sys/deckhouse-oss","auth":{"auth":"` + harborRobot + `"}}},` +
			`"storage":{"cache":true}},"startedAt":"2026-11-30T09:00:00Z","zeroScans":0}`

		// The usual case: the released version restored `deckhouse-registry` on its first pass, and the
		// address is withdrawn since. Nothing is the drain's to change any more.
		It("leaves a secret the released version restored as it is", func() {
			f.BindingContexts.Set(f.KubeStateSet(drainSecretWith(released, "") +
				registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + elsewhereIdentity))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			drainSecretHoldsTheRecordAlone()
			Expect(record().StartedAt).To(BeTemporally("==", started))
			Expect(identityAddress()).To(Equal("registry.example.com"))
			Expect(waitingFor()).To(BeEmpty())
		})

		// The secret names the in-cluster address again and the address is withdrawn: nothing in the
		// record says it was published, so the restore is postponed, and the wait is reported.
		It("reports a restore it cannot make, rather than holding the drain silently", func() {
			f.BindingContexts.Set(f.KubeStateSet(drainSecretWith(released, "") +
				registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterSecret))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			drainSecretHoldsTheRecordAlone()
			Expect(record().StartedAt).To(BeTemporally("==", started))
			Expect(record().AddressPublished).To(BeFalse())
			Expect(identityAddress()).To(Equal(registry_const.Host))
			Expect(waitingFor()).To(Equal([]string{waitAddressNotPublished}))
		})
	})

	// Records of released versions carry the configuration with its credentials, and records of branch
	// builds the pin and a destination beside them. Neither is read, and the first write of this release
	// leaves the record alone in the secret.
	Context("a drain started by an earlier release", func() {
		earlier := `{"config":{"mode":"Managed","primary":{"upstream":{"scheme":"HTTPS",` +
			`"host":"harbor.example.com","path":"/deckhouse/sys/deckhouse-oss","auth":{"auth":"` + harborRobot + `"}}},` +
			`"storage":{"cache":true}},"pinned":true,"addressPublished":true,"startedAt":"2026-11-30T09:00:00Z","zeroScans":0}`
		destination := fmt.Sprintf(`
  address: %s
  path: %s
  scheme: %s
  imagesRegistry: %s
  fetchRegistry: %s
  ca: %s
  .dockerconfigjson: %s`, b64("harbor.example.com"), b64("/deckhouse/sys/deckhouse-oss"), b64("https"),
			b64("harbor.example.com/deckhouse/sys/deckhouse-oss"), b64("harbor.example.com/deckhouse/sys/deckhouse-oss"),
			b64(harborCA), b64(`{"auths":{"harbor.example.com":{"auth":"`+harborRobot+`"}}}`))

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(drainSecretWith(earlier, destination) +
				registryConfig(devRegistry, accepted) + convergedOn(devRegistryAddress) + inClusterSecret))
			f.RunHook()
		})

		It("keeps its clock, drops the rest, and leaves for the configured upstream", func() {
			Expect(f).To(ExecuteSuccessfully())

			drainSecretHoldsTheRecordAlone()
			Expect(record().StartedAt).To(BeTemporally("==", started))
			Expect(record().AddressPublished).To(BeTrue())

			Expect(identityAddress()).To(Equal("dev-registry.deckhouse.io"), "not the pinned Harbor")
			Expect(dockerAuth("deckhouse-registry", "dev-registry.deckhouse.io")).To(Equal(licenceEncoded))
		})
	})

	// After a restart of the module, the informer behind the RegistryConfig snapshot is empty for a
	// moment. Believed, the drain has nothing to serve and the release removes the registry mid-drain.
	Context("a restart, with the snapshot of the RegistryConfig still empty", func() {
		unfinished := recordOf(drainRecord{StartedAt: started, AddressPublished: true})

		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(drainSecretWith(unfinished, "") +
				convergedOn(devRegistryAddress) + inClusterSecret))

			// In the cluster, but not in the snapshot the hook is given.
			resource := &registryv1alpha1.RegistryConfig{
				TypeMeta: v1meta.TypeMeta{APIVersion: registryv1alpha1.GroupVersion.String(), Kind: "RegistryConfig"},
				ObjectMeta: v1meta.ObjectMeta{
					Name: registryv1alpha1.SingletonName, UID: "registry-config-current", Generation: 3,
				},
				Spec: registryv1alpha1.RegistryConfigSpec{
					Mode: registryv1alpha1.ModeManaged,
					Primary: registryv1alpha1.PrimarySource{Upstream: &registryv1alpha1.Upstream{
						Endpoint: registryv1alpha1.Endpoint{
							Scheme: "HTTPS", Host: "dev-registry.deckhouse.io", Path: "/sys/deckhouse-oss",
							Auth: &registryv1alpha1.Auth{Username: "license-token", Password: licence},
						},
					}},
					Storage: registryv1alpha1.StorageConfig{Cache: true},
				},
				Status: registryv1alpha1.RegistryConfigStatus{Conditions: []v1meta.Condition{{
					Type: registryv1alpha1.ConditionUpstreamValid, Status: v1meta.ConditionTrue,
					Reason: registryv1alpha1.ReasonProbed, ObservedGeneration: 3, LastTransitionTime: v1meta.Now(),
				}}},
			}
			object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(resource)
			Expect(err).ShouldNot(HaveOccurred())
			_, err = f.KubeClient().Dynamic().Resource(registryv1alpha1.GroupVersion.WithResource("registryconfigs")).
				Create(context.Background(), &unstructured.Unstructured{Object: object}, v1meta.CreateOptions{})
			Expect(err).ShouldNot(HaveOccurred())
			for _, generated := range f.BindingContexts.BindingContexts {
				Expect(generated.Snapshots[registryConfigSnapName]).To(BeEmpty(),
					"the case is the resource found through the API alone")
			}

			f.RunHook()
		})

		It("serves the resource read from the API, and goes on", func() {
			Expect(f).To(ExecuteSuccessfully())

			Expect(f.ValuesGet("registry.internal.v2.drain.active").Bool()).To(BeTrue())
			Expect(servedUpstream()).To(Equal("dev-registry.deckhouse.io"))
			Expect(record().StartedAt).To(BeTemporally("==", started))
			Expect(identityAddress()).To(Equal("dev-registry.deckhouse.io"))
		})
	})

	Context("a drain whose RegistryConfig is gone", func() {
		// Deleted by hand while this process serves the drain: what it served is still in values, and
		// serving it renders the resource back.
		It("serves what it served before, and waits for the re-rendered resource to be checked", func() {
			f.BindingContexts.Set(f.KubeStateSet(
				drainSecretWith(recordOf(drainRecord{StartedAt: started, AddressPublished: true}), "") +
					registryConfig(devRegistry, refused) + convergedOn(devRegistryAddress) + inClusterSecret))
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
			Expect(servedUpstream()).To(Equal("dev-registry.deckhouse.io"))

			nextPass(convergedOn(devRegistryAddress) + inClusterSecret)

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet("registry.internal.v2.drain.active").Bool()).To(BeTrue())
			Expect(f.ValuesGet("registry.internal.v2.drain.config.mode").String()).To(Equal("Managed"))
			Expect(servedUpstream()).To(Equal("dev-registry.deckhouse.io"))
			Expect(f.ValuesGet("registry.internal.v2.drain.config.primary.upstream.auth.password").String()).
				To(Equal(licence))
			Expect(waitingFor()).To(Equal([]string{waitNotProbed}))
			Expect(record().StartedAt).To(BeTemporally("==", started))
			Expect(identityAddress()).To(Equal(registry_const.Host))
		})

		// After a restart, values are gone as well, and there is nothing to serve.
		It("fails rather than withdraw the registry under what still names it", func() {
			f.BindingContexts.Set(f.KubeStateSet(
				drainSecretWith(recordOf(drainRecord{StartedAt: started}), "") +
					convergedOn(devRegistryAddress) + inClusterSecret))
			f.RunHook()

			Expect(f).NotTo(ExecuteSuccessfully())
			Expect(f.GoHookError.Error()).To(ContainSubstring("set the module to Managed again"))
			Expect(f.ValuesGet("registry.internal.v2.drain").Exists()).To(BeFalse(),
				"nothing is decided: the release is not rendered after a failed pass")
			Expect(f.KubernetesResource("Secret", "d8-system", DrainSecretName).Exists()).To(BeTrue())
			Expect(identityAddress()).To(Equal(registry_const.Host))
		})

		It("is forgotten when the withdrawal had been decided, which is the release removing it", func() {
			f.BindingContexts.Set(f.KubeStateSet(
				drainSecretWith(recordOf(drainRecord{StartedAt: started, Finished: true}), "") +
					convergedOn(devRegistryAddress) + inClusterSecret))
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesResource("Secret", "d8-system", DrainSecretName).Exists()).To(BeFalse())
			Expect(f.ValuesGet("registry.internal.v2.drain").Exists()).To(BeFalse())
		})
	})
})
