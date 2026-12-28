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

package derived_status

import (
	"context"
	"errors"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	providermock "github.com/deckhouse/node-controller/internal/cloudprovider/mock"
)

// The snapshot is the package's whole input. Building it in one place is what makes the derive and
// the validate halves see the same world: they used to read the zones, the InstanceClass and the
// type catalog once each.
func TestBuildSnapshot_StaticNodeGroupReadsStaticConfigOnly(t *testing.T) {
	s := newTestService(t, testSecret(staticConfigSecretNamespace, staticConfigSecretName, map[string][]byte{
		staticConfigKey: []byte("internalNetworkCIDRs:\n- 10.0.0.0/24\n"),
	}))
	ng := &v1.NodeGroup{}
	ng.Name = "master"
	ng.Spec.NodeType = v1.NodeTypeStatic

	snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))

	require.NoError(t, err)
	require.NotNil(t, snap.StaticConfig)
	require.Empty(t, snap.Provider.Type)
	require.Nil(t, snap.InstanceClass)
	require.Nil(t, snap.DefaultZones, "zones belong to the cloud overlay a Static NodeGroup never gets")
}

// The registration is an input contract: guessing a missing version can rename immutable
// templates, so nothing is read at a guessed version. The snapshot still builds for the rest of
// the cluster — Validate reports the missing field per NodeGroup instead of failing the whole read.
func TestBuildSnapshot_CloudEphemeralReportsMissingPublishedVersion(t *testing.T) {
	registration := validMCMRegistrationData("aws", "AWSInstanceClass", "v1")
	delete(registration, "instanceClassAPIVersion")
	s := newTestService(t, providermock.DefaultRegistration(registration))
	ng := &v1.NodeGroup{}
	ng.Name = "worker"
	ng.Spec.NodeType = v1.NodeTypeCloudEphemeral
	ng.Spec.CloudInstances = &v1.CloudInstancesSpec{
		ClassReference: v1.ClassReference{Kind: "AWSInstanceClass", Name: "worker"},
	}

	snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))

	require.NoError(t, err)
	require.Nil(t, snap.InstanceClass, "no version to read the class at")
	require.Contains(t, Validate(ng, snap).Error, "instanceClassAPIVersion")
}

// One provider field the cluster context does not need must not take the context down. Rendering
// paths validate the registration themselves.
func TestBuildSnapshot_IncompleteRegistrationStillDescribesTheNodeGroup(t *testing.T) {
	registration := validMCMRegistrationData("aws", "AWSInstanceClass", "v1")
	delete(registration, "region")
	s := newTestService(t, providermock.DefaultRegistration(registration))
	ng := &v1.NodeGroup{}
	ng.Name = "worker"
	ng.Spec.NodeType = v1.NodeTypeCloudEphemeral

	snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))

	require.NoError(t, err)
	require.Equal(t, "AWSInstanceClass", snap.Provider.InstanceClassKind)
}

// A cluster with no cloud provider at all yields an empty snapshot, not an error: that is a static
// cluster, and every Static NodeGroup in it must still resolve.
func TestBuildSnapshot_NoCloudProviderIsNotAnError(t *testing.T) {
	s := newTestService(t)
	ng := &v1.NodeGroup{}
	ng.Name = "worker"
	ng.Spec.NodeType = v1.NodeTypeCloudEphemeral

	snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))

	require.NoError(t, err)
	require.Empty(t, snap.Provider.InstanceClassKind)
	require.Nil(t, snap.InstanceClass)
}

