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

package infraprovider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"

	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/register"
)

const (
	controllerName         = "infra-provider"
	statusFieldOwner       = "node-controller"
	steadyPollInterval     = 30 * time.Second
	retryPollInterval      = 2 * time.Second
	reasonModuleDowngraded = "ModuleDowngraded"
)

func init() {
	register.RegisterController(controllerName, &v1alpha1.InfraProvider{}, &Reconciler{})
}

type Reconciler struct {
	register.Base
	APIReader client.Reader
	Mapper    apimeta.RESTMapper
}

func (r *Reconciler) Setup(_ context.Context, mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	r.Mapper = mgr.GetRESTMapper()

	return nil
}

func (r *Reconciler) MaxConcurrentReconciles() int {
	return 1
}

func (r *Reconciler) SetupWatches(_ register.Watcher) {}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	provider := &v1alpha1.InfraProvider{}
	if err := r.Client.Get(ctx, req.NamespacedName, provider); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	incumbent, err := isIncumbent(ctx, r.Client, provider)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !incumbent {
		err := r.applyStatus(ctx, provider, nil, v1alpha1.ReasonMultipleProvidersNotSupported,
			fmt.Errorf("%s: only one active InfraProvider is supported", v1alpha1.ReasonMultipleProvidersNotSupported))

		return ctrl.Result{RequeueAfter: retryPollInterval}, err
	}

	snapshot, err := cloudprovider.LoadValidatedSnapshot(ctx, provider,
		cloudprovider.SecretReader{Reader: r.APIReader}, r.APIReader)
	if err != nil {
		return ctrl.Result{}, err
	}

	if snapshot.ModuleDowngraded {
		err := r.applyStatus(ctx, provider, snapshot, reasonModuleDowngraded,
			errors.New("provider module was downgraded; legacy registration is active"))

		return ctrl.Result{RequeueAfter: retryPollInterval}, err
	}

	accepted, err := r.applyStatusWithResult(ctx, provider, snapshot, "", nil)
	requeueAfter := retryPollInterval
	if err == nil && accepted {
		requeueAfter = steadyPollInterval
	}

	return ctrl.Result{RequeueAfter: requeueAfter}, err
}

type snapshotValidation struct {
	common error
	capi   error
	mcm    error
}

func (r *Reconciler) applyStatus(
	ctx context.Context,
	provider *v1alpha1.InfraProvider,
	snapshot *cloudprovider.ValidatedSnapshot,
	rejectionReason string,
	rejection error,
) error {
	_, err := r.applyStatusWithResult(ctx, provider, snapshot, rejectionReason, rejection)
	return err
}

func (r *Reconciler) applyStatusWithResult(
	ctx context.Context,
	provider *v1alpha1.InfraProvider,
	snapshot *cloudprovider.ValidatedSnapshot,
	rejectionReason string,
	rejection error,
) (bool, error) {
	validation := r.validateSnapshot(ctx, snapshot, rejection)
	conditions := statusConditions(provider, snapshot, rejectionReason, validation)
	accepted := apimeta.IsStatusConditionTrue(conditions, v1alpha1.ConditionAccepted)

	if ownedStatusUnchanged(provider, snapshot, conditions) {
		return accepted, nil
	}

	status := statusFromSnapshot(provider, snapshot, conditions)

	patch := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "InfraProvider",
		"metadata":   map[string]any{"name": provider.Name},
		"status":     status,
	}}
	if err := r.Client.Status().Patch(ctx, patch, client.Apply, client.FieldOwner(statusFieldOwner)); err != nil {
		return false, fmt.Errorf("apply InfraProvider status: %w", err)
	}

	return accepted, nil
}

