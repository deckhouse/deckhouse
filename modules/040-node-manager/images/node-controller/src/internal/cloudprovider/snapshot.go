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

package cloudprovider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	EngineCAPI = "capi"
	EngineMCM  = "mcm"
)

type EngineSnapshot struct {
	Secrets       map[types.NamespacedName]*corev1.Secret
	Data          map[string][]byte
	Digest        string
	ReadError     error
	RevisionError error
}

type ValidatedSnapshot struct {
	Provider         *v1alpha1.InfraProvider
	Registration     Registration
	Parameters       *corev1.Secret
	ParametersError  error
	Engines          map[string]*EngineSnapshot
	Dependencies     string
	CommonError      error
	MCMParamsError   error
	ModuleDowngraded bool
}

type OperationGate struct {
	snapshot *ValidatedSnapshot
	engine   string
}

func LoadValidatedSnapshot(
	ctx context.Context,
	provider *v1alpha1.InfraProvider,
	secretReader SecretReader,
	legacyReader client.Reader,
) (*ValidatedSnapshot, error) {
	identity := provider.DeepCopy()
	identity.TypeMeta = metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"}
	normalized, diagnostics, normalizeErr := normalize.NormalizeForRuntime(identity)
	snapshot := newValidatedSnapshot(provider, normalized, normalizeErr)

	legacy, err := collectSnapshotDependencies(ctx, snapshot, secretReader, legacyReader)
	if err != nil {
		return nil, err
	}

	applyEngineDiagnostics(snapshot, diagnostics)
	buildValidatedSnapshot(snapshot, legacy)

	return snapshot, nil
}

func newValidatedSnapshot(
	provider, normalized *v1alpha1.InfraProvider,
	normalizeErr error,
) *ValidatedSnapshot {
	if normalized == nil {
		normalized = provider.DeepCopy()
	}

	return &ValidatedSnapshot{
		Provider:    normalized,
		Engines:     make(map[string]*EngineSnapshot),
		CommonError: classifyConfigurationError(normalizeErr),
	}
}

func collectSnapshotDependencies(
	ctx context.Context,
	snapshot *ValidatedSnapshot,
	secretReader SecretReader,
	legacyReader client.Reader,
) (*corev1.Secret, error) {
	legacy, err := readLegacyRegistration(ctx, legacyReader)
	if err != nil {
		return nil, err
	}

	parametersRef := snapshot.Provider.Spec.Machines.ParametersRef
	if parametersRef != nil {
		parameters, err := secretReader.GetProviderSecret(
			ctx, snapshot.Provider.Name, parametersRef.Namespace, parametersRef.Name,
		)
		if err != nil {
			snapshot.ParametersError = err
		} else {
			snapshot.Parameters = parameters
		}
	}

	for _, engine := range []string{EngineCAPI, EngineMCM} {
		if !hasEngine(snapshot.Provider, engine) {
			continue
		}

		snapshot.Engines[engine] = loadEngineSnapshot(ctx, snapshot.Provider, engine, secretReader)
	}

	return legacy, nil
}

func applyEngineDiagnostics(snapshot *ValidatedSnapshot, diagnostics normalize.EngineDiagnostics) {
	for engine, diagnostic := range map[string]error{
		EngineCAPI: diagnostics.CAPIError,
		EngineMCM:  diagnostics.MCMError,
	} {
		if diagnostic == nil {
			continue
		}

		engineSnapshot := ensureEngineSnapshot(snapshot, engine)
		engineSnapshot.ReadError = classifyConfigurationError(diagnostic)
		engineSnapshot.Digest = secretsDigest(engineSnapshot.Secrets, engineSnapshot.ReadError)
	}
}

func classifyConfigurationError(err error) error {
	if err != nil {
		message := err.Error()
		for _, prefix := range []string{"invalid reference:", "capi: invalid reference:", "mcm: invalid reference:"} {
			if strings.HasPrefix(message, prefix) {
				return WithReason(v1alpha1.ReasonInvalidReference, err)
			}
		}
	}

	return WithReason(v1alpha1.ReasonInvalidConfiguration, err)
}