// An InstanceClass can be deleted between the List that check #2 uses and the Get that reads its
// spec, inside a single pass. Both checks then see the stale name and pass, so unless the snapshot
// records the failure the NodeGroup is declared processed and publishes instanceClass: null —
// dropping a real class from the element and shifting the checksum on its nodes.
func TestBuildSnapshot_ClassDeletedMidPassIsRecorded(t *testing.T) {
	const kind = "AWSInstanceClass"

	scheme := newTestScheme(t)
	gvk := schema.GroupVersionKind{Group: instanceClassGroup, Version: "v1", Kind: kind}
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind(kind+"List"), &unstructured.UnstructuredList{})

	existing := &unstructured.Unstructured{}
	existing.SetGroupVersionKind(gvk)
	existing.SetName("worker")

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(existing, providermock.DefaultRegistration(validMCMRegistrationData("aws", kind, "v1"))).
		WithInterceptorFuncs(interceptor.Funcs{
			// The List still returns it; the Get no longer does.
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if u, ok := obj.(*unstructured.Unstructured); ok && u.GroupVersionKind().Kind == kind {
					return apierrors.NewNotFound(schema.GroupResource{Resource: "awsinstanceclasses"}, key.Name)
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
	s := &Service{Client: c}

	ng := &v1.NodeGroup{}
	ng.Name = "worker"
	ng.Spec.NodeType = v1.NodeTypeCloudEphemeral
	ng.Spec.CloudInstances = &v1.CloudInstancesSpec{
		ClassReference: v1.ClassReference{Kind: kind, Name: "worker"},
		MinPerZone:     0,
		MaxPerZone:     3,
	}

	snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))
	require.NoError(t, err)
	require.Nil(t, snap.InstanceClass)
	require.Error(t, snap.CapacityErr, "a class that vanished mid-pass must be recorded")

	check := Validate(ng, snap)
	require.False(t, check.Processed, "an unreadable class must not be published as processed")
	require.NotEmpty(t, check.Error)
}

// The autoscaler needs a template NodeInfo for every node group it discovers. A group with
// minPerZone above zero never scales from zero, but it still spends time with no registered Node —
// while its only Node boots, or mid-churn — and with no template the clusterapi provider fails
// ResourcesLeft with "No node info for: <group>", which up to cluster-autoscaler 1.34 aborts
// scale-up for every other group in the cluster (from 1.35 only this group is skipped). So
// TemplateCapacity is resolved regardless of minPerZone.
//
// What must not follow is publishing it: nodeCapacity is a top-level key of the NodeGroup element,
// and bashible-apiserver's AddToChecksum excludes only the replica counters under cloudInstances —
// so a newly published key changes configurationChecksum and re-runs node configuration fleet-wide.
func TestBuildSnapshot_TemplateCapacityIsResolvedAboveZeroMinButNotPublished(t *testing.T) {
	for _, tc := range []struct {
		name          string
		minPerZone    int32
		wantPublished bool
	}{
		{name: "scale from zero publishes", minPerZone: 0, wantPublished: true},
		{name: "fixed size does not publish", minPerZone: 1, wantPublished: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDVPTestService(t, "worker", 4, "8Gi")

			ng := &v1.NodeGroup{}
			ng.Name = "worker"
			ng.Spec.NodeType = v1.NodeTypeCloudEphemeral
			ng.Spec.CloudInstances = &v1.CloudInstancesSpec{
				ClassReference: v1.ClassReference{Kind: "DVPInstanceClass", Name: "worker"},
				MinPerZone:     tc.minPerZone,
				MaxPerZone:     3,
			}

			snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))
			require.NoError(t, err)
			require.NoError(t, snap.CapacityErr)

			require.NotNil(t, snap.TemplateCapacity, "the MachineDeployment annotations have no other source")
			require.Equal(t, "4", snap.TemplateCapacity.CPU.String())
			require.Equal(t, "8Gi", snap.TemplateCapacity.Memory.String())
			require.Equal(t, "30Gi", snap.TemplateCapacity.BootDisk.String(), "the ephemeral-disk annotation is built from it")

			result, err := Derive(t.Context(), ng, snap)
			require.NoError(t, err)
			require.NotNil(t, result.TemplateCapacity)

			element := ResolveNodeGroup(ResolveInput{
				Name:           ng.Name,
				NodeType:       ng.Spec.NodeType,
				Spec:           ng.Spec,
				CloudProcessed: true,
			}, result).ToMap()

			if tc.wantPublished {
				require.NotNil(t, snap.Capacity)
				require.Contains(t, element, "nodeCapacity", "scale-from-zero has always published it")
				require.Equal(t, "0", element["nodeCapacity"].(map[string]interface{})["rootDisk"],
					"a dvp class has always published rootDisk \"0\"; the boot disk would re-run bashible on every node")
			} else {
				require.Nil(t, snap.Capacity, "only scale-from-zero publishes the value")
				require.Nil(t, result.NodeCapacity)
				require.NotContains(t, element, "nodeCapacity",
					"publishing it here changes configurationChecksum and re-runs bashible on every node")
			}
		})
	}
}