func ownedStatusUnchanged(
	provider *v1alpha1.InfraProvider,
	snapshot *cloudprovider.ValidatedSnapshot,
	desiredConditions []metav1.Condition,
) bool {
	if provider.Status.ObservedGeneration != provider.Generation {
		return false
	}

	var wantDeps, wantCAPI, wantMCM string
	if snapshot != nil {
		wantDeps = snapshot.Dependencies
		if engine := snapshot.Engines[cloudprovider.EngineCAPI]; engine != nil {
			wantCAPI = engine.Digest
		}
		if engine := snapshot.Engines[cloudprovider.EngineMCM]; engine != nil {
			wantMCM = engine.Digest
		}
	}

	if provider.Status.ObservedDependenciesDigest != wantDeps ||
		provider.Status.ObservedEngineDigests.CAPI != wantCAPI ||
		provider.Status.ObservedEngineDigests.MCM != wantMCM {
		return false
	}

	for _, want := range desiredConditions {
		got := apimeta.FindStatusCondition(provider.Status.Conditions, want.Type)
		if got == nil ||
			got.Status != want.Status ||
			got.ObservedGeneration != want.ObservedGeneration ||
			got.Reason != want.Reason ||
			got.Message != want.Message {
			return false
		}
	}

	return true
}

func (r *Reconciler) validateSnapshot(
	ctx context.Context,
	snapshot *cloudprovider.ValidatedSnapshot,
	rejection error,
) snapshotValidation {
	validation := snapshotValidation{common: rejection}
	if validation.common == nil && snapshot != nil {
		validation.common = snapshot.CommonError
		if validation.common == nil {
			validation.common = commonSnapshotError(snapshot)
		}

		if validation.common == nil {
			instanceClass := snapshot.Provider.Spec.Machines.InstanceClass
			validation.common = r.validateKind(instanceClass.APIVersion, instanceClass.Kind)
		}
	}

	validation.capi = validation.common
	validation.mcm = validation.common

	if validation.common == nil {
		validation.capi = r.validateEngine(ctx, snapshot, cloudprovider.EngineCAPI)
		validation.mcm = r.validateEngine(ctx, snapshot, cloudprovider.EngineMCM)
	}

	return validation
}

func statusConditions(
	provider *v1alpha1.InfraProvider,
	snapshot *cloudprovider.ValidatedSnapshot,
	rejectionReason string,
	validation snapshotValidation,
) []metav1.Condition {
	conditions := []metav1.Condition{acceptedCondition(provider, snapshot, rejectionReason, validation)}
	if snapshotHasEngine(snapshot, cloudprovider.EngineCAPI) || provider.Spec.Machines.Engines.CAPI != nil {
		conditions = append(conditions, engineCondition(provider, v1alpha1.ConditionCAPIAccepted, validation.capi))
	}

	if snapshotHasEngine(snapshot, cloudprovider.EngineMCM) || provider.Spec.Machines.Engines.MCM != nil {
		conditions = append(conditions, engineCondition(provider, v1alpha1.ConditionMCMAccepted, validation.mcm))
	}

	for i := range conditions {
		if previous := apimeta.FindStatusCondition(provider.Status.Conditions, conditions[i].Type); previous != nil &&
			previous.Status == conditions[i].Status && previous.Reason == conditions[i].Reason && previous.Message == conditions[i].Message {
			conditions[i].LastTransitionTime = previous.LastTransitionTime
		}
	}

	return conditions
}

func acceptedCondition(
	provider *v1alpha1.InfraProvider,
	snapshot *cloudprovider.ValidatedSnapshot,
	rejectionReason string,
	validation snapshotValidation,
) metav1.Condition {
	if rejectionReason == "" && validation.common != nil {
		rejectionReason = reasonForError(validation.common)
	}

	accepted := validation.common == nil &&
		(validation.capi == nil && snapshotHasEngine(snapshot, cloudprovider.EngineCAPI) ||
			validation.mcm == nil && snapshotHasEngine(snapshot, cloudprovider.EngineMCM))
	if accepted {
		return newCondition(provider, v1alpha1.ConditionAccepted, true,
			"ProviderValidated", "provider contract and at least one engine are valid")
	}

	if rejectionReason == "" {
		rejectionReason = reasonForError(errors.Join(validation.capi, validation.mcm))
	}

	messageErr := errors.Join(validation.capi, validation.mcm)
	if validation.common != nil {
		messageErr = validation.common
	}

	return newCondition(provider, v1alpha1.ConditionAccepted, false, rejectionReason, errorMessage(messageErr))
}