func buildValidatedSnapshot(snapshot *ValidatedSnapshot, legacy *corev1.Secret) {
	snapshot.ModuleDowngraded = moduleDowngraded(snapshot, legacy)
	snapshot.Dependencies = dependenciesDigest(snapshot)

	registration, registrationErr := registrationFromSnapshot(snapshot)
	mcmParams, configurationErr, mcmParamsErr := validateProviderParameters(
		snapshot.Parameters, hasEngine(snapshot.Provider, EngineMCM),
	)
	registration.MachineCreationTimeoutOverrides = mcmParams.MachineCreationTimeoutOverrides
	snapshot.CommonError = errors.Join(snapshot.CommonError, registrationErr, configurationErr)
	snapshot.MCMParamsError = mcmParamsErr
	snapshot.Registration = registration
	snapshot.Registration.Snapshot = snapshot
}

func NewOperationGate(snapshot *ValidatedSnapshot, engine string) OperationGate {
	return OperationGate{snapshot: snapshot, engine: engine}
}

func (g OperationGate) AllowCreateUpdate() bool {
	if g.snapshot == nil || g.snapshot.ModuleDowngraded {
		return true
	}

	return g.accepted() && currentCondition(g.snapshot.Provider, v1alpha1.ConditionReady) && g.snapshot.Validate(g.engine) == nil
}

func (g OperationGate) AllowCredentialsRepair() bool {
	if g.snapshot == nil || g.snapshot.ModuleDowngraded {
		return true
	}

	return g.accepted() && g.snapshot.Validate(g.engine) == nil
}

func (g OperationGate) AllowDelete() bool {
	return true
}

func (g OperationGate) IsModuleDowngraded() bool {
	return g.snapshot != nil && g.snapshot.ModuleDowngraded
}

func (g OperationGate) accepted() bool {
	if g.snapshot == nil || g.snapshot.CommonError != nil {
		return false
	}

	provider := g.snapshot.Provider
	if provider.Status.ObservedGeneration != provider.Generation {
		return false
	}

	condition := map[string]string{
		EngineCAPI: v1alpha1.ConditionCAPIAccepted,
		EngineMCM:  v1alpha1.ConditionMCMAccepted,
	}[g.engine]

	return currentCondition(provider, v1alpha1.ConditionAccepted) && currentCondition(provider, condition)
}