// A capacity that does not resolve stops a group that scales from zero (check #3) and only warns
// about one with nodes, whose MachineDeployments are still rendered.
func TestBuildSnapshot_UnresolvedCapacity(t *testing.T) {
	for _, tc := range []struct {
		name       string
		minPerZone int32
		wantError  bool
	}{
		{name: "scale from zero is an error", minPerZone: 0, wantError: true},
		{name: "a group with nodes is a warning", minPerZone: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No memory size: the dvp class cannot be sized.
			s := newDVPTestService(t, "worker", 4, "")

			ng := &v1.NodeGroup{}
			ng.Name = "worker"
			ng.Spec.NodeType = v1.NodeTypeCloudEphemeral
			ng.Spec.CloudInstances = &v1.CloudInstancesSpec{
				ClassReference: v1.ClassReference{Kind: "DVPInstanceClass", Name: "worker"},
				MinPerZone:     tc.minPerZone,
				MaxPerZone:     3,
			}

			snap, err := s.BuildSnapshot(t.Context(), ng, testProvider(t, s, ng))
			require.NoError(t, err)
			require.Nil(t, snap.TemplateCapacity)
			check := Validate(ng, snap)

			if tc.wantError {
				require.Error(t, snap.CapacityErr)
				require.NoError(t, snap.TemplateCapacityErr)
				require.False(t, check.Processed)
				require.Contains(t, check.Error, "ScaleFromZero will not work")
				require.Empty(t, check.CapacityWarning)
			} else {
				require.NoError(t, snap.CapacityErr, "check #3 is for scale from zero only")
				require.Error(t, snap.TemplateCapacityErr)
				require.True(t, check.Processed)
				require.Empty(t, check.Error)
				require.Contains(t, check.CapacityWarning, "The MachineDeployments carry no capacity annotations")
			}
		})
	}
}

// newDVPTestService serves one DVPInstanceClass whose spec carries its own capacity, so the test
// does not depend on the InstanceTypesCatalog being present.
func newDVPTestService(t *testing.T, className string, cores int64, memory string) *Service {
	t.Helper()

	const kind = "DVPInstanceClass"

	scheme := newTestScheme(t)
	gvk := schema.GroupVersionKind{Group: instanceClassGroup, Version: "v1", Kind: kind}
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind(kind+"List"), &unstructured.UnstructuredList{})

	ic := &unstructured.Unstructured{Object: map[string]interface{}{
		"spec": map[string]interface{}{
			"rootDisk": map[string]interface{}{"size": "30Gi"},
			"virtualMachine": map[string]interface{}{
				"cpu":    map[string]interface{}{"cores": cores},
				"memory": map[string]interface{}{"size": memory},
			},
		},
	}}
	ic.SetGroupVersionKind(gvk)
	ic.SetName(className)

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(ic, providermock.DefaultRegistration(validCAPIRegistrationData("dvp", kind, "v1"))).
		Build()

	return &Service{Client: c}
}

// An unreadable source must abort the pass: an empty provider reads as "no cloud", which drops
// instanceClass from the published element and re-runs bashible on every node. The provider half
// of that guard now sits at the load boundary — see cloudprovider.TestGetCatalog_Errors;
// here the cluster UUID stands for the sources this package still reads itself.
func TestBuildSnapshot_UnreadableSourceAborts(t *testing.T) {
	s := newDeniedSecretService(t, clusterUUIDConfigMapName)
	ng := &v1.NodeGroup{}
	ng.Name = "worker"
	ng.Spec.NodeType = v1.NodeTypeCloudEphemeral

	_, err := s.BuildSnapshot(t.Context(), ng, cloudprovider.Registration{})

	require.ErrorContains(t, err, "read cluster uuid configmap")
}

