// Copyright 2025 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package packagerepository

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	controllerName = "d8-package-repository-controller"

	maxConcurrentReconciles = 1

	defaultScanInterval = 6 * time.Hour
	minScanInterval     = 3 * time.Minute

	// inUseRequeueAfter is how often a repository held by its users checks whether they are gone
	inUseRequeueAfter = 30 * time.Second
)

type reconciler struct {
	client client.Client
	dc     dependency.Container
	logger *log.Logger
}

// RegisterController watches repositories and optionally exports scan metrics for Module v2.
func RegisterController(
	runtimeManager manager.Manager,
	dc dependency.Container,
	gauges metrics.PackageGauges,
	logger *log.Logger,
) error {
	r := &reconciler{
		client: runtimeManager.GetClient(),
		dc:     dc,
		logger: logger.Named(controllerName),
	}

	return ctrl.NewControllerManagedBy(runtimeManager).
		Named(controllerName).
		WatchesRawSource(source.Kind(runtimeManager.GetCache(), &v1alpha1.PackageRepository{}, repositoryEvents(gauges))).
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}).
		Complete(r)
}

// repositoryEvents updates scan metrics on status changes without scheduling another scan.
func repositoryEvents(g metrics.PackageGauges) handler.TypedEventHandler[*v1alpha1.PackageRepository, ctrl.Request] {
	enqueue := &handler.TypedEnqueueRequestForObject[*v1alpha1.PackageRepository]{}
	return handler.TypedFuncs[*v1alpha1.PackageRepository, ctrl.Request]{
		CreateFunc: func(ctx context.Context, e event.TypedCreateEvent[*v1alpha1.PackageRepository], q workqueue.TypedRateLimitingInterface[ctrl.Request]) {
			publishScan(g, nil, e.Object)
			enqueue.Create(ctx, e, q)
		},
		UpdateFunc: func(ctx context.Context, e event.TypedUpdateEvent[*v1alpha1.PackageRepository], q workqueue.TypedRateLimitingInterface[ctrl.Request]) {
			publishScan(g, e.ObjectOld, e.ObjectNew)
			if e.ObjectOld.Generation != e.ObjectNew.Generation {
				enqueue.Update(ctx, e, q)
			}
		},
		DeleteFunc: func(ctx context.Context, e event.TypedDeleteEvent[*v1alpha1.PackageRepository], q workqueue.TypedRateLimitingInterface[ctrl.Request]) {
			if g != nil {
				g.ExpireGroupMetrics(metrics.RepositoryGroup(e.Object.Name))
			}
			enqueue.Delete(ctx, e, q)
		},
		GenericFunc: enqueue.Generic,
	}
}

func (r *reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := r.logger.With(slog.String("name", req.Name))

	logger.Debug("reconcile resource")

	repo := new(v1alpha1.PackageRepository)
	if err := r.client.Get(ctx, req.NamespacedName, repo); err != nil {
		if apierrors.IsNotFound(err) {
			logger.Debug("resource not found")

			return ctrl.Result{}, nil
		}

		logger.Warn("failed to get resource", log.Err(err))

		return ctrl.Result{}, err
	}

	// handle delete event
	if !repo.DeletionTimestamp.IsZero() {
		logger.Debug("delete resource")

		res, err := r.delete(ctx, repo)
		if err != nil {
			logger.Warn("failed to delete resource", log.Err(err))

			return ctrl.Result{}, err
		}

		return res, nil
	}

	// handle create/update events
	res, err := r.handleCreateOrUpdate(ctx, repo)
	if err != nil {
		logger.Warn("failed to handle package repository", log.Err(err))

		return ctrl.Result{}, err
	}

	return res, nil
}

// effectiveScanInterval is shared by the scan timer and the overdue alert.
func effectiveScanInterval(repo *v1alpha1.PackageRepository) time.Duration {
	if repo.Spec.ScanInterval == nil {
		return defaultScanInterval
	}
	return max(minScanInterval, repo.Spec.ScanInterval.Duration)
}