func (s *ValidatedSnapshot) Validate(engine string) error {
	if s == nil || s.ModuleDowngraded {
		return nil
	}

	var errs []error
	if s.CommonError != nil {
		errs = append(errs, s.CommonError)
	}

	if s.Provider.Status.ObservedGeneration != s.Provider.Generation {
		errs = append(errs, errors.New("provider accepted status is stale"))
	}

	if s.ParametersError != nil {
		errs = append(errs, s.ParametersError)
	}

	engineSnapshot := s.Engines[engine]
	if engineSnapshot == nil {
		errs = append(errs, fmt.Errorf("provider engine %s has no validated snapshot", engine))
	} else {
		if engineSnapshot.ReadError != nil {
			errs = append(errs, engineSnapshot.ReadError)
		}

		if engineSnapshot.RevisionError != nil {
			errs = append(errs, engineSnapshot.RevisionError)
		}

		if engine == EngineMCM && s.MCMParamsError != nil {
			errs = append(errs, s.MCMParamsError)
		}

		observed := map[string]string{
			EngineCAPI: s.Provider.Status.ObservedEngineDigests.CAPI,
			EngineMCM:  s.Provider.Status.ObservedEngineDigests.MCM,
		}[engine]
		if observed == "" || observed != engineSnapshot.Digest {
			errs = append(errs, fmt.Errorf("provider engine %s digest is stale", engine))
		}
	}

	if s.Parameters == nil || s.Provider.Status.ObservedParametersRV == "" ||
		s.Provider.Status.ObservedParametersRV != s.Parameters.ResourceVersion {
		errs = append(errs, errors.New("provider parameters resourceVersion is not confirmed by Ready writer"))
	}

	if err := parametersRevision(s.Provider, s.Parameters); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

func (s *ValidatedSnapshot) ValidateRevisionOnly() error {
	if s == nil {
		return nil
	}

	return parametersRevision(s.Provider, s.Parameters)
}

func (s *ValidatedSnapshot) TemplateData(engine string) (map[string][]byte, error) {
	engineSnapshot := s.Engines[engine]
	if engineSnapshot == nil {
		return nil, fmt.Errorf("provider engine %s has no snapshot", engine)
	}

	if engineSnapshot.ReadError != nil {
		return nil, engineSnapshot.ReadError
	}

	if engineSnapshot.RevisionError != nil {
		return nil, engineSnapshot.RevisionError
	}

	result := make(map[string][]byte, len(engineSnapshot.Data))
	for key, value := range engineSnapshot.Data {
		result[key] = slices.Clone(value)
	}

	return result, nil
}

func ResolveValidatedSnapshot(
	ctx context.Context,
	reader client.Reader,
	secretReader SecretReader,
) (*ValidatedSnapshot, error) {
	provider, err := selectInfraProvider(ctx, reader)
	if err != nil || provider == nil {
		return nil, err
	}

	return LoadValidatedSnapshot(ctx, provider, secretReader, reader)
}

func selectInfraProvider(ctx context.Context, reader client.Reader) (*v1alpha1.InfraProvider, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProviderList"})

	if err := reader.List(ctx, list); err != nil {
		if runtimeNotRegistered(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list InfraProviders: %w", err)
	}

	if len(list.Items) == 0 {
		return nil, nil
	}

	sort.Slice(list.Items, func(i, j int) bool {
		a, b := list.Items[i], list.Items[j]
		if !a.GetCreationTimestamp().Time.Equal(b.GetCreationTimestamp().Time) {
			return a.GetCreationTimestamp().Time.Before(b.GetCreationTimestamp().Time)
		}

		return a.GetName() < b.GetName()
	})

	provider := &v1alpha1.InfraProvider{}
	if err := reader.Get(ctx, types.NamespacedName{Name: list.Items[0].GetName()}, provider); err != nil {
		return nil, fmt.Errorf("get InfraProvider %s: %w", list.Items[0].GetName(), err)
	}

	return provider, nil
}

func ResolveCapacityRules(ctx context.Context, reader client.Reader, registration Registration, instanceClassKind string) (*v1alpha1.CapacitySpec, error) {
	var provider *v1alpha1.InfraProvider
	if snapshot := registration.Snapshot; snapshot != nil {
		if snapshot.ModuleDowngraded {
			return nil, nil
		}
		provider = snapshot.Provider
	} else {
		list := &InfraProviderList{}
		if err := reader.List(ctx, list); err != nil {
			if runtimeNotRegistered(err) {
				return nil, nil
			}

			return nil, fmt.Errorf("list InfraProviders for capacity rules: %w", err)
		}
		for i := range list.Items {
			candidate := &list.Items[i]
			if provider == nil || candidate.CreationTimestamp.Before(&provider.CreationTimestamp) ||
				(candidate.CreationTimestamp.Equal(&provider.CreationTimestamp) && candidate.Name < provider.Name) {
				provider = candidate
			}
		}
	}

	if provider == nil || !currentCondition(provider, v1alpha1.ConditionAccepted) ||
		(registration.Type != "" && !strings.EqualFold(registration.Type, provider.Name)) {
		return nil, nil
	}

	instanceClass := provider.Spec.Machines.InstanceClass
	if instanceClass.Kind != instanceClassKind {
		return nil, nil
	}

	return instanceClass.Capacity, nil
}

func runtimeNotRegistered(err error) bool {
	return apimeta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) || apierrors.IsNotFound(err)
}

func readLegacyRegistration(ctx context.Context, reader client.Reader) (*corev1.Secret, error) {
	legacy := &corev1.Secret{}

	err := reader.Get(ctx, types.NamespacedName{Namespace: RegistrationSecretNamespace, Name: RegistrationSecretBaseName}, legacy)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("get legacy registration Secret: %w", err)
	}

	return legacy, nil
}