func TestBuildSnapshot_InfraProviderCapacityPublication(t *testing.T) {
	for _, tc := range []struct {
		name       string
		engine     string
		backed     bool
		minPerZone int32
	}{
		{name: "legacy registration", engine: EngineCAPI},
		{name: "InfraProvider registration", engine: EngineCAPI, backed: true},
		{name: "CAPI checksum", engine: EngineCAPI, backed: true, minPerZone: 1},
		{name: "MCM legacy registration", engine: engineMCM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := capacityRulesProvider()
			spec := map[string]any{"vcpu": int64(4), "ram": int64(8192)}
			registrationData := validCAPIRegistrationData
			if tc.engine == engineMCM {
				registrationData = validMCMRegistrationData
			}
			s, ng, reg := newCapacityRulesFixtureWithRegistration(t, provider, spec, nil, tc.backed, registrationData)
			ng.Spec.CloudInstances.MinPerZone = tc.minPerZone

			snap, err := s.BuildSnapshot(t.Context(), ng, reg)
			require.NoError(t, err)
			require.Equal(t, tc.engine, snap.Engine)
			require.NoError(t, snap.CapacityErr)
			require.NoError(t, snap.TemplateCapacityErr)
			require.NotNil(t, snap.TemplateCapacity)
			require.Equal(t, "4", snap.TemplateCapacity.CPU.String())
			require.Equal(t, "8Gi", snap.TemplateCapacity.Memory.String())
			require.Equal(t, "50Gi", snap.TemplateCapacity.BootDisk.String())

			resolved, validationErr, err := s.ResolveNodeGroup(t.Context(), ng, reg)
			require.NoError(t, err)
			require.Empty(t, validationErr)
			require.True(t, resolved.CloudProcessed)
			if tc.minPerZone == 0 {
				require.NotNil(t, snap.Capacity)
				require.Equal(t, "4", snap.Capacity.CPU.String())
				require.Equal(t, "8Gi", snap.Capacity.Memory.String())
				require.True(t, snap.Capacity.RootDisk.IsZero(), "boot disk must not alter published rootDisk")
				require.NotNil(t, resolved.NodeCapacity)
			} else {
				require.Nil(t, snap.Capacity)
				require.Nil(t, resolved.NodeCapacity)
				require.NotContains(t, resolved.ToMap(), "nodeCapacity", "the key would alter configurationChecksum")
			}
		})
	}
}

func TestBuildSnapshot_InfraProviderCapacityRuleSources(t *testing.T) {
	t.Run("nested fields and units", func(t *testing.T) {
		provider := capacityRulesProvider()
		rules := provider.Spec.Machines.InstanceClass.Capacity
		rules.CPU.Field = "hardware.cpu"
		rules.Memory.Field = "hardware.memory"
		rules.RootDisk.Field = "hardware.disk"
		spec := map[string]any{"hardware": map[string]any{"cpu": int64(6), "memory": int64(12288), "disk": int64(80)}}
		s, ng, reg := newCapacityRulesFixture(t, provider, spec, nil, false)
		requireRuleCapacity(t, s, ng, reg, "6", "12Gi", "80Gi")
	})

	t.Run("instance type catalog", func(t *testing.T) {
		provider := capacityRulesProvider()
		provider.Spec.Machines.InstanceClass.Capacity = &v1alpha1.CapacitySpec{
			InstanceType: &v1alpha1.CapacityFieldSpec{Field: "hardware.flavor"},
		}
		spec := map[string]any{"hardware": map[string]any{"flavor": "example.large"}}
		catalog := []any{map[string]any{"name": "example.large", "cpu": "12", "memory": "24Gi", "rootDisk": "100Gi"}}
		s, ng, reg := newCapacityRulesFixture(t, provider, spec, catalog, false)
		requireRuleCapacity(t, s, ng, reg, "12", "24Gi", "100Gi")
	})

	for _, field := range []string{"vcpu", "ram"} {
		t.Run("required field "+field, func(t *testing.T) {
			provider := capacityRulesProvider()
			spec := map[string]any{"vcpu": int64(4), "ram": int64(8192)}
			value := spec[field]
			delete(spec, field)
			s, ng, reg := newCapacityRulesFixture(t, provider, spec, nil, false)
			requireUnresolvedRuleCapacity(t, s, ng, reg)

			// With the missing field restored, the same rules must resolve.
			spec[field] = value
			s, ng, reg = newCapacityRulesFixture(t, provider, spec, nil, false)
			requireRuleCapacity(t, s, ng, reg, "4", "8Gi", "50Gi")
		})
	}

	t.Run("explicit capacity overrides rules", func(t *testing.T) {
		provider := capacityRulesProvider()
		spec := map[string]any{
			"vcpu": int64(4), "ram": int64(8192),
			"capacity": map[string]any{"cpu": "10", "memory": "20Gi"},
		}
		s, ng, reg := newCapacityRulesFixture(t, provider, spec, nil, false)
		snap, err := s.BuildSnapshot(t.Context(), ng, reg)
		require.NoError(t, err)
		require.NoError(t, snap.CapacityErr)
		require.NotNil(t, snap.Capacity)
		require.Equal(t, "10", snap.Capacity.CPU.String())
		require.Equal(t, "20Gi", snap.Capacity.Memory.String())

		// The rules must be usable once the explicit capacity is removed.
		delete(spec, "capacity")
		s, ng, reg = newCapacityRulesFixture(t, provider, spec, nil, false)
		requireRuleCapacity(t, s, ng, reg, "4", "8Gi", "50Gi")
	})
}