func (r *reconciler) handleCreateOrUpdate(ctx context.Context, repo *v1alpha1.PackageRepository) (ctrl.Result, error) {
	logger := r.logger.With(slog.String("name", repo.Name))

	logger.Debug("handle resource")

	if !controllerutil.ContainsFinalizer(repo, v1alpha1.PackageRepositoryFinalizerPackageVersionExists) {
		original := repo.DeepCopy()
		controllerutil.AddFinalizer(repo, v1alpha1.PackageRepositoryFinalizerPackageVersionExists)
		if err := r.client.Patch(ctx, repo, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
	}

	if err := r.syncRegistrySettings(ctx, repo); err != nil {
		return ctrl.Result{}, fmt.Errorf("sync registry settings: %w", err)
	}

	// Persist the default scan interval into the spec when it was not set at creation,
	// so the effective interval is always visible on the resource.
	if repo.Spec.ScanInterval == nil {
		original := repo.DeepCopy()
		repo.Spec.ScanInterval = &metav1.Duration{Duration: defaultScanInterval}
		if err := r.client.Patch(ctx, repo, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("set default scan interval: %w", err)
		}
	}

	scanInterval := effectiveScanInterval(repo)

	// Check if there are any existing PackageRepositoryOperations for this repository
	operations := new(v1alpha1.PackageRepositoryOperationList)
	err := r.client.List(ctx, operations, client.MatchingLabels{
		v1alpha1.PackageLabelRepository: repo.Name,
	})
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("list operations: %w", err)
	}

	// Check if there is an active operation
	for _, op := range operations.Items {
		if !op.IsCompleted() {
			logger.Debug("active operation exists, skipping creation", slog.String("operation", op.Name))
			// Requeue to check again later
			return ctrl.Result{RequeueAfter: scanInterval}, nil
		}
	}

	// Determine if we should do a full scan or incremental scan
	// fullScan = true until a scan has processed the repository: an incremental scan starts
	// from the versions already in the cluster, and there are none to start from yet
	fullScan := repo.Status.LastScanTime == nil

	// Create a new PackageRepositoryOperation
	operationName := fmt.Sprintf("%s-scan-%d", repo.Name, r.dc.GetClock().Now().Unix())

	logger = logger.With(slog.String("operation", operationName), slog.Bool("full_scan", fullScan))

	operation := &v1alpha1.PackageRepositoryOperation{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha1.PackageRepositoryOperationGVK.GroupVersion().String(),
			Kind:       v1alpha1.PackageRepositoryOperationKind,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: operationName,
			Labels: map[string]string{
				v1alpha1.PackageLabelRepository:       repo.Name,
				v1alpha1.PackageLabelOperationTrigger: v1alpha1.PackageOperationTriggerAuto,
				v1alpha1.PackageLabelOperationType:    string(v1alpha1.PackageRepositoryOperationTypeUpdate),
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: v1alpha1.PackageRepositoryGVK.GroupVersion().String(),
					Kind:       v1alpha1.PackageRepositoryGVK.Kind,
					Name:       repo.Name,
					UID:        repo.UID,
					Controller: &[]bool{true}[0],
				},
			},
		},
		Spec: v1alpha1.PackageRepositoryOperationSpec{
			PackageRepositoryName: repo.Name,
			Type:                  v1alpha1.PackageRepositoryOperationTypeUpdate,
			Update: &v1alpha1.PackageRepositoryOperationUpdate{
				FullScan: fullScan,
				Timeout:  "5m",
			},
		},
	}

	if err = r.client.Create(ctx, operation); err != nil {
		// If operation already exists (race condition), that's fine - just requeue
		if apierrors.IsAlreadyExists(err) {
			logger.Debug("operation already exists, skipping creation")

			return ctrl.Result{RequeueAfter: scanInterval}, nil
		}

		return ctrl.Result{}, fmt.Errorf("create operation %s: %w", operationName, err)
	}

	logger.Info("created package repository operation")
	logger.Debug("package repository reconciled", slog.String("interval", scanInterval.String()))

	return ctrl.Result{RequeueAfter: scanInterval}, nil
}