func loadEngineSnapshot(
	ctx context.Context,
	provider *v1alpha1.InfraProvider,
	engine string,
	secretReader SecretReader,
) *EngineSnapshot {
	result := &EngineSnapshot{
		Secrets: make(map[types.NamespacedName]*corev1.Secret),
		Data:    make(map[string][]byte),
	}
	refs := engineSecretRefs(provider, engine)

	var errs []error

	for _, template := range refs {
		ref := template.reference
		key := types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}

		if _, loaded := result.Secrets[key]; loaded {
			continue
		}

		secret, err := secretReader.GetProviderSecret(ctx, provider.Name, ref.Namespace, ref.Name)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		result.Secrets[key] = secret
	}

	for _, template := range refs {
		ref := template.reference
		secret := result.Secrets[types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}]

		if secret == nil || ref.Key == "" {
			continue
		}

		value, ok := secret.Data[ref.Key]
		if !ok {
			errs = append(errs, WithReason(v1alpha1.ReasonInvalidReference,
				fmt.Errorf("provider Secret %s/%s has no key %s", ref.Namespace, ref.Name, ref.Key)))
			continue
		}

		result.Data[template.slot] = value
	}

	result.ReadError = errors.Join(errs...)
	result.RevisionError = engineRevision(provider, result.Secrets)
	result.Digest = secretsDigest(result.Secrets, result.ReadError)

	return result
}

func ensureEngineSnapshot(snapshot *ValidatedSnapshot, engine string) *EngineSnapshot {
	result := snapshot.Engines[engine]
	if result == nil {
		result = &EngineSnapshot{Secrets: map[types.NamespacedName]*corev1.Secret{}, Data: map[string][]byte{}}
		snapshot.Engines[engine] = result
	}

	if result.Digest == "" {
		result.Digest = secretsDigest(result.Secrets, result.ReadError)
	}

	return result
}

func hasEngine(provider *v1alpha1.InfraProvider, engine string) bool {
	if engine == EngineCAPI {
		return provider.Spec.Machines.Engines.CAPI != nil
	}

	return provider.Spec.Machines.Engines.MCM != nil
}

type templateSecretRef struct {
	reference v1alpha1.SecretReference
	slot      string
}

func engineSecretRefs(provider *v1alpha1.InfraProvider, engine string) []templateSecretRef {
	if engine == EngineCAPI {
		capi := provider.Spec.Machines.Engines.CAPI
		if capi == nil {
			return nil
		}

		refs := []templateSecretRef{
			templateRef(capi.InfrastructureCluster.Template.SecretRef, CAPIClusterTemplateKey),
			templateRef(capi.MachineTemplate.Template.SecretRef, CAPIMachineTemplateKey),
		}
		if capi.InfrastructureCluster.Credentials != nil {
			refs = append(refs, templateRef(capi.InfrastructureCluster.Credentials.Template.SecretRef, CAPICredentialsTemplateKey))
		}

		return refs
	}

	mcm := provider.Spec.Machines.Engines.MCM
	if mcm == nil {
		return nil
	}

	return []templateSecretRef{
		templateRef(mcm.MachineClass.Template.SecretRef, machineClassTemplateKey),
		templateRef(mcm.MachineClass.ChecksumTemplate.SecretRef, machineClassChecksumKey),
		templateRef(mcm.MachineClass.Credentials.Template.SecretRef, machineClassConfigKey),
	}
}

func templateRef(ref v1alpha1.SecretReference, slot string) templateSecretRef {
	if ref.Key == "" {
		ref.Key = slot
	}

	return templateSecretRef{reference: ref, slot: slot}
}

func moduleDowngraded(snapshot *ValidatedSnapshot, legacy *corev1.Secret) bool {
	if legacy == nil || legacy.Annotations[v1alpha1.AnnotationDualPublish] == "true" || snapshot.CommonError != nil || len(snapshot.Engines) == 0 {
		return false
	}

	hasMissingOrForbidden := false
	if snapshot.ParametersError != nil {
		if !allErrorsNotFoundOrForbidden(snapshot.ParametersError) {
			return false
		}
		hasMissingOrForbidden = true
	}

	for _, engineSnapshot := range snapshot.Engines {
		if engineSnapshot.ReadError != nil {
			if !allErrorsNotFoundOrForbidden(engineSnapshot.ReadError) {
				return false
			}
			hasMissingOrForbidden = true
		}
	}

	return hasMissingOrForbidden
}

func allErrorsNotFoundOrForbidden(err error) bool {
	if err == nil {
		return false
	}

	type unwrapper interface{ Unwrap() []error }
	if joined, ok := err.(unwrapper); ok {
		unwrapped := joined.Unwrap()
		return len(unwrapped) > 0 && !slices.ContainsFunc(unwrapped, func(nested error) bool {
			return !allErrorsNotFoundOrForbidden(nested)
		})
	}

	return apierrors.IsNotFound(err) || apierrors.IsForbidden(err)
}