func TestBuildSnapshot_InfraProviderCapacityInvalidRootDisk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
	}{
		{name: "malformed", value: "invalid"},
		{name: "negative", value: int64(-1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := map[string]any{"vcpu": int64(4), "ram": int64(8192), "diskSizeGB": tc.value}
			s, ng, reg := newCapacityRulesFixture(t, capacityRulesProvider(), spec, nil, false)

			snap, err := s.BuildSnapshot(t.Context(), ng, reg)
			require.NoError(t, err)
			require.ErrorContains(t, snap.CapacityErr, "resolve root disk capacity")
			require.ErrorContains(t, snap.CapacityErr, "diskSizeGB")
			require.Nil(t, snap.Capacity)
		})
	}
}

func TestBuildSnapshot_InfraProviderCapacityLookupIsLazyForBuiltInClass(t *testing.T) {
	provider := capacityRulesProvider()
	provider.Name = "aws"
	provider.Spec.Machines.InstanceClass.Kind = "AWSInstanceClass"
	spec := map[string]any{"instanceType": "m5.large"}
	catalog := []any{map[string]any{"name": "m5.large", "cpu": "2", "memory": "8Gi", "rootDisk": "30Gi"}}
	s, ng, reg := newCapacityRulesFixture(t, provider, spec, catalog, false)

	var infraProviderLists int
	s.Client = interceptor.NewClient(s.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, typed := list.(*cloudprovider.InfraProviderList); typed || list.GetObjectKind().GroupVersionKind().Kind == "InfraProviderList" {
				infraProviderLists++
				return errors.New("InfraProvider list unavailable")
			}
			return c.List(ctx, list, opts...)
		},
	})

	snap, err := s.BuildSnapshot(t.Context(), ng, reg)
	require.NoError(t, err)
	require.Zero(t, infraProviderLists)
	require.NoError(t, snap.CapacityErr)
	require.NotNil(t, snap.Capacity)
	require.Equal(t, "2", snap.Capacity.CPU.String())
	require.Equal(t, "8Gi", snap.Capacity.Memory.String())
}

func TestBuildSnapshot_InfraProviderCapacityRuleGates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mutate   func(*v1alpha1.InfraProvider)
		rollback bool
	}{
		{name: "rejected", mutate: func(p *v1alpha1.InfraProvider) {
			p.Status.Conditions[0].Status = metav1.ConditionFalse
		}},
		{name: "stale Accepted condition", mutate: func(p *v1alpha1.InfraProvider) {
			p.Status.Conditions[0].ObservedGeneration = p.Generation - 1
		}},
		{name: "missing Accepted condition", mutate: func(p *v1alpha1.InfraProvider) {
			p.Status.Conditions = nil
		}},
		{name: "ModuleDowngraded snapshot", rollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := capacityRulesProvider()
			if tc.mutate != nil {
				tc.mutate(provider)
			}
			spec := map[string]any{"vcpu": int64(4), "ram": int64(8192)}
			if !tc.rollback {
				s, ng, reg := newCapacityRulesFixture(t, provider, spec, nil, false)
				requireUnresolvedRuleCapacity(t, s, ng, reg)
			}
			s, ng, reg := newCapacityRulesFixture(t, provider, spec, nil, true)
			reg.Snapshot.ModuleDowngraded = tc.rollback
			requireUnresolvedRuleCapacity(t, s, ng, reg)

			// The gate, not the class or its rules, is the only thing blocking capacity.
			s, ng, reg = newCapacityRulesFixture(t, capacityRulesProvider(), spec, nil, true)
			requireRuleCapacity(t, s, ng, reg, "4", "8Gi", "50Gi")
		})
	}
}

func capacityRulesProvider() *v1alpha1.InfraProvider {
	return &v1alpha1.InfraProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "example", Generation: 2},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			InstanceClass: v1alpha1.InstanceClassSpec{
				Kind: "ExampleInstanceClass", APIVersion: "deckhouse.io/v1",
				Capacity: &v1alpha1.CapacitySpec{
					CPU:      &v1alpha1.CapacityFieldSpec{Field: "vcpu"},
					Memory:   &v1alpha1.CapacityFieldSpec{Field: "ram", Unit: "Mi"},
					RootDisk: &v1alpha1.CapacityFieldSpec{Field: "diskSizeGB", Unit: "Gi", Default: "50Gi"},
				},
			},
		}},
		Status: v1alpha1.InfraProviderStatus{
			ObservedGeneration: 2,
			Conditions: []metav1.Condition{
				{Type: v1alpha1.ConditionAccepted, Status: metav1.ConditionTrue, ObservedGeneration: 2, Reason: "Valid"},
			},
		},
	}
}