func statusFromSnapshot(
	provider *v1alpha1.InfraProvider,
	snapshot *cloudprovider.ValidatedSnapshot,
	conditions []metav1.Condition,
) map[string]any {
	status := map[string]any{
		"observedGeneration": provider.Generation,
		"conditions":         conditionObjects(conditions),
	}
	if snapshot == nil {
		return status
	}

	digests := map[string]any{}
	if engine := snapshot.Engines[cloudprovider.EngineCAPI]; engine != nil {
		digests[cloudprovider.EngineCAPI] = engine.Digest
	}

	if engine := snapshot.Engines[cloudprovider.EngineMCM]; engine != nil {
		digests[cloudprovider.EngineMCM] = engine.Digest
	}

	status["observedDependenciesDigest"] = snapshot.Dependencies
	status["observedEngineDigests"] = digests

	return status
}

func (r *Reconciler) validateEngine(ctx context.Context, snapshot *cloudprovider.ValidatedSnapshot, engine string) error {
	if !snapshotHasEngine(snapshot, engine) {
		return nil
	}

	engineSnapshot := snapshot.Engines[engine]
	if engineSnapshot.ReadError != nil {
		return engineSnapshot.ReadError
	}

	if engineSnapshot.RevisionError != nil {
		return engineSnapshot.RevisionError
	}

	provider := cloudprovider.Provider{Registration: snapshot.Registration, Snapshot: snapshot}
	source := cloudprovider.Source{}

	var err error

	switch engine {
	case cloudprovider.EngineCAPI:
		_, err = source.LoadCAPIClusterInputs(ctx, provider)
		if err == nil {
			_, err = source.LoadCAPIMachineInputs(ctx, provider)
		}

		if err == nil {
			err = r.validateCAPIKinds(snapshot)
		}
	case cloudprovider.EngineMCM:
		err = snapshot.MCMParamsError

		var inputs cloudprovider.MCMInputs

		if err == nil {
			inputs, err = source.LoadMCMInputs(ctx, provider)
		}

		if err == nil {
			err = validateMCMTemplates(inputs)
		}

		if err == nil {
			err = r.validateKind(snapshot.Provider.Spec.Machines.Engines.MCM.MachineClass.APIVersion,
				snapshot.Provider.Spec.Machines.Engines.MCM.MachineClass.Kind)
		}
	}

	return err
}

func validateMCMTemplates(inputs cloudprovider.MCMInputs) error {
	templates := []struct {
		name     string
		content  []byte
		checksum bool
	}{
		{name: "machine-class.yaml", content: inputs.MachineClass},
		{name: "machine-class.checksum", content: inputs.Checksum, checksum: true},
		{name: "config-for-machine-controller-manager.yaml", content: inputs.Config},
	}
	for _, template := range templates {
		var err error
		if template.checksum {
			err = machineclass.ValidateChecksumTemplate(template.name, template.content)
		} else {
			err = machineclass.ValidateMachineClassTemplate(template.name, template.content)
		}

		if err != nil {
			return cloudprovider.WithReason(v1alpha1.ReasonInvalidTemplate, err)
		}
	}

	return nil
}

func (r *Reconciler) validateCAPIKinds(snapshot *cloudprovider.ValidatedSnapshot) error {
	capi := snapshot.Provider.Spec.Machines.Engines.CAPI
	if capi == nil {
		return nil
	}

	if err := r.validateKind(capi.InfrastructureCluster.APIVersion, capi.InfrastructureCluster.Kind); err != nil {
		return err
	}

	return r.validateKind(capi.MachineTemplate.APIVersion, capi.MachineTemplate.Kind)
}

