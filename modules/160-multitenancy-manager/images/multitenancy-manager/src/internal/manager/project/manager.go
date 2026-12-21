/*
Copyright 2024 Flant JSC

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

package project

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/adoption"
	"controller/internal/helm"
	namespacemanager "controller/internal/manager/namespace"
	"controller/internal/naming"
	"controller/internal/render"
	rolebinding "controller/internal/rolebinding"
	"controller/internal/startup"
	"controller/internal/validate"
)

// helmClient is the subset of *helm.Client that the project manager depends on. Depending on the
// interface rather than the concrete client lets Handle/upgradeResources be unit-tested with a fake
// (the concrete *helm.Client satisfies it).
type helmClient interface {
	Upgrade(ctx context.Context, project *v1alpha3.Project, template *v1alpha1.ProjectTemplate, beforeUpgrade helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error)
	UpgradeManifests(ctx context.Context, project *v1alpha3.Project, manifests string, beforeUpgrade helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error)
	AnalyzeRendered(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) (helm.ReleaseOutcome, error)
	AnalyzeManifests(project *v1alpha3.Project, manifests string) (helm.ReleaseOutcome, error)
	RenderManifests(project *v1alpha3.Project, manifests string, parametersSchema map[string]any) (string, error)
	RenderTemplate(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) (string, error)
	ForgetKeptNamespaceObjects(ctx context.Context, projectName string, kept map[string]struct{}) error
	ForgetMainNamespaceObjects(ctx context.Context, projectName string) error
	CurrentRelease(ctx context.Context, projectName string) (*helm.ProjectRelease, error)
	Delete(ctx context.Context, projectName string) error
	ForgetNamespace(ctx context.Context, projectName string) error
	ReleasedNamespace(ctx context.Context, projectName string) (*helm.ReleasedNamespace, error)
}

const (
	DeckhouseNamespacePrefix  = "d8-"
	KubernetesNamespacePrefix = "kube-"

	DeckhouseProjectName = v1alpha3.DeckhouseProjectName
	DefaultProjectName   = v1alpha3.DefaultProjectName

	VirtualTemplate = v1alpha3.VirtualProjectTemplateName

	// MinimalTemplate renders the project namespace and nothing else. It is what a project gets
	// when it names no template: admission defaults the field, and the controller falls back
	// to the same value for the explicit empty string the schema cannot default.
	MinimalTemplate = "simple"
)

// namespaceDeletionPollMax caps the interval at which a deleting project checks whether its
// namespace is gone. The interval starts at namespaceDeletionPoll and grows with the time the
// namespace has spent terminating, so a namespace that is stuck -- a foreign finalizer, a dangling
// APIService -- costs one reconcile a minute instead of twenty.
const namespaceDeletionPollMax = time.Minute

// namespaceDeletionPollFor returns the next check interval for a namespace that has been
// terminating for the given time: a quarter of it, within [namespaceDeletionPoll, namespaceDeletionPollMax].
func namespaceDeletionPollFor(terminatingFor time.Duration) time.Duration {
	return min(max(terminatingFor/4, namespaceDeletionPoll), namespaceDeletionPollMax)
}

// namespaceTerminationSummary renders what the namespace controller reports as still holding the
// namespace up, for the Project condition and the log.
func namespaceTerminationSummary(namespace *corev1.Namespace) string {
	var parts []string
	for _, cond := range namespace.Status.Conditions {
		if cond.Status != corev1.ConditionTrue {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s: %s", cond.Type, cond.Message))
	}
	if len(parts) == 0 {
		return "the namespace reports no deletion conditions yet"
	}
	return strings.Join(parts, "; ")
}

// namespaceDeletionPoll is how often a deleting project checks whether its namespace is gone. The
// namespace controller drives the deletion; this loop only observes it, so a few seconds is enough
// to keep "kubectl delete project" responsive without hammering the API server.
const namespaceDeletionPoll = 3 * time.Second

func WithManagementGate(gate *startup.ManagementGate) Option {
	return func(m *Manager) { m.gate = gate }
}

type Manager struct {
	revisions revisionInventory
	gate      *startup.ManagementGate

	client client.Client
	// apiReader reads past the cache what the manager must see right after it is written, such as the
	// main namespace that the upgrade of a new project has just created.
	apiReader  client.Reader
	helmClient helmClient
	logger     logr.Logger
	// keptChecks holds, per project name, when refreshKeptObjects last read the objects of its
	// status.keptObjects.
	keptChecks sync.Map
	// deletesIssued holds, per UID of a project being deleted, whether its template keeps its namespace,
	// once the deletes of the project are issued (see issueDeletes).
	deletesIssued sync.Map
	// manifestsClients hands out the client that applies spec.manifests of a template as the user of
	// a project (see manifests.go); without it such a project is in Error.
	manifestsClients ManifestsClients
	// manifestsApplied holds, per project name, the appliedManifests of its last apply.
	manifestsApplied sync.Map
	// recorder reports events on projects; without it nothing is reported.
	recorder record.EventRecorder
}

func New(client client.Client, helmClient helmClient, logger logr.Logger, opts ...Option) *Manager {
	m := &Manager{
		client:     client,
		apiReader:  client,
		helmClient: helmClient,
		logger:     logger.WithName("project-manager"),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

func (m *Manager) Init(ctx context.Context, checker healthz.Checker, init *sync.WaitGroup, migration *startup.Migration) error {
	m.logger.Info("wait until webhook server start")
	check := func(ctx context.Context) (bool, error) {
		if err := checker(&http.Request{}); err != nil {
			m.logger.Info("webhook server not startup yet")
			return false, nil
		}
		return true, nil
	}
	if err := wait.PollUntilContextTimeout(ctx, time.Second, 10*time.Second, true, check); err != nil {
		return fmt.Errorf("start webhook server: %w", err)
	}

	m.logger.Info("ensure virtual projects")
	if err := m.ensureVirtualProjects(ctx); err != nil {
		return fmt.Errorf("ensure virtual projects: %w", err)
	}

	// Wait for leftover-project migration so ensureTemplateName cannot persist "simple"
	// on a template-less Project before Migrate infers the real template and stamps Helm.
	if err := migration.Wait(ctx); err != nil {
		return fmt.Errorf("wait for namespace migration: %w", err)
	}

	// Rebuild virtual-project inventory from the live namespace list. Status is
	// otherwise only refreshed when a watch event reaches HandleVirtual, and a
	// deleted namespace can leave a stale name behind (the Project spec does not
	// change, so a restart alone does not reconcile).
	if err := m.refreshVirtualProjects(ctx); err != nil {
		return fmt.Errorf("refresh virtual projects: %w", err)
	}

	m.logger.Info("the virtual projects ensured")
	init.Done()

	return nil
}

// Handle ensures project`s resources
func (m *Manager) Handle(ctx context.Context, project *v1alpha3.Project) (ctrl.Result, error) {
	if stopped, err := m.protectReleasedProject(ctx, project); stopped || err != nil {
		return ctrl.Result{}, err
	}
	result, err := m.handle(ctx, project)
	if errors.Is(err, errProjectEnded) {
		return ctrl.Result{}, nil
	}
	// A mutating webhook may keep undoing the controller's spec change.
	// The admission policy prevents a write, so wait for the next event or
	// retry slowly instead of repeatedly sending the same denied request.
	if apierrors.IsForbidden(err) && strings.Contains(err.Error(), "ValidatingAdmissionPolicy 'd8-multitenancy-manager-project-generation'") {
		m.logger.Error(err, "project generation did not advance", "project", project.Name)
		return ctrl.Result{RequeueAfter: time.Minute}, nil
	}
	return result, err
}

func (m *Manager) handle(ctx context.Context, project *v1alpha3.Project) (ctrl.Result, error) {
	// The series of a handover and of the objects left from a Helm text release follow the status as
	// read, before any step that can stop the reconcile, so they outlive a restart.
	m.publishSeries(ctx, project)
	if project.ReturningToNamespace() {
		return m.returnNamespace(ctx, project)
	}
	if project.NamespaceManaged() {
		return m.reconcileNamespaceProject(ctx, project)
	}

	if project.Annotations[v1alpha3.ProjectAnnotationPromotion] != "" && project.Adopted() && project.Spec.ManagementMode == "" && project.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady) {
		return m.finishAppliedPromotion(ctx, project)
	}
	return m.handleFull(ctx, project)
}

func (m *Manager) handleFull(ctx context.Context, project *v1alpha3.Project) (ctrl.Result, error) {
	// A handover of manifests objects that a previous pass did not finish is completed from the
	// journal before this pass upgrades again. An empty journal returns without reading the release.
	if err := m.finishManifestHandover(ctx, project); err != nil {
		return ctrl.Result{}, err
	}

	if namespacemanager.IsLeftoverWrap(project) {
		deleted, err := namespacemanager.New(m.client, m.logger).CompleteLeftover(ctx, project)
		if err != nil {
			return ctrl.Result{}, err
		}
		if deleted {
			return ctrl.Result{}, nil
		}
		current, err := readReconciledProject(ctx, m.client, project)
		if err != nil {
			return ctrl.Result{}, err
		}
		*project = *current
	}

	if !project.NamespaceManaged() {
		if err := namespacemanager.ClearResidualMode(ctx, m.client, m.apiReader, project); err != nil {
			return ctrl.Result{}, err
		}
	}
	// Full projects require a template. Admission defaults an omitted name on
	// ordinary writes. Older objects and system writes may still have an empty
	// name, so normalize it before resolving the template.
	if err := m.ensureTemplateName(ctx, project); err != nil {
		m.logger.Error(err, "failed to default the project template", "project", project.Name)
		return ctrl.Result{}, err
	}

	// add finalizer and remove labels
	if err := m.prepareProject(ctx, project); err != nil {
		m.logger.Error(err, "failed to update the project", "project", project.Name)
		return ctrl.Result{}, err
	}

	// A project made for an existing namespace takes over a namespace created again under its name and
	// records its UID, before anything below tells its namespace by that UID.
	if err := m.recordTheNamespaceTakenOver(ctx, project); err != nil {
		m.logger.Error(err, "failed to record the namespace the project takes over", "project", project.Name)
		return ctrl.Result{}, err
	}

	// A project made by hand is refused a main namespace that another Helm release owns until the project
	// takes it (helm.ErrForeignRelease, the HelmOwnership condition).
	if err := m.refuseForeignRelease(ctx, project); err != nil {
		if errors.Is(err, helm.ErrForeignRelease) {
			project.ClearConditions()
			_, err := m.failAndRequeue(ctx, project, v1alpha3.ProjectConditionHelmOwnership, err)
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, err
	}

	// read from the stored status, before this pass clears the conditions and sets them again
	applied := appliedBefore(project)

	// ClearConditions keeps HandoverPending, the record of a handover that has not finished.
	project.ClearConditions()
	project.SetObservedGeneration(project.Generation)

	// Refresh the namespace set from the live cluster BEFORE rendering. The schema-based renderer fans
	// its namespaced objects (NetworkPolicy, PodLoggingConfig) into every project namespace by reading
	// project.Status.Namespaces; without this pre-collect the render would use the stale status and
	// miss an additional namespace created in this very reconcile (the status is otherwise refreshed
	// only afterwards, and a status-only change does not re-trigger the render). The post-collect below
	// still runs to persist the final status.
	if nsStatus, err := m.collectNamespaceStatus(ctx, project); err != nil {
		m.logger.Error(err, "failed to pre-collect the project namespaces", "project", project.Name)
	} else {
		project.Status.Namespaces = nsStatus
	}

	if done, err := m.handleTemplate(ctx, project); done {
		return ctrl.Result{}, err
	}

	// reconcile standard fields (administrators, quota) regardless of the template
	m.logger.V(1).Info("reconcile the project standard fields", "project", project.Name)
	if err := m.reconcileStandardFields(ctx, project, applied); err != nil {
		m.logger.Error(err, "failed to reconcile the project standard fields", "project", project.Name)
		project.SetState(v1alpha3.ProjectStateError)
		project.SetConditionFalse(v1alpha3.ProjectConditionStandardFieldsApplied, err.Error())
		if updateErr := m.updateProjectStatus(ctx, project); updateErr != nil {
			return ctrl.Result{}, updateErr
		}
		return ctrl.Result{}, err
	}
	project.SetConditionTrue(v1alpha3.ProjectConditionStandardFieldsApplied)

	// the objects of spec.manifests of the template, applied as the user of the project
	manifests, manifestsErr := m.reconcileManifests(ctx, project)

	// refresh namespaces and quota usage in the status
	if nsStatus, err := m.collectNamespaceStatus(ctx, project); err != nil {
		m.logger.Error(err, "failed to collect the project namespaces", "project", project.Name)
	} else {
		project.Status.Namespaces = nsStatus
	}
	if usage, within, err := m.collectUsage(ctx, project); err != nil {
		m.logger.Error(err, "failed to collect the project quota usage", "project", project.Name)
	} else {
		project.Status.Usage = usage
		switch {
		case within == nil:
		case within.Status == corev1.ConditionTrue:
			project.SetConditionTrue(v1alpha3.ProjectConditionQuotaWithinLimits)
		default:
			project.SetConditionFalse(v1alpha3.ProjectConditionQuotaWithinLimits, within.Message)
		}
	}

	// the objects left from a Helm text release stay listed until they are deleted or unlabelled
	leftRecheck, err := m.refreshKeptObjects(ctx, project)
	if err != nil {
		m.logger.Error(err, "failed to check the objects left from the Helm text release", "project", project.Name)
		leftRecheck = leftObjectsRecheck
	}

	if project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed) || manifests.failed {
		project.SetState(v1alpha3.ProjectStateError)
	} else {
		project.SetState(v1alpha3.ProjectStateDeployed)
		if project.Spec.ManagementMode == v1alpha3.ManagementModeProject && !project.NamespaceManaged() {
			// The final metadata update and status write are separate. A
			// restart between them must also finish clearing the old link.
			project.Status.NamespaceUID = ""
			project.Status.NamespaceModeMigration = nil
			project.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
		}
	}
	if err := m.updateProjectStatus(ctx, project); err != nil {
		m.logger.Error(err, "failed to update the project status", "project", project.Name)
		return ctrl.Result{}, err
	}

	// what a handover kept from a Helm text release goes once the standard fields work
	recheck, err := m.deleteKeptObjects(ctx, project)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("delete the objects kept from the Helm text release: %w", err)
	}
	recheck = sooner(sooner(recheck, leftRecheck), manifests.recheck)

	// a refusal of the API server is retried with the backoff of the controller, once the status says it
	if manifestsErr != nil {
		return ctrl.Result{}, fmt.Errorf("reconcile the manifests of the template: %w", manifestsErr)
	}

	m.logger.Info("the project reconciled", "project", project.Name, "template", project.Spec.ProjectTemplateName)
	return backgroundRecheck(recheck), nil
}

// Timed checks of a live project do not inherit the priority of its first reconcile.
func backgroundRecheck(after time.Duration) ctrl.Result {
	if after <= 0 {
		return ctrl.Result{}
	}
	return ctrl.Result{RequeueAfter: after, Priority: ptr.To(handler.LowPriority)}
}

// sooner is the shorter of two recheck intervals, where zero means none.
func sooner(a, b time.Duration) time.Duration {
	if a == 0 || b > 0 && b < a {
		return b
	}
	return a
}

// failAndRequeue records a terminal-but-retriable template failure: it marks the project Errored, sets
// cond to False with the error text, persists the status and returns the error so the reconcile is
// requeued. It deliberately does NOT log — controller-runtime logs the returned error exactly once
// (the single-handling rule: an error is either logged or returned, never both).
func (m *Manager) failAndRequeue(ctx context.Context, project *v1alpha3.Project, cond string, err error) (bool, error) {
	project.SetState(v1alpha3.ProjectStateError)
	project.SetConditionFalse(cond, err.Error())
	if updateErr := m.updateProjectStatus(ctx, project); updateErr != nil {
		return true, updateErr
	}
	return true, err
}

// handleTemplate runs the template-based part of the reconciliation: resolving the template,
// validating the project against it and upgrading the helm release. The bool return value reports
// whether reconciliation must stop (an error already updated the status and the caller should return).
func (m *Manager) handleTemplate(ctx context.Context, project *v1alpha3.Project) (bool, error) {
	m.logger.V(1).Info("get the project template for project", "project", project.Name, "template", project.Spec.ProjectTemplateName)
	projectTemplate, err := m.projectTemplateByName(ctx, project.Spec.ProjectTemplateName)
	if project.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] != "" && project.ManagedThroughNamespace() {
		projectTemplate = new(v1alpha2.ProjectTemplate)
		err = m.apiReader.Get(ctx, client.ObjectKey{Name: project.Spec.ProjectTemplateName}, projectTemplate)
		if err == nil {
			ns, checkErr := m.mainNamespace(ctx, project)
			if checkErr != nil {
				return true, checkErr
			}
			ticket, checkErr := m.admittedPromotion(ctx, project, ns)
			if checkErr != nil {
				return true, checkErr
			}
			if err := m.recheckPromotion(ctx, project, ns, projectTemplate, ticket, true); err != nil {
				return true, err
			}
		}
	}
	if err != nil {
		return m.failAndRequeue(ctx, project, v1alpha3.ProjectConditionProjectTemplateFound,
			fmt.Errorf("get project template %q: %w", project.Spec.ProjectTemplateName, err))
	}

	if projectTemplate == nil {
		m.logger.Info("the project template not found for the project", "project", project.Name, "template", project.Spec.ProjectTemplateName)
		project.SetState(v1alpha3.ProjectStateError)
		project.SetConditionFalse(v1alpha3.ProjectConditionProjectTemplateFound, "The project template not found")
		if updateErr := m.updateProjectStatus(ctx, project); updateErr != nil {
			return true, updateErr
		}
		return true, nil
	}

	project.SetConditionTrue(v1alpha3.ProjectConditionProjectTemplateFound)
	project.SetTemplateGeneration(projectTemplate.Generation)

	m.logger.V(1).Info("validate the project spec", "project", project.Name, "template", projectTemplate.Name)
	if err = validate.Project(project, projectTemplate); err != nil {
		m.logger.Error(err, "failed to validate the project spec", "project", project.Name, "template", projectTemplate.Name)
		project.SetState(v1alpha3.ProjectStateError)
		project.SetConditionFalse(v1alpha3.ProjectConditionProjectValidated, err.Error())
		if updateErr := m.updateProjectStatus(ctx, project); updateErr != nil {
			return true, updateErr
		}
		return true, nil
	}

	project.SetConditionTrue(v1alpha3.ProjectConditionProjectValidated)

	m.logger.V(1).Info("upgrade resources for the project", "project", project.Name, "template", projectTemplate.Name)
	refs, err := m.upgradeResources(ctx, project, projectTemplate)
	if errors.Is(err, errProjectEnded) {
		return true, nil
	}
	if err != nil {
		return m.failAndRequeue(ctx, project, v1alpha3.ProjectConditionProjectResourcesUpgraded,
			fmt.Errorf("upgrade project resources: %w", err))
	}

	project.SetConditionTrue(v1alpha3.ProjectConditionProjectResourcesUpgraded)

	if err := m.applyTemplateRolesCondition(ctx, project, refs); err != nil {
		return m.failAndRequeue(ctx, project, v1alpha3.ProjectConditionTemplateRolesAllowed, err)
	}
	return false, nil
}

// upgradeResources installs/upgrades the project release and returns the binding roleRefs the template
// renders (for the TemplateRolesAllowed check). A schema-based template is rendered natively from its
// structured fields onto the project namespace as it is in the cluster and applied via UpgradeManifests;
// a template that still carries a resourcesTemplate string is rendered through the legacy helm engine.
// Either way an upgrade is prepared for what it drops from the deployed revision first (see transition.go).
//
// A project whose main namespace is gone is reapplied even when its release is up to date: the release
// hash says nothing about the cluster, and the namespace controller leaves a deleted project namespace
// to this reconcile. The reapply recreates the namespace with the objects of the release, the unmanaged
// ones of the main namespace included, and drops the record of the last apply of spec.manifests, so that reconcileManifests applies
// those objects in this reconcile instead of after manifestsReapply. A namespace that is still
// terminating is not reapplied: its objects cannot be created yet, and its deletion wakes the project.
//
// A Project that is being deleted is not upgraded at all: the garbage collector may be deleting it
// together with its namespace, and an upgrade with a changed release hash would create the namespace
// again just as a reapply would. Its deletion wakes the project, and the reconcile then deletes it.
//
// A project without a release is marked to keep its main namespace out of the release before the first
// install (helm.ErrNoRelease). A project an earlier version installed, and a marked project whose
// release still holds the namespace, get the namespace out of the release first and are then marked
// (helm.ErrNamespaceInRelease, see adoption.TakeNamespaceOutOfRelease). Either way the upgrade runs once
// more.
func (m *Manager) upgradeResources(ctx context.Context, project *v1alpha3.Project, template *v1alpha2.ProjectTemplate) ([]helm.BindingRoleRef, error) {
	if !project.DeletionTimestamp.IsZero() {
		return nil, nil
	}

	refs, err := m.upgradeResourcesOnce(ctx, project, template)
	err = m.checkUpgradeError(ctx, project, err)
	switch {
	case errors.Is(err, helm.ErrNoRelease):
		if err := m.markNamespaceOutsideRelease(ctx, project); err != nil {
			return nil, m.checkUpgradeError(ctx, project, err)
		}
	case errors.Is(err, helm.ErrNamespaceInRelease):
		if err := adoption.TakeNamespaceOutOfRelease(ctx, m.client, m.apiReader, m.helmClient, m.logger, project); err != nil {
			return nil, m.checkUpgradeError(ctx, project, err)
		}
		// The mark comes last: a marked project is one whose namespace the release no longer holds, and a
		// failure before it only repeats the steps above on the next reconcile.
		if !project.NamespaceOutsideRelease() {
			if err := m.markNamespaceOutsideRelease(ctx, project); err != nil {
				return nil, m.checkUpgradeError(ctx, project, err)
			}
		}
	default:
		return refs, err
	}
	refs, err = m.upgradeResourcesOnce(ctx, project, template)
	return refs, m.checkUpgradeError(ctx, project, err)
}

// A conflict in either apply or the handover between them can mean that
// DELETE won. Never write a failure status for an ended pair.
func (m *Manager) checkUpgradeError(ctx context.Context, project *v1alpha3.Project, err error) error {
	if err != nil && project.ManagedThroughNamespace() && !errors.Is(err, errProjectEnded) {
		if checkErr := m.checkMode(ctx, project); checkErr != nil {
			return checkErr
		}
	}
	return err
}

// finishRelease checks the Project directly after Helm writes a revision. A DELETE that
// raced the finalizer write may already have removed the Project or freed its name.
// Keep the release and namespace intact in either case.
func (m *Manager) finishRelease(ctx context.Context, project *v1alpha3.Project, outcome helm.ReleaseOutcome, releaseErr error) error {
	if releaseErr == nil && outcome.Applied {
		if _, err := readReconciledProject(ctx, m.apiReader, project); err != nil {
			return err
		}
	}
	if err := m.checkMode(ctx, project); err != nil {
		return err
	}
	if err := m.finishManifestHandover(ctx, project); err != nil {
		return err
	}
	return releaseErr
}

// mainNamespace reads a live, pinned pair in namespace mode. In particular,
// never let a cache miss enter the ordinary namespace creation path.
func (m *Manager) mainNamespace(ctx context.Context, project *v1alpha3.Project) (*corev1.Namespace, error) {
	if !project.ManagedThroughNamespace() {
		ns := new(corev1.Namespace)
		err := m.client.Get(ctx, client.ObjectKey{Name: project.Name}, ns)
		return ns, err
	}
	ns, err := namespacemanager.ReadManagedNamespace(ctx, m.client, m.apiReader, project)
	if err != nil {
		return nil, err
	}
	if ns == nil {
		return nil, errProjectEnded
	}
	return ns, nil
}

func (m *Manager) checkMode(ctx context.Context, project *v1alpha3.Project) error {
	if !project.ManagedThroughNamespace() {
		return nil
	}
	_, err := m.mainNamespace(ctx, project)
	return err
}

// upgradeResourcesOnce is one attempt of upgradeResources.
func (m *Manager) upgradeResourcesOnce(ctx context.Context, project *v1alpha3.Project, template *v1alpha2.ProjectTemplate) ([]helm.BindingRoleRef, error) {
	liveLabels := map[string]string{}
	reapply := false
	// uid is the UID of the main namespace the apply of a project whose namespace stays out of the
	// release is for (see applyMainNamespace).
	var uid types.UID
	// foreign is set for a namespace that names another Helm release (see applyMainNamespace).
	foreign := false
	namespace, err := m.mainNamespace(ctx, project)
	switch {
	case err == nil:
		liveLabels = namespace.Labels
		uid = namespace.UID
		foreign = helm.ForeignRelease(namespace, helm.ReleaseName(project.Name)) != ""
		// A namespace the controller created that the apply never reached was created by a pass cut off
		// before its upgrade: the release, up to date, would not put its objects into it. It is restored
		// as a namespace that is gone is.
		if project.NamespaceOutsideRelease() {
			restore, err := m.createdButNeverApplied(ctx, namespace)
			if err != nil {
				return nil, err
			}
			if restore {
				m.logger.Info("the main namespace was created but never applied, restore the objects of the release into it", "project", project.Name)
				reapply = true
				m.manifestsApplied.Delete(project.Name)
			}
		}
	case apierrors.IsNotFound(err) && !project.ManagedThroughNamespace():
		reapply = true
		m.manifestsApplied.Delete(project.Name)
		// The release does not hold the main namespace of such a project, so it cannot create it: the
		// namespace is created first for the objects of the release to land in.
		if project.NamespaceOutsideRelease() {
			created, err := m.createMainNamespace(ctx, project)
			if err != nil {
				return nil, err
			}
			uid = created
		}
	default:
		return nil, fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}

	// The namespace as the template makes it, which only a first install or a restore of the namespace
	// hands out, is applied from inside the release, before Helm records it (see helm.ApplyNamespace): an
	// apply after the record would be lost for good to a leader cut off in between, as the next reconcile
	// finds the release up to date.
	applyOnce := func(ctx context.Context, once *unstructured.Unstructured) error {
		return m.applyNamespaceAs(ctx, project, withoutKeep(once), uid, mainNamespaceCreateFieldOwner)
	}

	if isStructured(template) {
		manifests, err := render.ManifestsOnto(template, project, liveLabels)
		if err != nil {
			return nil, fmt.Errorf("render the project template: %w", err)
		}
		outcome, err := m.helmClient.UpgradeManifests(ctx, project, manifests, m.beforeUpgrade(project), reapply, applyOnce)
		if err := m.finishRelease(ctx, project, outcome, err); err != nil {
			return nil, err
		}
		if !outcome.Applied {
			// The release was already up to date, so the apply short-circuited without post-rendering.
			// Recompute the role refs from the manifests (a pure function of the manifests) so the
			// condition stays accurate on no-op reconciles.
			outcome, err = m.helmClient.AnalyzeManifests(project, manifests)
			if err != nil {
				// The release is already applied; an analysis hiccup must not fail the reconcile.
				m.logger.Error(err, "failed to analyze the project manifests", "project", project.Name, "template", template.Name)
				return nil, nil
			}
		}
		if err := m.applyMainNamespace(ctx, project, outcome, uid, foreign); err != nil {
			return nil, err
		}
		return outcome.RoleRefs, nil
	}

	legacy := LegacyTemplate(template)
	outcome, err := m.helmClient.Upgrade(ctx, project, legacy, m.beforeUpgrade(project), reapply, applyOnce)
	if err := m.finishRelease(ctx, project, outcome, err); err != nil {
		return nil, err
	}
	if !outcome.Applied {
		outcome, err = m.helmClient.AnalyzeRendered(project, legacy)
		if err != nil {
			m.logger.Error(err, "failed to analyze the project template", "project", project.Name, "template", template.Name)
			return nil, nil
		}
	}
	if err := m.applyMainNamespace(ctx, project, outcome, uid, foreign); err != nil {
		return nil, err
	}
	return outcome.RoleRefs, nil
}

// mainNamespaceFieldOwner is the field manager of the labels and annotations the controller applies to
// the main namespace of a project that stays out of its release.
const mainNamespaceFieldOwner = naming.NamespaceFieldOwner

// mainNamespaceCreateFieldOwner is the field manager that creates the main namespace of such a project
// when it is gone. It is not mainNamespaceFieldOwner, so that the apply alone decides which labels and
// annotations of the template the namespace carries.
const mainNamespaceCreateFieldOwner = naming.NamespaceCreateFieldOwner

// keepFieldOwner owns the keep annotation that applyKeep maintains separately from the main
// namespace apply when the namespace does not belong to another Helm release.
const keepFieldOwner = naming.KeepFieldOwner

// errNamespaceReplaced is returned when the main namespace the apply was for is gone or was created
// again: the next reconcile reads the namespace afresh.
var errNamespaceReplaced = errors.New("the namespace was deleted or created again since it was read")

// errNamespaceAppeared is returned when the main namespace the controller was about to create appeared
// in the meantime: the next reconcile checks whose it is before it takes it.
var errNamespaceAppeared = errors.New("the namespace appeared since it was read")

// refuseForeignRelease returns helm.ErrForeignRelease for a project made by hand whose main namespace
// another Helm release owns while the namespace does not carry the label of the project yet. The
// namespace stays out of the release of the project, so the metadata of that release would not stop the
// project, but the project does not take a namespace whose owner did not give it up, as a project whose
// release holds its namespace does not. Once the project has taken the namespace, a release named on it
// does not stop the project. A project made for an existing namespace takes it as it is.
func (m *Manager) refuseForeignRelease(ctx context.Context, project *v1alpha3.Project) error {
	if project.Adopted() {
		return nil
	}
	namespace := new(corev1.Namespace)
	switch err := m.client.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}
	if namespace.Labels[v1alpha3.ResourceLabelProject] == project.Name {
		return nil
	}
	if foreign := helm.ForeignRelease(namespace, helm.ReleaseName(project.Name)); foreign != "" {
		return fmt.Errorf("%w %q", helm.ErrForeignRelease, foreign)
	}
	return nil
}

// markNamespaceOutsideRelease marks a project whose release does not hold its main namespace -- it has no
// release yet, or the namespace was taken out of it -- to keep the namespace out of the release
// (v1alpha3.ProjectAnnotationNamespaceOutsideRelease). The write is conditional on the
// resourceVersion of the project as read: a project changed since then is reconciled again.
func (m *Manager) markNamespaceOutsideRelease(ctx context.Context, project *v1alpha3.Project) error {
	marked := project.DeepCopy()
	if marked.Annotations == nil {
		marked.Annotations = make(map[string]string, 1)
	}
	marked.Annotations[v1alpha3.ProjectAnnotationNamespaceOutsideRelease] = "true"
	if err := m.client.Patch(ctx, marked, client.MergeFromWithOptions(project, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("mark the '%s' project to keep its namespace out of its release: %w", project.Name, err)
	}
	project.Annotations = marked.Annotations
	project.ResourceVersion = marked.ResourceVersion
	m.logger.Info("the namespace of the project stays out of its release", "project", project.Name)
	return nil
}

// applyMainNamespace applies the main namespace of a project that stays out of its release as the render
// made it: the labels and annotations of the project and its template. The apply runs on every
// reconcile, also when the release was up to date, so a namespace whose earlier apply failed gets them;
// an apply that the cache shows would change nothing is not sent (see namespaceApplied), so a pass that
// finds the namespace as it was, such as the one of every project after a start of the controller, makes
// no request for it. A main namespace that the template renders as unmanaged
// gets the labels and annotations of the template once, where the render creates the unmanaged objects,
// under the field manager that creates the namespace; the apply of every reconcile carries only the keys
// of the module then, and does not take the ones of the template off.
//
// Each apply carries the UID of the namespace it is for: an apply by name alone would create a namespace
// that was deleted since it was read, without the objects of the release, or take a namespace created
// again by somebody else. The API server refuses such an apply with a conflict, and the next reconcile
// reads the namespace afresh. An outcome without a namespace, the case of any other project, does
// nothing.
//
// The helm.sh/resource-policy: keep annotation has a field manager of its own (applyKeep), and no other
// write of the controller carries it. A namespace that names another Helm release (foreign) does not get
// it: no release of the project, of this controller or of an older one, ever holds such a namespace -- an
// older controller stops at HelmOwnership instead of taking it -- so there is no upgrade of ours to guard
// it from, and keep would change what a helm upgrade of its own release does to it.
func (m *Manager) applyMainNamespace(ctx context.Context, project *v1alpha3.Project, outcome helm.ReleaseOutcome, uid types.UID, foreign bool) error {
	if outcome.Namespace == nil {
		return nil
	}
	// keep comes first, under its own field manager: the namespace apply below no longer carries it, and
	// would take off a keep that only it owned.
	if err := m.applyKeep(ctx, outcome.Namespace.GetName(), uid, foreign); err != nil {
		return err
	}
	if outcome.NamespaceOnce != nil {
		once := withoutKeep(outcome.NamespaceOnce)
		if err := m.applyNamespaceAs(ctx, project, once, uid, mainNamespaceCreateFieldOwner); err != nil {
			return err
		}
	}
	return m.applyNamespaceAs(ctx, project, withoutKeep(outcome.Namespace), uid, mainNamespaceFieldOwner)
}

// A foreign release may depend on its own keep during upgrade. Read all owners
// from the API server before removing a keep left solely by this controller.
func (m *Manager) applyKeep(ctx context.Context, name string, uid types.UID, foreign bool) error {
	keep := new(unstructured.Unstructured)
	keep.SetAPIVersion("v1")
	keep.SetKind("Namespace")
	keep.SetName(name)
	keep.SetAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
	if !foreign && m.namespaceApplied(ctx, keep, uid, keepFieldOwner) {
		return nil
	}
	var live corev1.Namespace
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: name}, &live); err != nil {
		if apierrors.IsNotFound(err) {
			return errNamespaceReplaced
		}
		return err
	}
	if uid == "" || live.UID != uid || live.ResourceVersion == "" || !live.DeletionTimestamp.IsZero() {
		return errNamespaceReplaced
	}
	if (helm.ForeignRelease(&live, helm.ReleaseName(name)) != "") != foreign {
		return fmt.Errorf("Helm ownership of namespace %s changed during reconcile", name)
	}
	if !foreign {
		keep.SetUID(uid)
		keep.SetResourceVersion(live.ResourceVersion)
		return m.client.Apply(ctx, client.ApplyConfigurationFromUnstructured(keep), client.FieldOwner(keepFieldOwner), client.ForceOwnership)
	}
	if live.Annotations[helm.ResourcePolicy] != helm.ResourcePolicyKeep || !controllerOwnsKeep(live.ManagedFields) {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
		"uid": uid, "resourceVersion": live.ResourceVersion, "annotations": map[string]any{helm.ResourcePolicy: nil},
	}})
	if err != nil {
		return err
	}
	return m.client.Patch(ctx, &live, client.RawPatch(types.MergePatchType, patch))
}

func controllerOwnsKeep(entries []metav1.ManagedFieldsEntry) bool {
	path := fieldpath.MakePathOrDie("metadata", "annotations", helm.ResourcePolicy)
	ours := false
	for _, entry := range entries {
		if entry.Subresource != "" {
			continue
		}
		if entry.APIVersion != "v1" || entry.FieldsType != "FieldsV1" || entry.FieldsV1 == nil {
			return false
		}
		set := fieldpath.NewSet()
		if err := set.FromJSON(bytes.NewReader(entry.FieldsV1.Raw)); err != nil {
			return false
		}
		if !set.Has(path) {
			continue
		}
		if !slices.Contains(namespaceFieldOwners, entry.Manager) {
			return false
		}
		ours = true
	}
	return ours
}

// Only the dedicated keep writer manages the release policy.
func withoutKeep(namespace *unstructured.Unstructured) *unstructured.Unstructured {
	if _, ok := namespace.GetAnnotations()[helm.ResourcePolicy]; !ok {
		return namespace
	}
	stripped := namespace.DeepCopy()
	annotations := stripped.GetAnnotations()
	delete(annotations, helm.ResourcePolicy)
	stripped.SetAnnotations(annotations)
	return stripped
}

// withoutTemplateParameters returns the namespace without the labels and annotations of the template
// parameters when the project is managed through its namespace, and the namespace itself otherwise.
func withoutTemplateParameters(namespace *unstructured.Unstructured, throughNamespace bool) *unstructured.Unstructured {
	if !throughNamespace {
		return namespace
	}
	stripped := namespace.DeepCopy()
	labels, annotations := stripped.GetLabels(), stripped.GetAnnotations()
	for _, key := range naming.TemplateParameterLabels {
		delete(labels, key)
	}
	for _, key := range naming.TemplateParameterAnnotations {
		delete(annotations, key)
	}
	stripped.SetLabels(labels)
	stripped.SetAnnotations(annotations)
	return stripped
}

// applyNamespaceAs applies the namespace of the UID under the field manager owner, unless the cache shows
// that the apply would change nothing.
func (m *Manager) applyNamespaceAs(ctx context.Context, project *v1alpha3.Project, namespace *unstructured.Unstructured, uid types.UID, owner string) error {
	if uid == "" {
		return fmt.Errorf("apply the '%s' namespace: %w", namespace.GetName(), errNamespaceReplaced)
	}
	namespace = withoutTemplateParameters(namespace, project.ManagedThroughNamespace() && project.Spec.ManagementMode != v1alpha3.ManagementModeProject)
	if m.namespaceApplied(ctx, namespace, uid, owner) {
		return nil
	}
	apply := namespace.DeepCopy()
	if project.ManagedThroughNamespace() {
		live, err := m.mainNamespace(ctx, project)
		if err != nil {
			return err
		}
		if live.UID != uid || live.Name != namespace.GetName() || live.ResourceVersion == "" {
			return errNamespaceReplaced
		}
		apply.SetResourceVersion(live.ResourceVersion)
	}
	apply.SetUID(uid)
	switch err := m.client.Apply(ctx, client.ApplyConfigurationFromUnstructured(apply), client.FieldOwner(owner), client.ForceOwnership); {
	case apierrors.IsConflict(err), apierrors.IsNotFound(err):
		return fmt.Errorf("apply the '%s' namespace: %w: %w", namespace.GetName(), errNamespaceReplaced, err)
	case err != nil:
		return fmt.Errorf("apply the '%s' namespace: %w", namespace.GetName(), err)
	}
	return nil
}

// createMainNamespace creates the main namespace of a project that stays out of its release when it is
// gone, with the labels that make it the namespace of the project, and returns its UID. The heritage
// label is left to the apply that follows: a main namespace that the template renders as unmanaged does
// not carry it. A namespace that
// appeared in the meantime is not taken: the next reconcile checks whose it is first. A project made for
// an existing namespace records the UID of the new one: the UID of the namespace the project was made
// for no longer names its namespace.
func (m *Manager) createMainNamespace(ctx context.Context, project *v1alpha3.Project) (types.UID, error) {
	namespace := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: project.Name,
			Labels: map[string]string{
				v1alpha3.ResourceLabelProject:         project.Name,
				v1alpha3.NamespaceLabelOutsideRelease: "true",
			},
		},
	}
	if project.Adopted() {
		namespace.Labels[v1alpha3.NamespaceLabelAdopted] = "true"
	}
	switch err := m.client.Create(ctx, namespace, client.FieldOwner(mainNamespaceCreateFieldOwner)); {
	case apierrors.IsAlreadyExists(err):
		return "", fmt.Errorf("create the '%s' namespace: %w", project.Name, errNamespaceAppeared)
	case err != nil:
		return "", fmt.Errorf("create the '%s' namespace: %w", project.Name, err)
	}

	uid := string(namespace.UID)
	if !project.Adopted() || uid == "" || project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] == uid {
		return namespace.UID, nil
	}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := readReconciledProject(ctx, m.client, project)
		if err != nil {
			return err
		}
		if current.Annotations == nil {
			current.Annotations = make(map[string]string, 1)
		}
		current.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = uid
		if err := m.client.Update(ctx, current); err != nil {
			return err
		}
		project.Annotations = current.Annotations
		project.ResourceVersion = current.ResourceVersion
		return nil
	}); err != nil {
		return "", fmt.Errorf("record the UID of the '%s' namespace: %w", project.Name, err)
	}
	return namespace.UID, nil
}

// applyTemplateRolesCondition evaluates the roleRefs rendered by a template and sets the
// TemplateRolesAllowed condition: False (naming every offending binding/role) when a binding grants
// a forbidden role, True otherwise.
func (m *Manager) applyTemplateRolesCondition(ctx context.Context, project *v1alpha3.Project, refs []helm.BindingRoleRef) error {
	var offending []string
	for _, ref := range refs {
		// The disabled annotation and the allow-list only concern ClusterRole references.
		if ref.RoleKind != "ClusterRole" {
			continue
		}
		projectBinding := ref.BindingKind == v1alpha3.ProjectRoleBindingKind || ref.BindingKind == v1alpha3.ClusterProjectRoleBindingKind
		reason, err := m.roleViolation(ctx, ref.RoleName, projectBinding)
		if err != nil {
			// Fail closed: a transient API error must not let a possibly-forbidden role pass as allowed.
			// Returning the error requeues the reconcile and leaves the previous condition untouched.
			return fmt.Errorf("verify template role %q: %w", ref.RoleName, err)
		}
		if reason != "" {
			offending = append(offending, fmt.Sprintf("%s %q grants ClusterRole %q (%s)", ref.BindingKind, ref.BindingName, ref.RoleName, reason))
		}
	}

	if len(offending) > 0 {
		// The render order is non-deterministic; sort so the condition message is stable across reconciles.
		slices.Sort(offending)
		project.SetConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed,
			fmt.Sprintf("The template renders bindings that grant roles forbidden in projects: %s.", strings.Join(offending, "; ")))
		return nil
	}
	project.SetConditionTrue(v1alpha3.ProjectConditionTemplateRolesAllowed)
	return nil
}

// roleViolation returns a non-empty reason when a ClusterRole must not be granted via a project
// binding. enforceAllowList is set for ProjectRoleBinding/ClusterProjectRoleBinding references,
// which are restricted to the PRB/CPRB allow-list; native RoleBinding/ClusterRoleBinding references
// are only checked for the disabled annotation. A native binding to a deprecated alias, a role with
// the deprecated-replaced-by annotation such as d8:use:role:admin, is allowed: user-authz keeps these
// aliases so that the plain RoleBindings made before keep working, the ones a template renders
// included, and only a new ProjectRoleBinding or ClusterProjectRoleBinding to one is refused.
func (m *Manager) roleViolation(ctx context.Context, name string, enforceAllowList bool) (string, error) {
	if enforceAllowList && !rolebinding.IsRoleAllowed(name) {
		return "not in the allowed project role list: d8:project:*, d8:namespace:*, their capabilities and d8:custom:*", nil
	}

	clusterRole := &rbacv1.ClusterRole{}
	if err := m.client.Get(ctx, client.ObjectKey{Name: name}, clusterRole); err != nil {
		if apierrors.IsNotFound(err) {
			// A missing role cannot be granted; existence is enforced by the binding webhook, not here.
			return "", nil
		}
		// Fail closed: propagate transient errors so the caller requeues instead of reporting the
		// role as allowed (the previous behaviour silently masked API-server hiccups).
		return "", fmt.Errorf("get cluster role %q: %w", name, err)
	}

	if clusterRole.Annotations[rolebinding.AnnotationDisabledForProjects] != "true" {
		return "", nil
	}
	if replacedBy := clusterRole.Annotations[rolebinding.AnnotationDeprecatedReplacedBy]; !enforceAllowList && replacedBy != "" {
		m.logger.Info("a template binds a deprecated role; bind the role that replaced it", "role", name, "replacedBy", replacedBy)
		return "", nil
	}
	return "disabled for direct use in projects", nil
}

// HandleVirtual inventories unowned namespaces onto a virtual project. It does
// not create, stamp, or recreate namespaces — delete stays delete.
func (m *Manager) HandleVirtual(ctx context.Context, project *v1alpha3.Project) (ctrl.Result, error) {
	namespaces := new(corev1.NamespaceList)
	if err := m.client.List(ctx, namespaces); err != nil {
		m.logger.Error(err, "failed to list namespaces", "project", project.Name)
		return ctrl.Result{}, err
	}

	claimed, err := m.realProjectNames(ctx)
	if err != nil {
		m.logger.Error(err, "failed to list projects", "project", project.Name)
		return ctrl.Result{}, err
	}

	var involvedNamespaces []string
	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		if VirtualProjectName(ns) != project.Name {
			continue
		}
		if _, taken := claimed[ns.Name]; taken {
			continue
		}
		involvedNamespaces = append(involvedNamespaces, ns.Name)
	}

	if err := m.updateVirtualProject(ctx, project, involvedNamespaces); err != nil {
		m.logger.Error(err, "failed to update the virtual project", "project", project.Name)
		return ctrl.Result{}, err
	}

	m.logger.V(1).Info("the virtual project reconciled", "project", project.Name)
	return ctrl.Result{}, nil
}

func (m *Manager) refreshVirtualProjects(ctx context.Context) error {
	for _, name := range []string{DeckhouseProjectName, DefaultProjectName} {
		project := new(v1alpha3.Project)
		if err := m.client.Get(ctx, client.ObjectKey{Name: name}, project); err != nil {
			return fmt.Errorf("get the '%s' virtual project: %w", name, err)
		}
		if _, err := m.HandleVirtual(ctx, project); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes the resources of a project.
func (m *Manager) Delete(ctx context.Context, project *v1alpha3.Project) (ctrl.Result, error) {
	if stopped, err := m.protectReleasedProject(ctx, project); stopped || err != nil {
		return ctrl.Result{}, err
	}
	if project.ReturningToNamespace() {
		return ctrl.Result{}, fmt.Errorf("cannot delete a Project with an unfinished namespace return")
	}
	if project.NamespaceManaged() {
		return m.releaseNamespaceProject(ctx, project)
	}
	if _, issued := m.deletesIssued.Load(project.UID); !issued && !project.DeletionTimestamp.IsZero() {
		// A stale event must not start cleanup of a replacement project with the same name.
		current, err := readReconciledProject(ctx, m.apiReader, project)
		if errors.Is(err, errProjectEnded) {
			return ctrl.Result{}, nil
		}
		if err != nil {
			return ctrl.Result{}, m.deletionFailure(ctx, project, "ProjectReadFailed", "read the project before cleanup", err)
		}
		if !controllerutil.ContainsFinalizer(current, v1alpha3.ProjectFinalizer) {
			m.reportOtherFinalizers(ctx, current)
			return ctrl.Result{}, nil
		}
		if project.Status.State != v1alpha3.ProjectStateDeleting {
			// Publish before cleanup: the uninstall alone can take a long time.
			m.reportDeletion(ctx, project, "", "", "")
		}
	}
	m.Forget(project.Name)

	// The deletes are issued once per deletion of the project; the passes that follow only wait for the
	// namespace to go, and send none of them again. A new leader issues them once more.
	kept, err := m.issueDeletes(ctx, project)
	if err != nil {
		return ctrl.Result{}, err
	}

	// The deletes above are only issued; nothing waits for them. The removal of the namespace is what
	// takes the time: every object inside has to go first. Dropping the finalizer here would make the
	// Project vanish while the namespace is still Terminating -- so "kubectl delete project" returns
	// at once, where "kubectl delete ns" used to block until the environment was gone, and a script
	// that relied on that ordering breaks. The finalizer therefore stays until the namespace is really
	// gone; the Project sits in Terminating exactly as long as its namespace does, which is what the
	// old contract promised.
	//
	// The namespace is read past the cache: a cache that has not seen it yet, or still has an older
	// copy, would make the finalizer go and leave behind a namespace that carries the project label.
	namespace := new(corev1.Namespace)
	switch err := m.apiReader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case err == nil:
		if namespace.DeletionTimestamp.IsZero() {
			if !ownsNamespace(project, namespace) {
				// A namespace named like the project that the project did not make: one created after
				// the namespace of the project was gone, or one the project never took over because
				// another Helm release owns it. Nothing here deletes it, so waiting for it would keep
				// the Project, and the finalizer nobody else may remove, forever. It is left as it
				// is. A namespace created after the deletion began is adopted into a project of its
				// own once this one is gone; one that was there all along waits for its next change.
				m.logger.Info("the namespace named like the project is not the project's, leaving it", "project", project.Name, "namespace", namespace.UID)
				break
			}
			if kept {
				// The template keeps the namespace, or cannot say whether it does: the project does not
				// delete it. The namespace keeps the label of a project that is gone, and the orphaned label
				// lets whoever may delete or update it do so (see namespacemanager.LabelOrphaned).
				state := v1alpha3.OrphanedKept
				if err := namespacemanager.LabelOrphaned(ctx, m.client, namespace, &state); err != nil {
					return ctrl.Result{}, m.deletionFailure(ctx, project, "NamespaceLabelFailed", "mark the retained namespace", err)
				}
				m.logger.Info("the project namespace is kept, leaving it", "project", project.Name)
				break
			}
			m.reportDeletion(ctx, project, v1alpha3.ProjectConditionNamespaceDeleted, "NamespaceDeletionPending",
				fmt.Sprintf("waiting for deletion of the %q namespace to start", project.Name))
			m.logger.Info("the project namespace is not terminating yet, waiting", "project", project.Name)
			return ctrl.Result{RequeueAfter: namespaceDeletionPoll}, nil
		}
		// Terminating: Kubernetes is purging the contents, or something in there holds a finalizer
		// and the namespace never finishes. Say so where "kubectl describe project" shows it, and
		// check less and less often the longer it takes. The message names the moment the
		// namespace started terminating rather than the time elapsed, so an unchanged situation
		// produces an identical condition and no status write: a namespace stuck for good must not
		// cost an etcd revision per poll.
		// A namespace that Kubernetes finalized -- nothing left in spec.finalizers or metadata.finalizers
		// -- and that is still there missed the last step of its deletion; a delete removes it. It goes on
		// the UID read, so it never takes a namespace created again.
		if len(namespace.Spec.Finalizers) == 0 && len(namespace.Finalizers) == 0 && ownsNamespace(project, namespace) {
			uid := namespace.UID
			m.logger.Info("the project namespace is finalized but still there, delete it again", "project", project.Name, "namespace", uid)
			if err := m.client.Delete(ctx, namespace, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
				err = fmt.Errorf("delete the finalized '%s' namespace: %w", project.Name, err)
				return ctrl.Result{}, m.deletionFailure(ctx, project, "NamespaceDeletionFailed", "delete the finalized namespace", err)
			}
		}
		terminatingFor := time.Since(namespace.DeletionTimestamp.Time)
		message := fmt.Sprintf("waiting for the '%s' namespace to be deleted (terminating since %s); %s",
			project.Name, namespace.DeletionTimestamp.UTC().Format(time.RFC3339), namespaceTerminationSummary(namespace))
		m.reportDeletion(ctx, project, v1alpha3.ProjectConditionNamespaceDeleted, namespaceDeletionReason(namespace), message)
		poll := namespaceDeletionPollFor(terminatingFor)
		m.logger.Info("the project namespace is still terminating, waiting",
			"project", project.Name, "terminatingFor", terminatingFor.Round(time.Second), "nextCheck", poll)
		return ctrl.Result{RequeueAfter: poll}, nil
	case !apierrors.IsNotFound(err):
		err = fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
		return ctrl.Result{}, m.deletionFailure(ctx, project, "NamespaceReadFailed", "read the namespace", err)
	}

	// Retry a failed finalizer update without repeating a successful uninstall.
	if err := m.removeFinalizer(ctx, project); err != nil {
		if !errors.Is(err, errProjectEnded) && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, m.deletionFailure(ctx, project, "FinalizerRemovalFailed", "remove the project finalizer", err)
		}
	} else {
		m.reportOtherFinalizers(ctx, project)
	}
	m.deletesIssued.Delete(project.UID)
	m.logger.Info("project cleanup completed", "project", project.Name)
	return ctrl.Result{}, nil
}

func (m *Manager) forgetKeptNamespaceObjects(ctx context.Context, project *v1alpha3.Project) error {
	var list corev1.NamespaceList
	if err := m.apiReader.List(ctx, &list, client.MatchingLabels{v1alpha3.ResourceLabelProject: project.Name}); err != nil {
		return fmt.Errorf("list namespaces kept on deletion of project %s: %w", project.Name, err)
	}
	// Always exclude the main namespace: if it disappeared since the template check, a
	// namesake may already hold objects with the same names as the ones in this revision.
	kept := map[string]struct{}{project.Name: {}}
	for _, ns := range list.Items {
		kept[ns.Name] = struct{}{}
	}
	return m.helmClient.ForgetKeptNamespaceObjects(ctx, project.Name, kept)
}

// issueDeletes issues the deletes of a project that is being deleted -- its administrators binding, the
// binding of its manifests, the cluster-scoped objects a switch left, its namespace unless the template
// keeps it, and the uninstall of its release -- and reports whether the template keeps the namespace.
// It does so once per deletion: a later pass gets the answer it recorded, and sends nothing.
func (m *Manager) issueDeletes(ctx context.Context, project *v1alpha3.Project) (bool, error) {
	if kept, ok := m.deletesIssued.Load(project.UID); ok {
		return kept.(bool), nil
	}

	// delete the auto-managed cluster-scoped standard-field objects (administrators binding)
	if err := m.deleteStandardFields(ctx, project); err != nil {
		return false, m.deletionFailure(ctx, project, "AdministratorsDeletionFailed", "delete the administrators binding", err)
	}

	// the user that applied the manifests of the template loses its rights first; the objects it
	// applied are in the namespaces of the project and go with them
	if err := m.deleteManifestsBinding(ctx, project); err != nil {
		return false, m.deletionFailure(ctx, project, "ManifestsBindingDeletionFailed", "delete the manifests binding", err)
	}

	// the cluster-scoped objects a switch left go with the project; the others go with its namespaces
	if err := m.deleteLeftClusterObjects(ctx, project); err != nil {
		return false, m.deletionFailure(ctx, project, "ClusterObjectsDeletionFailed", "delete the retained cluster-scoped objects", err)
	}

	// The namespace of the project is deleted here, by its UID, rather than by the uninstall below: Helm
	// deletes the objects of a release by name, so it would delete a namespace created under the same
	// name after this one is gone just the same. The uninstall leaves the namespace out (see
	// helm.Client.Delete).
	fate, err := m.namespaceKeptOnDelete(ctx, project)
	if err != nil {
		return false, m.deletionFailure(ctx, project, "NamespacePolicyFailed", "determine whether to retain the namespace", err)
	}
	kept := fate != namespaceDeleted
	if !kept {
		if err := m.deleteOwnNamespace(ctx, project); err != nil {
			return false, m.deletionFailure(ctx, project, "NamespaceDeletionFailed", "delete the project namespace", err)
		}
	}

	if fate == namespaceKeptUnknown {
		// Read actual namespace membership before changing the release or uninstalling it.
		// This includes additional namespaces retained after a change of edition.
		if err := m.forgetKeptNamespaceObjects(ctx, project); err != nil {
			return false, m.deletionFailure(ctx, project, "ReleasePreparationFailed", "exclude retained objects from the Helm release", err)
		}
	} else if err := m.forgetObjectsOfALostNamespace(ctx, project); err != nil {
		return false, m.deletionFailure(ctx, project, "ReleasePreparationFailed", "exclude objects of a replaced namespace from the Helm release", err)
	}

	// delete helm-managed resources
	if err := m.helmClient.Delete(ctx, project.Name); err != nil {
		return false, m.deletionFailure(ctx, project, "ReleaseDeletionFailed", "uninstall the Helm release", err)
	}

	m.deletesIssued.Store(project.UID, kept)
	return kept, nil
}

// forgetObjectsOfALostNamespace keeps the objects of the main namespace out of the uninstall of the
// release when the namespace named like the project, as read past the cache, is gone or is not the
// project's: the objects of the release went with the namespace of the project, and those of the same
// names in a namespace created again belong to whoever created it.
func (m *Manager) forgetObjectsOfALostNamespace(ctx context.Context, project *v1alpha3.Project) error {
	namespace := new(corev1.Namespace)
	switch err := m.apiReader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	case ownsNamespace(project, namespace):
		return nil
	}
	return m.helmClient.ForgetMainNamespaceObjects(ctx, project.Name)
}

// ownsNamespace reports whether the namespace named like the project is the main namespace of the
// project: the release of the project labels it with the project. Only the module sets the label, so
// a namespace created by anyone else after the namespace of the project was deleted does not have it.
func ownsNamespace(project *v1alpha3.Project, namespace *corev1.Namespace) bool {
	if namespace.Labels[v1alpha3.ResourceLabelProject] != project.Name {
		return false
	}
	// A project made for an existing namespace records the UID of its namespace: a namespace under the
	// name with another UID was created after that one, and is not the project's even with its label.
	recorded, ok := project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	return !ok || recorded == string(namespace.UID)
}

// namespaceFate is what the deletion of a project does with its main namespace.
type namespaceFate int

const (
	// namespaceDeleted: the deletion of the project deletes the namespace, or there is none to keep.
	namespaceDeleted namespaceFate = iota
	// namespaceKeptByTemplate: the template keeps the namespace.
	namespaceKeptByTemplate
	// namespaceKeptUnknown: the template is gone or does not render, so the namespace stays as it is.
	namespaceKeptUnknown
)

// namespaceKeptOnDelete decides whether the deletion of the project leaves its main namespace. It reads
// the namespace past the cache, and only a live namespace of the project needs a decision. The project
// template decides, as it did when the namespace was in the release of the project: a Namespace that
// the template renders with the projects.deckhouse.io/unmanaged label or the helm.sh/resource-policy:
// keep annotation stays. The marks on the live namespace do not count: anybody who may update the
// namespace could put them there, and the controller puts keep on every project namespace.
//
// A template that is gone or no longer renders cannot say: the namespace stays then with everything in
// it, as losing it with its contents cannot be undone, and the project gets an event that names the
// reason. The project is deleted all the same.
func (m *Manager) namespaceKeptOnDelete(ctx context.Context, project *v1alpha3.Project) (namespaceFate, error) {
	namespace := new(corev1.Namespace)
	switch err := m.apiReader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		return namespaceDeleted, nil
	case err != nil:
		return namespaceDeleted, fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}
	if !namespace.DeletionTimestamp.IsZero() || !ownsNamespace(project, namespace) {
		return namespaceDeleted, nil
	}

	template, err := m.projectTemplateByName(ctx, project.Spec.ProjectTemplateName)
	if err != nil {
		return namespaceDeleted, err
	}
	var reason string
	if template == nil {
		reason = fmt.Sprintf("the '%s' project template is gone", project.Spec.ProjectTemplateName)
	} else {
		kept, err := m.templateKeepsNamespace(project, template)
		if err == nil {
			if !kept {
				return namespaceDeleted, nil
			}
			m.logger.Info("the template keeps the project namespace", "project", project.Name, "template", template.Name)
			return namespaceKeptByTemplate, nil
		}
		reason = fmt.Sprintf("the '%s' project template does not render: %v", template.Name, err)
	}

	m.logger.Info("the project namespace stays, as the template cannot say whether it keeps it", "project", project.Name, "reason", reason)
	if m.recorder != nil {
		m.recorder.Eventf(project, corev1.EventTypeWarning, "NamespaceKept",
			"The '%s' namespace and the additional namespaces of the project are left in place because %s, and it is unknown whether the template keeps the namespace. "+
				"They get the %s=%s label. Delete them, or remove the %s label from each to make it a project of its own.",
			project.Name, reason, v1alpha3.NamespaceLabelOrphaned, v1alpha3.OrphanedKept, v1alpha3.ResourceLabelProject)
	}
	return namespaceKeptUnknown, nil
}

// templateKeepsNamespace renders the project template for the project and reports whether it keeps the
// main namespace (helm.NamespaceKeptIn).
func (m *Manager) templateKeepsNamespace(project *v1alpha3.Project, template *v1alpha2.ProjectTemplate) (bool, error) {
	var manifests string
	var err error
	if isStructured(template) {
		manifests, err = render.ManifestsOnto(template, project, nil)
	} else {
		manifests, err = m.helmClient.RenderTemplate(project, LegacyTemplate(template))
	}
	if err != nil {
		return false, err
	}
	return helm.NamespaceKeptIn(manifests, project.Name)
}

// deleteOwnNamespace deletes the main namespace of a project that is being deleted while it is still
// the project's. The namespace is read past the cache, and the delete is made on the UID that was
// read, so a namespace that replaced it under the same name meanwhile is not touched.
func (m *Manager) deleteOwnNamespace(ctx context.Context, project *v1alpha3.Project) error {
	namespace := new(corev1.Namespace)
	switch err := m.apiReader.Get(ctx, client.ObjectKey{Name: project.Name}, namespace); {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	}
	if !namespace.DeletionTimestamp.IsZero() || !ownsNamespace(project, namespace) {
		return nil
	}

	uid := namespace.UID
	err := m.client.Delete(ctx, namespace, client.Preconditions{UID: &uid})
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return fmt.Errorf("delete the '%s' namespace: %w", project.Name, err)
	}
	return nil
}

// ensureTemplateName replaces an explicitly empty spec.projectTemplateName with the minimal template
// and persists it, so the stored object says what the controller actually does.
//
// Admission defaults the field on regular writes. Older versions stored an empty value that the apiserver
// keeps verbatim, and that spelling used to mean "a project without a template" — so manifests and
// GitOps repositories still carry it. Without this fallback such a project would look for a template
// named "" and never get its namespace. Virtual projects are skipped: they are platform-owned and
// carry their own template. Leftover wrap projects are skipped too: writing "simple" here would
// pin the wrong template after a failed migrate.
func (m *Manager) ensureTemplateName(ctx context.Context, project *v1alpha3.Project) error {
	if project.Spec.ProjectTemplateName != "" ||
		project.IsVirtual() ||
		namespacemanager.IsLeftoverWrap(project) {
		return nil
	}

	m.logger.Info("the project names no template, falling back to the minimal one",
		"project", project.Name, "template", MinimalTemplate)

	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current, err := readReconciledProject(ctx, m.apiReader, project)
		if err != nil {
			return err
		}
		if current.NamespaceManaged() || current.IsVirtual() || namespacemanager.IsLeftoverWrap(current) {
			return errProjectEnded
		}
		if current.Spec.ProjectTemplateName != "" {
			*project = *current
			return nil
		}
		current.Spec.ProjectTemplateName = MinimalTemplate
		if err := m.client.Update(ctx, current); err != nil {
			return err
		}
		*project = *current
		return nil
	}); err != nil {
		return fmt.Errorf("set the template of the '%s' project: %w", project.Name, err)
	}

	return nil
}