// delete holds the finalizer while a Module or an Application still names the repository: Boot
// restores an installed package from its repository, so a repository gone from under one fails
// every restart of deckhouse, and the default repository, rendered by the deckhouse module, cannot
// come back before Boot passes. The package statuses are cleaned only once nothing uses it.
func (r *reconciler) delete(ctx context.Context, packageRepository *v1alpha1.PackageRepository) (ctrl.Result, error) {
	logger := r.logger.With(slog.String("name", packageRepository.Name))

	logger.Info("deleting PackageRepository")

	users, err := r.usersOf(ctx, packageRepository.Name)
	if err != nil {
		return ctrl.Result{}, err
	}

	message := ""
	if len(users) > 0 {
		message = fmt.Sprintf("The repository is used by %s. Delete them or move them to another repository to continue, "+
			"or remove the %q finalizer to delete it anyway", strings.Join(users, ", "), v1alpha1.PackageRepositoryFinalizerPackageVersionExists)
	}

	if packageRepository.Status.Phase != v1alpha1.PackageRepositoryPhaseTerminating || packageRepository.Status.Message != message {
		original := packageRepository.DeepCopy()
		packageRepository.Status.Phase = v1alpha1.PackageRepositoryPhaseTerminating
		packageRepository.Status.Message = message
		if err := r.client.Status().Patch(ctx, packageRepository, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("set terminating phase: %w", err)
		}
	}

	if len(users) > 0 {
		logger.Warn("package repository is in use, deletion is held", slog.Any("used_by", users))

		return ctrl.Result{RequeueAfter: inUseRequeueAfter}, nil
	}

	appPackages := &v1alpha1.ApplicationPackageList{}
	if err := r.client.List(ctx, appPackages); err != nil && !meta.IsNoMatchError(err) {
		return ctrl.Result{}, fmt.Errorf("list application packages: %w", err)
	}
	for _, pkg := range appPackages.Items {
		if err := r.cleanupApplicationPackage(ctx, &pkg, packageRepository.Name); err != nil {
			return ctrl.Result{}, err
		}
	}

	modulePackages := &v1alpha1.ModulePackageList{}
	if err := r.client.List(ctx, modulePackages); err != nil && !meta.IsNoMatchError(err) {
		return ctrl.Result{}, fmt.Errorf("list module packages: %w", err)
	}
	for _, pkg := range modulePackages.Items {
		if err := r.cleanupModulePackage(ctx, &pkg, packageRepository.Name); err != nil {
			return ctrl.Result{}, err
		}
	}

	if controllerutil.ContainsFinalizer(packageRepository, v1alpha1.PackageRepositoryFinalizerPackageVersionExists) {
		original := packageRepository.DeepCopy()
		controllerutil.RemoveFinalizer(packageRepository, v1alpha1.PackageRepositoryFinalizerPackageVersionExists)
		if err := r.client.Patch(ctx, packageRepository, client.MergeFrom(original)); err != nil {
			return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
		}
	}

	logger.Info("cleanup completed")

	return ctrl.Result{}, nil
}

// usersOf names the Modules and Applications whose spec points at the repository: disabled and
// terminating ones too, since Boot restores a terminating package to uninstall it.
func (r *reconciler) usersOf(ctx context.Context, repoName string) ([]string, error) {
	var users []string

	modules := new(v1beta1.ModuleList)
	if err := r.client.List(ctx, modules); err != nil && !meta.IsNoMatchError(err) {
		return nil, fmt.Errorf("list modules: %w", err)
	}
	for _, module := range modules.Items {
		if module.Spec.PackageRepositoryName == repoName {
			users = append(users, "module "+module.Name)
		}
	}

	apps := new(v1alpha1.ApplicationList)
	if err := r.client.List(ctx, apps); err != nil && !meta.IsNoMatchError(err) {
		return nil, fmt.Errorf("list applications: %w", err)
	}
	for _, app := range apps.Items {
		if app.Spec.PackageRepositoryName == repoName {
			users = append(users, "application "+app.Namespace+"/"+app.Name)
		}
	}

	return users, nil
}

// cleanupApplicationPackage drops repoName from the list of repositories offering the package and
// from the release channel matrix.
// Lifecycle of the ApplicationPackage CR itself is handled by Kubernetes GC via ownerRefs;
// this function only updates the status. Returns nil (no-op) when the package was not
// contributed by repoName.
func (r *reconciler) cleanupApplicationPackage(ctx context.Context, pkg *v1alpha1.ApplicationPackage, repoName string) error {
	original := pkg.DeepCopy()

	var update bool

	if slices.Contains(pkg.Status.AvailableRepositories, repoName) {
		update = true
		pkg.Status.AvailableRepositories = slices.DeleteFunc(pkg.Status.AvailableRepositories, func(name string) bool {
			return name == repoName
		})
	}

	if pkg.Status.ReleaseChannels.RemoveChannels(repoName) {
		update = true
	}

	if !update {
		return nil
	}

	if err := r.client.Status().Patch(ctx, pkg, client.MergeFrom(original)); err != nil {
		return fmt.Errorf("patch application package %s status: %w", pkg.Name, err)
	}
	return nil
}