func errorChainNotFound(err error) bool {
	for err != nil {
		if apierrors.IsNotFound(err) {
			return true
		}

		type unwrapper interface{ Unwrap() []error }
		if joined, ok := err.(unwrapper); ok {
			return slices.ContainsFunc(joined.Unwrap(), errorChainNotFound)
		}

		err = errors.Unwrap(err)
	}

	return false
}

func secretsDigest(secrets map[types.NamespacedName]*corev1.Secret, readErr error) string {
	ordered := make([]*corev1.Secret, 0, len(secrets))
	for _, secret := range secrets {
		ordered = append(ordered, secret)
	}

	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].Namespace+"/"+ordered[i].Name < ordered[j].Namespace+"/"+ordered[j].Name
	})

	parts := make([]string, 0, len(ordered)+1)
	for _, secret := range ordered {
		parts = append(parts, fmt.Sprintf("%s/%s", secret.UID, secret.ResourceVersion))
	}

	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
	if readErr == nil {
		return digest
	}

	return errorMarker(readErr) + ":" + digest
}

func dependenciesDigest(snapshot *ValidatedSnapshot) string {
	parts := []string{errorMarker(snapshot.ParametersError) + ":" + objectDigest(snapshot.Parameters)}
	for _, engine := range []string{EngineCAPI, EngineMCM} {
		if engineSnapshot := snapshot.Engines[engine]; engineSnapshot != nil {
			parts = append(parts, engine+":"+engineSnapshot.Digest)
		}
	}

	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
}

func objectDigest(secret *corev1.Secret) string {
	if secret == nil {
		return ""
	}

	return fmt.Sprintf("%s/%s", secret.UID, secret.ResourceVersion)
}

func errorMarker(err error) string {
	switch {
	case err == nil:
		return ""
	case apierrors.IsForbidden(err):
		return "Forbidden"
	case apierrors.IsNotFound(err) || errorChainNotFound(err):
		return "NotFound"
	default:
		return "Error"
	}
}

func parametersRevision(provider *v1alpha1.InfraProvider, parameters *corev1.Secret) error {
	if parameters == nil {
		return nil
	}

	return revisionMismatch(provider, []*corev1.Secret{parameters})
}

func engineRevision(provider *v1alpha1.InfraProvider, secrets map[types.NamespacedName]*corev1.Secret) error {
	values := make([]*corev1.Secret, 0, len(secrets))
	for _, secret := range secrets {
		values = append(values, secret)
	}

	return revisionMismatch(provider, values)
}

func revisionMismatch(provider *v1alpha1.InfraProvider, secrets []*corev1.Secret) error {
	revision := provider.Annotations[v1alpha1.AnnotationReleaseRevision]
	if revision == "" {
		return WithReason(v1alpha1.ReasonRevisionMismatch, errors.New("provider has no release revision"))
	}

	for _, secret := range secrets {
		if secret.Annotations[v1alpha1.AnnotationReleaseRevision] != revision {
			return WithReason(v1alpha1.ReasonRevisionMismatch, errors.New("provider and Secret release revisions differ"))
		}
	}

	return nil
}

func registrationFromSnapshot(snapshot *ValidatedSnapshot) (Registration, error) {
	registration := registrationFromProvider(snapshot.Provider)
	parametersErr := decodeRegistrationParameters(&registration, snapshot.Parameters)
	registration.Data = registrationData(registration)

	return registration, WithReason(v1alpha1.ReasonInvalidConfiguration, parametersErr)
}

func registrationFromProvider(provider *v1alpha1.InfraProvider) Registration {
	registration := Registration{
		Type:              provider.Name,
		InstanceClassKind: provider.Spec.Machines.InstanceClass.Kind,
		FromInfraProvider: true,
	}

	instanceClassGV, err := schema.ParseGroupVersion(provider.Spec.Machines.InstanceClass.APIVersion)
	if err == nil && instanceClassGV.Group == "deckhouse.io" {
		registration.InstanceClassAPIVersion = instanceClassGV.Version
	}

	if capi := provider.Spec.Machines.Engines.CAPI; capi != nil {
		registration.CAPIClusterName = provider.Name
		registration.CAPIClusterKind = capi.InfrastructureCluster.Kind
		registration.CAPIClusterAPIVersion = capi.InfrastructureCluster.APIVersion
		registration.CAPIMachineTemplateKind = capi.MachineTemplate.Kind
		registration.CAPIMachineTemplateAPIVersion = capi.MachineTemplate.APIVersion
	}

	if mcm := provider.Spec.Machines.Engines.MCM; mcm != nil {
		registration.MachineClassKind = mcm.MachineClass.Kind
	}

	return registration
}

