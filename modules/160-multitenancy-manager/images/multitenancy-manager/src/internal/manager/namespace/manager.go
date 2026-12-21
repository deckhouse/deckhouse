/*
Copyright 2025 Flant JSC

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

package namespace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/namespaces"
	"controller/internal/startup"
)

// WorkLimit bounds concurrent namespace/project writes during startup migration and
// leftover-marker sweeps. Helm upgrades stay serial on the project controller.
const WorkLimit = 8

func (m *Manager) WithManagementGate(gate *startup.ManagementGate) *Manager { m.gate = gate; return m }

type Manager struct {
	gate   *startup.ManagementGate
	client client.Client
	// reader reads a namespace past the informer cache where a stale copy would decide wrongly: whether
	// a namespace about to be adopted is still there and not terminating. It is client unless
	// WithAPIReader sets it.
	reader client.Reader
	logger logr.Logger
}

func New(client client.Client, logger logr.Logger) *Manager {
	return &Manager{
		client: client,
		reader: client,
		logger: logger.WithName("namespace-manager"),
	}
}

// WithAPIReader makes the manager read the namespaces it checks and re-reads from reader, normally the
// API reader of the controller manager, instead of the informer cache.
func (m *Manager) WithAPIReader(reader client.Reader) *Manager {
	m.reader = reader
	return m
}

// Init waits for the webhook server and then migrates the projects left over from the previous
// model. Both have to finish before the namespace controller starts reconciling: the project writes
// below go through the project validating webhook, and a reconcile racing the migration would adopt
// a namespace whose project is half-converted.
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

	if err := m.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate projects: %w", err)
	}

	migration.MarkDone()
	init.Done()

	return nil
}

// IsAdoptionCandidate reports whether a namespace has to be turned into a project of its own.
func IsAdoptionCandidate(obj metav1.Object) bool {
	name := obj.GetName()
	// The Project named like the namespace is the virtual one, which lists the namespaces of the
	// platform: the namespace cannot become a project of its own, so it is not reported as waiting for
	// adoption either. The namespace-adoption policy refuses to create one named deckhouse.
	if v1alpha3.IsVirtualProjectName(name) {
		return false
	}
	if len(name) > v1alpha3.ProjectNameMaxLength {
		return false
	}
	if namespaces.IsSystem(name) || strings.HasPrefix(name, "upmeter-") {
		return false
	}
	labels := obj.GetLabels()
	switch labels[v1alpha3.ResourceLabelHeritage] {
	case v1alpha3.ResourceHeritageDeckhouse, v1alpha3.ResourceHeritageUpmeter:
		return false
	}
	// A namespace with the label is left alone even when the value is empty. The empty value names no
	// project, but before the namespace-ownership policy refused it, it was the way to keep a namespace
	// out of adoption, and such a namespace keeps that.
	_, labeled := labels[v1alpha3.ResourceLabelProject]
	return !labeled
}

// Adopt registers the namespace for project access without taking over its configuration.
//
// A namespace that is being deleted, or is already gone, is not adopted. Its Project would outlive it,
// and the project reconcile recreates a missing project namespace, so adopting it would bring back
// a namespace its owner has just deleted. The namespace is checked once more past the cache before
// the Project is created.
func (m *Manager) Adopt(ctx context.Context, namespace *corev1.Namespace) (ctrl.Result, error) {
	if !namespace.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	// The Project of that name is the virtual one, which has no namespace of its own: the namespace
	// can never get a project, and a retry would not change that. Nothing is written to the
	// namespace, as no project is going to own it.
	if v1alpha3.IsVirtualProjectName(namespace.Name) {
		m.logger.Info("the namespace is named like a virtual project, so no project of its own can be made for it, create the namespace again under another name", "namespace", namespace.Name)
		return ctrl.Result{}, nil
	}
	existing, err := m.projectOf(ctx, namespace.Name)
	if err != nil {
		return ctrl.Result{}, err
	}
	if existing != nil && existing.HasReleaseMarker() {
		return ctrl.Result{}, nil
	}
	// The Project of that name is still being deleted: the namespace was created again before the old
	// one and its Project were gone. The Project that goes wakes the namespace (the namespace controller
	// watches Projects), and the adoption runs then.
	if existing != nil && !existing.DeletionTimestamp.IsZero() {
		m.logger.Info("the project of the namespace name is being deleted, adopt the namespace once it is gone", "namespace", namespace.Name)
		return ctrl.Result{}, nil
	}
	// Mark the namespace first. A failed Project creation leaves an eligible
	// namespace for the next reconcile. An Update on a stale RV retries the
	// whole adoption, including the check for an existing Project.
	live := new(corev1.Namespace)
	switch err := m.reader.Get(ctx, client.ObjectKey{Name: namespace.Name}, live); {
	case apierrors.IsNotFound(err):
		return ctrl.Result{}, nil
	case err != nil:
		return ctrl.Result{}, fmt.Errorf("get the '%s' namespace: %w", namespace.Name, err)
	case live.UID != namespace.UID || !live.DeletionTimestamp.IsZero() || !IsAdoptionCandidate(live):
		return ctrl.Result{}, nil
	}
	if existing == nil {
		if err := m.gate.Check(ctx); err != nil {
			m.logger.V(1).Info("waiting for project admission", "reason", err.Error())
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
	}
	changed := applyClearRetiredMarkers(live)
	if existing == nil && live.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" {
		if live.Labels == nil {
			live.Labels = make(map[string]string)
		}
		live.Labels[v1alpha3.LabelManagedThroughNamespace] = "true"
		changed = true
	}
	if changed {
		if err := m.client.Update(ctx, live); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
	}
	if existing != nil {
		return ctrl.Result{}, nil
	}

	project := &v1alpha3.Project{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha3.SchemeGroupVersion.String(),
			Kind:       v1alpha3.ProjectKind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:       namespace.Name,
			Labels:     map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: live.Name},
			Finalizers: []string{v1alpha3.ProjectFinalizer},
			Annotations: map[string]string{
				v1alpha3.ProjectAnnotationAdoptedNamespaceUID:     string(live.UID),
				v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true",
			},
		},
	}
	m.logger.Info("register the namespace for project access", "namespace", namespace.Name)
	if err := m.client.Create(ctx, project); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("create project %q: %w", project.Name, err)
	}
	return ctrl.Result{}, CompleteRegistration(ctx, m.client, m.reader, project)
}

// CompleteRegistration uses the status subresource so that the CRD itself
// refuses an unlinked Namespace mode even before the new webhooks serve.
// An interrupted registration resumes from the live pair in the project queue.
func CompleteRegistration(ctx context.Context, c client.Client, reader client.Reader, p *v1alpha3.Project) error {
	ns, err := ReadManagedNamespace(ctx, c, reader, p)
	if err != nil || ns == nil {
		return err
	}
	if !p.ManagedThroughNamespace() || ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" || ns.UID == "" {
		return fmt.Errorf("namespace registration is incomplete")
	}
	if err := ConfirmNamespace(ctx, c, p, ns); err != nil {
		return err
	}
	SetNamespaceMode(p)
	return c.Update(ctx, p)
}

// SetNamespaceMode keeps the generation marker compatible with the previous
// controller. A change to spec.managementMode increments generation exactly
// once. Store both in the same resourceVersion-guarded update so a concurrent
// transfer cannot be mistaken for a write by this controller.
func SetNamespaceMode(p *v1alpha3.Project) {
	if p.Spec.ManagementMode != "" {
		return
	}
	if p.Annotations == nil {
		p.Annotations = make(map[string]string)
	}
	if !p.HasReleaseMarker() && p.UID != "" && p.Status.NamespaceUID != "" {
		p.Annotations[v1alpha3.ProjectAnnotationReleased] = p.ReleaseMarker("namespace", p.Status.NamespaceUID)
	}
	p.Spec = v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}
	p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] = strconv.FormatInt(p.Generation+1, 10)
}

func ConfirmNamespace(ctx context.Context, c client.Client, p *v1alpha3.Project, ns *corev1.Namespace) error {
	if p.Status.NamespaceUID == string(ns.UID) {
		return nil
	}
	if p.Status.NamespaceUID != "" || ns.UID == "" || string(ns.UID) != p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] {
		return fmt.Errorf("the namespace identity changed during registration")
	}
	p.Status.NamespaceUID = string(ns.UID)
	if err := c.Status().Update(ctx, p); err != nil {
		return fmt.Errorf("confirm namespace identity: %w", err)
	}
	if p.Status.NamespaceUID != string(ns.UID) {
		return fmt.Errorf("namespace identity was not stored. Check the Project schema")
	}
	return nil
}

// projectOf returns the Project of the name, or nil when there is none.
func (m *Manager) projectOf(ctx context.Context, name string) (*v1alpha3.Project, error) {
	project := new(v1alpha3.Project)
	switch err := m.reader.Get(ctx, client.ObjectKey{Name: name}, project); {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("get the '%s' project: %w", name, err)
	}
	return project, nil
}

// Migrate gives a template to every project that still lacks one: the projects the previous version
// auto-created around a namespace, and the template-less projects created by hand or by the retired
// adopt annotation. A failure on one project is logged and skipped rather than propagated, so a
// single broken project cannot keep the controller from starting.
func (m *Manager) Migrate(ctx context.Context) error {
	projects := new(v1alpha3.ProjectList)
	if err := m.client.List(ctx, projects); err != nil {
		return fmt.Errorf("list projects: %w", err)
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(WorkLimit)
	for i := range projects.Items {
		project := &projects.Items[i]
		if !needsTemplate(project) {
			continue
		}
		g.Go(func() error {
			if err := m.migrateProject(gctx, project); err != nil {
				m.logger.Error(err, "failed to migrate the project, skipping it", "project", project.Name)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	// Retired markers live on the namespace, not the project. A previous run can have
	// written the template (needsTemplate is then false) and still left the finalizer
	// behind. Sweep every namespace so Terminating objects are not stuck on glue
	// nobody removes.
	return m.sweepRetiredMarkers(ctx)
}

// needsTemplate reports whether a project still belongs to the retired model: either it was
// auto-created around its namespace, or it has no template at all. Virtual projects are excluded —
// they are platform-owned and carry the virtual template.
func needsTemplate(project *v1alpha3.Project) bool {
	if project.IsVirtual() || project.HasReleaseMarker() || project.NamespaceManaged() {
		return false
	}
	if project.Labels[v1alpha3.ProjectLabelManagedByNamespace] == v1alpha3.ManagedByNamespace {
		return true
	}
	return project.Spec.ProjectTemplateName == ""
}

func (m *Manager) migrateProject(ctx context.Context, project *v1alpha3.Project) error {
	live, err := m.projectOf(ctx, project.Name)
	if err != nil || live == nil || live.UID != project.UID || !needsTemplate(live) {
		return err
	}
	project = live
	if IsLeftoverWrap(project) {
		_, err := m.CompleteLeftover(ctx, project)
		return err
	}

	namespace := new(corev1.Namespace)
	err = m.client.Get(ctx, client.ObjectKey{Name: project.Name}, namespace)
	switch {
	case apierrors.IsNotFound(err):
		// Handmade project, namespace not created yet: no state to preserve.
		namespace = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: project.Name}}
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", project.Name, err)
	default:
		if err := m.persistNamespace(ctx, namespace, applyClearRetiredMarkers); errors.Is(err, errNamespaceGone) {
			// Deleted since it was read: the same as a namespace not created yet.
			namespace = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: project.Name}}
		} else if err != nil {
			return err
		}
	}

	return m.applyInferredTemplate(ctx, project, namespace)
}

// sweepRetiredMarkers walks every namespace and peels leftover managed-by-namespace
// labels and finalizers, including on Terminating objects. Per-namespace errors are
// logged and skipped so one stuck object cannot block startup.
func (m *Manager) sweepRetiredMarkers(ctx context.Context) error {
	list := new(corev1.NamespaceList)
	if err := m.client.List(ctx, list); err != nil {
		return fmt.Errorf("list namespaces: %w", err)
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(WorkLimit)
	for i := range list.Items {
		ns := &list.Items[i]
		if !HasRetiredMarkers(ns) {
			continue
		}
		name := ns.Name
		g.Go(func() error {
			if err := m.persistNamespace(gctx, ns, applyClearRetiredMarkers); err != nil && !errors.Is(err, errNamespaceGone) {
				m.logger.Error(err, "failed to clear retired namespace markers", "namespace", name)
			}
			return nil
		})
	}
	return g.Wait()
}

// HasRetiredMarkers reports leftover glue from the retired namespace-managed model.
func HasRetiredMarkers(obj metav1.Object) bool {
	if _, marked := obj.GetLabels()[v1alpha3.ProjectLabelManagedByNamespace]; marked {
		return true
	}
	return slices.Contains(obj.GetFinalizers(), v1alpha3.NamespaceFinalizerManagedProject)
}

// ClearRetiredMarkers strips leftover retired-model glue from an already-fetched namespace.
func (m *Manager) ClearRetiredMarkers(ctx context.Context, ns *corev1.Namespace) error {
	if err := m.persistNamespace(ctx, ns, applyClearRetiredMarkers); err != nil && !errors.Is(err, errNamespaceGone) {
		return err
	}
	return nil
}

// errNamespaceGone is returned by persistNamespace for a namespace that no longer exists. Whether that
// is an error is up to the caller: a namespace that is gone has no markers left to clear, but it must
// not be adopted, and the leftover Project of it must be deleted rather than given a template.
var errNamespaceGone = errors.New("the namespace is gone")

// persistNamespace applies mutate to an already-fetched namespace and writes once.
// On conflict it re-gets and retries; a no-op mutate does not touch the API. A namespace that is gone
// is reported with errNamespaceGone.
func (m *Manager) persistNamespace(ctx context.Context, ns *corev1.Namespace, mutate func(*corev1.Namespace) bool) error {
	if ns == nil {
		return nil
	}
	name := ns.Name
	if mutate(ns) {
		project, readErr := m.projectOf(ctx, name)
		if readErr != nil || project != nil && project.HasReleaseMarker() {
			return readErr
		}
		if err := m.client.Update(ctx, ns); err == nil {
			return nil
		} else if apierrors.IsNotFound(err) {
			return errNamespaceGone
		} else if !apierrors.IsConflict(err) {
			return fmt.Errorf("update the '%s' namespace: %w", name, err)
		}
	} else {
		return nil
	}

	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		fresh := new(corev1.Namespace)
		if err := m.reader.Get(ctx, client.ObjectKey{Name: name}, fresh); err != nil {
			if apierrors.IsNotFound(err) {
				return errNamespaceGone
			}
			return fmt.Errorf("get the '%s' namespace: %w", name, err)
		}
		if !mutate(fresh) {
			return nil
		}
		project, readErr := m.projectOf(ctx, name)
		if readErr != nil || project != nil && project.HasReleaseMarker() {
			return readErr
		}
		if err := m.client.Update(ctx, fresh); apierrors.IsNotFound(err) {
			return errNamespaceGone
		} else if err != nil {
			return fmt.Errorf("update the '%s' namespace: %w", name, err)
		}
		return nil
	})
}

func applyClearRetiredMarkers(ns *corev1.Namespace) bool {
	if ns == nil {
		return false
	}
	_, marked := ns.Labels[v1alpha3.ProjectLabelManagedByNamespace]
	finalizers := make([]string, 0, len(ns.Finalizers))
	for _, finalizer := range ns.Finalizers {
		if finalizer != v1alpha3.NamespaceFinalizerManagedProject {
			finalizers = append(finalizers, finalizer)
		}
	}
	if !marked && len(finalizers) == len(ns.Finalizers) {
		return false
	}
	delete(ns.Labels, v1alpha3.ProjectLabelManagedByNamespace)
	ns.Finalizers = finalizers
	return true
}