// cleanupModulePackage drops repoName from the list of repositories offering the package and from
// the release channel matrix.
// Lifecycle of the ModulePackage CR itself is handled by Kubernetes GC via ownerRefs;
// this function only updates the status. Returns nil (no-op) when the package was not
// contributed by repoName.
func (r *reconciler) cleanupModulePackage(ctx context.Context, pkg *v1alpha1.ModulePackage, repoName string) error {
	original := pkg.DeepCopy()

	var update bool

	if slices.Contains(pkg.Status.AvailableRepositories, repoName) {
		update = true
		pkg.Status.AvailableRepositories = slices.DeleteFunc(pkg.Status.AvailableRepositories, func(name string) bool {
			return name == repoName
		})
	}

	if pkg.Status.ReleaseChannels.RemoveChannels(repoName) {
		update = true
	}

	if !update {
		return nil
	}

	if err := r.client.Status().Patch(ctx, pkg, client.MergeFrom(original)); err != nil {
		return fmt.Errorf("patch module package %s status: %w", pkg.Name, err)
	}
	return nil
}

// syncRegistrySettings checks if package repository registry settings were updated
// (comparing PackageAnnotationRegistrySpecChecksum annotation and the current registry spec)
// and triggers reconciliation of related Applications if it is the case
func (r *reconciler) syncRegistrySettings(ctx context.Context, repo *v1alpha1.PackageRepository) error {
	marshaled, err := json.Marshal(repo.Spec.Registry)
	if err != nil {
		return fmt.Errorf("marshal registry spec: %w", err)
	}

	currentChecksum := fmt.Sprintf("%x", md5.Sum(marshaled))

	if len(repo.ObjectMeta.Annotations) == 0 {
		original := repo.DeepCopy()
		repo.ObjectMeta.Annotations = map[string]string{
			v1alpha1.PackageAnnotationRegistrySpecChecksum: currentChecksum,
		}
		if err := r.client.Patch(ctx, repo, client.MergeFrom(original)); err != nil {
			return fmt.Errorf("set initial checksum annotation: %w", err)
		}
		return nil
	}

	if repo.ObjectMeta.Annotations[v1alpha1.PackageAnnotationRegistrySpecChecksum] == currentChecksum {
		return nil
	}

	apps := new(v1alpha1.ApplicationList)
	if err := r.client.List(ctx, apps); err != nil {
		return fmt.Errorf("list applications: %w", err)
	}

	now := r.dc.GetClock().Now().UTC().Format(time.RFC3339)

	var (
		updateErrors []error
		updatedCount = 0
	)

	for _, app := range apps.Items {
		if app.Spec.PackageRepositoryName != repo.Name {
			continue
		}

		original := app.DeepCopy()
		if len(app.ObjectMeta.Annotations) == 0 {
			app.ObjectMeta.Annotations = make(map[string]string)
		}

		app.ObjectMeta.Annotations[v1alpha1.PackageAnnotationRegistrySpecChanged] = now
		if err := r.client.Patch(ctx, &app, client.MergeFrom(original)); err != nil {
			updateErrors = append(updateErrors, fmt.Errorf("application %s/%s: %w", app.Namespace, app.Name, err))
			r.logger.Warn("failed to set registry-spec-changed annotation on application",
				slog.String("application", app.Name),
				slog.String("namespace", app.Namespace),
				log.Err(err))
			continue
		}

		updatedCount++
		r.logger.Info("triggered application reconciliation due to registry settings change",
			slog.String("application", app.Name),
			slog.String("namespace", app.Namespace))
	}

	if len(updateErrors) > 0 {
		r.logger.Warn("failed to update some applications",
			slog.Int("failed", len(updateErrors)),
			slog.Int("succeeded", updatedCount))

		// Give up before the checksum is committed when not a single application could be annotated.
		// The checksum makes the next reconcile return early, so committing it here would retire the
		// fan-out for good and leave every application on the old registry settings, returned error or
		// not. A partial failure still commits: replaying the fan-out would re-annotate the
		// applications that did succeed, and each of those costs a reconcile of its own.
		if updatedCount == 0 {
			return fmt.Errorf("failed to update all %d application(s): %w", len(updateErrors), updateErrors[0])
		}
	}

	original := repo.DeepCopy()
	repo.ObjectMeta.Annotations[v1alpha1.PackageAnnotationRegistrySpecChecksum] = currentChecksum
	if err := r.client.Patch(ctx, repo, client.MergeFrom(original)); err != nil {
		return fmt.Errorf("update checksum annotation: %w", err)
	}

	return nil
}
