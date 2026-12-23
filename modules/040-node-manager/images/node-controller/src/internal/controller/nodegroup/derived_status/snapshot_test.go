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
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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