func newCapacityRulesFixture(t *testing.T, provider *v1alpha1.InfraProvider, spec map[string]any, catalog []any, backed bool) (*Service, *v1.NodeGroup, cloudprovider.Registration) {
	t.Helper()
	return newCapacityRulesFixtureWithRegistration(t, provider, spec, catalog, backed, validCAPIRegistrationData)
}

func newCapacityRulesFixtureWithRegistration(t *testing.T, provider *v1alpha1.InfraProvider, spec map[string]any, catalog []any, backed bool, registrationData func(string, string, string) map[string][]byte) (*Service, *v1.NodeGroup, cloudprovider.Registration) {
	t.Helper()

	scheme := newTestScheme(t)
	cloudprovider.AddInfraProviderToScheme(scheme)
	kind := provider.Spec.Machines.InstanceClass.Kind
	gvk := schema.GroupVersionKind{Group: instanceClassGroup, Version: "v1", Kind: kind}
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind(kind+"List"), &unstructured.UnstructuredList{})
	ic := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	ic.SetGroupVersionKind(gvk)
	ic.SetName("worker")

	objects := []client.Object{provider, ic, kubernetesSourceConfigMap(k8sversions.Default().MajorMinor)}
	if !backed {
		objects = append(objects, providermock.DefaultRegistration(registrationData(provider.Name, kind, "v1")))
	}
	if catalog != nil {
		catalogGVK := schema.GroupVersionKind{Group: instanceClassGroup, Version: instanceTypesCatalogVersion, Kind: "InstanceTypesCatalog"}
		scheme.AddKnownTypeWithName(catalogGVK, &unstructured.Unstructured{})
		obj := &unstructured.Unstructured{Object: map[string]any{"instanceTypes": catalog}}
		obj.SetGroupVersionKind(catalogGVK)
		obj.SetName(instanceTypesCatalogName)
		objects = append(objects, obj)
	}
	s := &Service{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()}
	ng := &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: "worker"}}
	ng.Spec.NodeType = v1.NodeTypeCloudEphemeral
	ng.Spec.CloudInstances = &v1.CloudInstancesSpec{ClassReference: v1.ClassReference{Kind: kind, Name: "worker"}, MaxPerZone: 3}

	if !backed {
		reg := testProvider(t, s, ng) // Wave 1 uses the legacy registration even when an InfraProvider exists.
		require.Nil(t, reg.Snapshot)
		return s, ng, reg
	}
	// Supply an InfraProvider-backed registration directly so that pending and downgrade
	// snapshots also reach the capacity consumer rather than being filtered out by the catalog.
	reg, err := cloudprovider.DecodeRegistration(registrationData(provider.Name, kind, "v1"))
	require.NoError(t, err)
	reg.FromInfraProvider = true
	reg.Snapshot = &cloudprovider.ValidatedSnapshot{Provider: provider}
	return s, ng, reg
}

func requireRuleCapacity(t *testing.T, s *Service, ng *v1.NodeGroup, reg cloudprovider.Registration, cpu, memory, bootDisk string) {
	t.Helper()
	snap, err := s.BuildSnapshot(t.Context(), ng, reg)
	require.NoError(t, err)
	require.NoError(t, snap.CapacityErr, "the incumbent's current Accepted rules should resolve capacity")
	require.NotNil(t, snap.Capacity)
	require.Equal(t, cpu, snap.Capacity.CPU.String())
	require.Equal(t, memory, snap.Capacity.Memory.String())
	require.Equal(t, bootDisk, snap.Capacity.BootDisk.String())
}

func requireUnresolvedRuleCapacity(t *testing.T, s *Service, ng *v1.NodeGroup, reg cloudprovider.Registration) {
	t.Helper()
	snap, err := s.BuildSnapshot(t.Context(), ng, reg)
	require.NoError(t, err)
	require.Error(t, snap.CapacityErr)
	require.Nil(t, snap.Capacity)
	resolved, validationErr, err := s.ResolveNodeGroup(t.Context(), ng, reg)
	require.NoError(t, err)
	require.Contains(t, validationErr, "ScaleFromZero will not work")
	require.False(t, resolved.CloudProcessed)
}