func (r *Reconciler) validateKind(apiVersion, kind string) error {
	if r.Mapper == nil {
		return nil
	}

	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return cloudprovider.WithReason(v1alpha1.ReasonKindNotServed, fmt.Errorf("parse apiVersion %q: %w", apiVersion, err))
	}

	_, err = r.Mapper.RESTMapping(schema.GroupKind{Group: gv.Group, Kind: kind}, gv.Version)
	if err != nil {
		return cloudprovider.WithReason(v1alpha1.ReasonKindNotServed, fmt.Errorf("%s %s: %w", apiVersion, kind, err))
	}

	return nil
}

func commonSnapshotError(snapshot *cloudprovider.ValidatedSnapshot) error {
	var errs []error
	if snapshot.ParametersError != nil {
		errs = append(errs, snapshot.ParametersError)
	}

	if err := snapshot.ValidateRevisionOnly(); err != nil {
		errs = append(errs, err)
	}

	if snapshot.ParametersError == nil {
		registrationErr := snapshot.Registration.ValidateCore()
		if registrationErr != nil && !snapshot.Registration.HasCAPI() && snapshot.Registration.MachineClassKind == "" {
			for _, engineSnapshot := range snapshot.Engines {
				if engineSnapshot.ReadError != nil {
					registrationErr = nil
					break
				}
			}
		}

		if registrationErr != nil {
			errs = append(errs, registrationErr)
		}
	}

	return errors.Join(errs...)
}

func snapshotHasEngine(snapshot *cloudprovider.ValidatedSnapshot, engine string) bool {
	return snapshot != nil && snapshot.Engines[engine] != nil
}

func engineCondition(provider *v1alpha1.InfraProvider, conditionType string, err error) metav1.Condition {
	if err == nil {
		return newCondition(provider, conditionType, true, "EngineValidated", "engine references and templates are valid")
	}

	return newCondition(provider, conditionType, false, reasonForError(err), errorMessage(err))
}

func newCondition(provider *v1alpha1.InfraProvider, conditionType string, valid bool, reason, message string) metav1.Condition {
	status := metav1.ConditionFalse
	if valid {
		status = metav1.ConditionTrue
	}

	return metav1.Condition{
		Type: conditionType, Status: status, ObservedGeneration: provider.Generation,
		LastTransitionTime: metav1.Now(), Reason: reason, Message: message,
	}
}

func conditionObjects(conditions []metav1.Condition) []any {
	result := make([]any, 0, len(conditions))
	for _, condition := range conditions {
		result = append(result, map[string]any{
			"type": condition.Type, "status": string(condition.Status),
			"observedGeneration": condition.ObservedGeneration,
			"lastTransitionTime": condition.LastTransitionTime.Format(time.RFC3339),
			"reason":             condition.Reason, "message": condition.Message,
		})
	}

	return result
}

func reasonForError(err error) string {
	if err == nil {
		return v1alpha1.ReasonInvalidConfiguration
	}

	if apierrors.IsForbidden(err) {
		return v1alpha1.ReasonAccessDenied
	}

	reasonErr, ok := errors.AsType[*cloudprovider.ReasonError](err)
	if ok {
		return reasonErr.Reason()
	}

	if apierrors.IsNotFound(err) {
		return v1alpha1.ReasonInvalidReference
	}

	return v1alpha1.ReasonInvalidConfiguration
}

func errorMessage(err error) string {
	if err == nil {
		return "provider contract is invalid"
	}

	return err.Error()
}

func isIncumbent(ctx context.Context, reader client.Reader, provider *v1alpha1.InfraProvider) (bool, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProviderList"})

	if err := reader.List(ctx, list); err != nil {
		return false, fmt.Errorf("list InfraProviders: %w", err)
	}

	incumbentName := ""

	var incumbentTime *metav1.Time

	for i := range list.Items {
		candidate := &list.Items[i]

		created := candidate.GetCreationTimestamp()
		if incumbentName == "" || created.Time.Before(incumbentTime.Time) ||
			created.Time.Equal(incumbentTime.Time) && candidate.GetName() < incumbentName {
			incumbentName = candidate.GetName()
			incumbentTime = &created
		}
	}

	return incumbentName == provider.Name, nil
}

var _ reconcile.Reconciler = &Reconciler{}