func decodeRegistrationParameters(registration *Registration, parameters *corev1.Secret) error {
	if parameters == nil {
		return nil
	}

	data := parameters.Data

	var errs []error
	if err := yaml.Unmarshal(data[v1alpha1.SecretKeyParametersYAML], &registration.CloudVariables); err != nil {
		errs = append(errs, fmt.Errorf("decode %s: %w", v1alpha1.SecretKeyParametersYAML, err))
	}

	zonesRaw, ok := data[v1alpha1.SecretKeyZonesYAML]
	if !ok {
		errs = append(errs, fmt.Errorf("provider parameters Secret has no %s", v1alpha1.SecretKeyZonesYAML))
	} else {
		zones, err := decodeZones(zonesRaw)
		if err != nil {
			errs = append(errs, err)
		}

		registration.Zones = zones
	}

	registration.Region = string(data[v1alpha1.SecretKeyRegion])
	registration.SSHPublicKey = string(data[v1alpha1.SecretKeySSHPublicKey])

	if raw, ok := data[v1alpha1.SecretKeyCloudConfigMounts]; ok {
		if err := yaml.Unmarshal(raw, &registration.CloudConfigMounts); err != nil {
			errs = append(errs, fmt.Errorf("decode %s: %w", v1alpha1.SecretKeyCloudConfigMounts, err))
		}
	}

	if name := string(data[v1alpha1.SecretKeyCAPIClusterName]); name != "" {
		registration.CAPIClusterName = name
	}

	return errors.Join(errs...)
}

func registrationData(registration Registration) map[string]any {
	return map[string]any{
		"type":                          registration.Type,
		"region":                        registration.Region,
		"zones":                         registration.Zones,
		InstanceClassKindKey:            registration.InstanceClassKind,
		InstanceClassAPIVersionKey:      registration.InstanceClassAPIVersion,
		"machineClassKind":              registration.MachineClassKind,
		"sshPublicKey":                  registration.SSHPublicKey,
		"capiClusterName":               registration.CAPIClusterName,
		"capiClusterKind":               registration.CAPIClusterKind,
		"capiClusterAPIVersion":         registration.CAPIClusterAPIVersion,
		"capiMachineTemplateKind":       registration.CAPIMachineTemplateKind,
		"capiMachineTemplateAPIVersion": registration.CAPIMachineTemplateAPIVersion,
	}
}

func decodeZones(raw []byte) ([]string, error) {
	data, err := yaml.YAMLToJSONStrict(raw)
	if err != nil {
		return nil, fmt.Errorf("decode zones.yaml: %w", err)
	}

	var zones []*string
	if err := json.Unmarshal(data, &zones); err != nil || zones == nil {
		var document struct {
			Zones []*string `json:"zones"`
		}
		if err := json.Unmarshal(data, &document); err != nil || document.Zones == nil {
			return nil, fmt.Errorf("decode zones.yaml as a zones list")
		}
		zones = document.Zones
	}

	names := make([]string, 0, len(zones))
	for i, zone := range zones {
		if zone == nil {
			return nil, fmt.Errorf("decode zones.yaml: zone at index %d is null", i)
		}
		names = append(names, *zone)
	}

	return deduplicateZones(names), nil
}

func deduplicateZones(zones []string) []string {
	seen := make(map[string]struct{}, len(zones))
	result := make([]string, 0, len(zones))
	for _, zone := range zones {
		if _, ok := seen[zone]; zone == "" || ok {
			continue
		}

		seen[zone] = struct{}{}
		result = append(result, zone)
	}

	return result
}

func currentCondition(provider *v1alpha1.InfraProvider, conditionType string) bool {
	condition := apimeta.FindStatusCondition(provider.Status.Conditions, conditionType)
	return condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration == provider.Generation
}
