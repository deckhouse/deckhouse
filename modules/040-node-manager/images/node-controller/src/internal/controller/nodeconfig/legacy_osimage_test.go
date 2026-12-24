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

package nodeconfig

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/testenv"
)

func TestPublishedOSImage(t *testing.T) {
	legacy := internalv1alpha1.OSImage{
		Digest: testOldOSImageDigest, Repository: "registry.example", Path: "engine/legacy", RootHash: "old-root-hash",
	}
	desiredImage := internalv1alpha1.OSImage{Digest: testOSImageDigest, Path: "engine/current"}
	shipped := internalv1alpha1.ExtensionStatus{Name: nodeletExtension, Digest: testNodeletDigest, State: extensionStateReady}
	object := func(image internalv1alpha1.OSImage, extensions ...internalv1alpha1.ExtensionStatus) *internalv1alpha1.NodeConfig {
		nc := appliedConfig("n1", internalv1alpha1.NodeSpec{OSImage: image})
		nc.Status.Extensions = extensions
		return &nc
	}
	applying := object(legacy, shipped)
	applying.Status.AppliedGeneration--
	older := object(legacy, internalv1alpha1.ExtensionStatus{
		Name: nodeletExtension, Digest: "sha256:older", State: extensionStateReady,
	})
	ready := object(legacy, shipped)

	running := internalv1alpha1.OSImage{Digest: legacy.Digest, RootHash: legacy.RootHash}
	rolledBack := notApplied("n1", internalv1alpha1.NodeSpec{
		SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
		OSImage:    desiredImage,
	})
	rolledBack.Status.Extensions = older.Status.Extensions
	rolledBack.Status.OSImage = &internalv1alpha1.OSImageStatus{
		Digest: running.Digest, RootHash: running.RootHash, FailedDigest: desiredImage.Digest,
	}
	trial := rolledBack.DeepCopy()
	trial.Status.OSImage.FailedDigest = ""
	trial.Status.OSImage.TrialDigest = desiredImage.Digest

	settled := notApplied("n1", internalv1alpha1.NodeSpec{SystemType: internalv1alpha1.SystemTypeLegacyImmutable})
	settled.Status.Extensions = older.Status.Extensions
	settled.Status.OSImage = &internalv1alpha1.OSImageStatus{Digest: running.Digest, RootHash: running.RootHash}
	stripped := settled.DeepCopy()
	meta.SetStatusCondition(&stripped.Status.Conditions, metav1.Condition{
		Type: internalv1alpha1.NodeConfigConditionTypeConfigurationApplied, Status: metav1.ConditionFalse,
		Reason: "Rejected", ObservedGeneration: stripped.Generation,
		Message: "spec.osImage must be set: the config has to name the OS image the node should run; " +
			"nothing from this configuration was applied, and the node runs the last accepted one",
	})

	for _, tc := range []struct {
		name     string
		desired  internalv1alpha1.OSImage
		existing *internalv1alpha1.NodeConfig
		expImage internalv1alpha1.OSImage
	}{
		{name: "release image on a new node", desired: desiredImage, expImage: desiredImage},
		{name: "release image replaces the old image", desired: desiredImage, existing: older, expImage: desiredImage},
		{name: "release image still wins on the shipped nodelet", desired: desiredImage, existing: ready, expImage: desiredImage},
		{name: "new operation-only node"},
		{name: "existing node without an image", existing: object(internalv1alpha1.OSImage{})},
		{name: "older nodelet", existing: older, expImage: legacy},
		{name: "unapplied or rolled-back target echoes running image", existing: &rolledBack, expImage: running},
		{name: "active trial keeps existing spec target", existing: trial, expImage: desiredImage},
		{name: "empty spec with settled running status and no rejection stays empty", existing: &settled},
		{name: "already-stripped spec rejected by older nodelet recovers from running status", existing: stripped, expImage: running},
		{name: "no reported extensions", existing: object(legacy), expImage: legacy},
		{
			name: "another extension reports the shipped digest",
			existing: object(legacy, internalv1alpha1.ExtensionStatus{
				Name: containerdExtension, Digest: testNodeletDigest, State: extensionStateReady,
			}),
			expImage: legacy,
		},
		{
			name: "shipped nodelet is not ready",
			existing: object(legacy, internalv1alpha1.ExtensionStatus{
				Name: nodeletExtension, Digest: testNodeletDigest, State: extensionStatePending,
			}),
			expImage: legacy,
		},
		{name: "shipped nodelet is ready but the generation is not applied", existing: applying, expImage: legacy},
		{name: "shipped nodelet applied", existing: ready},
	} {
		t.Run(tc.name, func(t *testing.T) {
			desired := internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
				OSImage:    tc.desired,
				Extensions: []internalv1alpha1.Extension{
					{Name: containerdExtension, Digest: testContainerdDigest},
					{Name: nodeletExtension, Digest: testNodeletDigest},
				},
			}
			require.Equal(t, tc.expImage, publishedOSImage(desired, tc.existing))
		})
	}
}

func TestNodeConfigRolloutInputsChangedTracksOSImageStatus(t *testing.T) {
	running := &internalv1alpha1.OSImageStatus{Digest: testOldOSImageDigest, RootHash: "old-root-hash"}
	for _, tc := range []struct {
		name       string
		before     *internalv1alpha1.OSImageStatus
		after      *internalv1alpha1.OSImageStatus
		expChanged bool
	}{
		{name: "running image appeared", after: running, expChanged: true},
		{
			name:       "running digest changed",
			before:     running,
			after:      &internalv1alpha1.OSImageStatus{Digest: testOSImageDigest, RootHash: running.RootHash},
			expChanged: true,
		},
		{
			name:       "running root hash changed",
			before:     running,
			after:      &internalv1alpha1.OSImageStatus{Digest: running.Digest, RootHash: "new-root-hash"},
			expChanged: true,
		},
		{
			name:       "trial digest cleared",
			before:     &internalv1alpha1.OSImageStatus{Digest: running.Digest, RootHash: running.RootHash, TrialDigest: testOSImageDigest},
			after:      running,
			expChanged: true,
		},
		{name: "running image disappeared", before: running, expChanged: true},
		{
			name:   "only the running slot changed",
			before: &internalv1alpha1.OSImageStatus{Digest: running.Digest, RootHash: running.RootHash, Slot: "a"},
			after:  &internalv1alpha1.OSImageStatus{Digest: running.Digest, RootHash: running.RootHash, Slot: "b"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := &internalv1alpha1.NodeConfig{Status: internalv1alpha1.NodeConfigStatus{OSImage: tc.before}}
			after := &internalv1alpha1.NodeConfig{Status: internalv1alpha1.NodeConfigStatus{OSImage: tc.after}}
			require.Equal(t, tc.expChanged, nodeConfigRolloutInputsChanged(before, after))
		})
	}

	t.Run("only the configuration reason changed from Pending to Rejected", func(t *testing.T) {
		before := notApplied("n1", internalv1alpha1.NodeSpec{SystemType: internalv1alpha1.SystemTypeLegacyImmutable})
		before.Status.OSImage = running
		before.Status.Extensions = []internalv1alpha1.ExtensionStatus{
			{Name: nodeletExtension, Digest: "sha256:older", State: extensionStateReady},
		}
		const applied = internalv1alpha1.NodeConfigConditionTypeConfigurationApplied
		meta.SetStatusCondition(&before.Status.Conditions, metav1.Condition{
			Type: applied, Status: metav1.ConditionFalse, Reason: "Pending", ObservedGeneration: before.Generation,
		})
		after := before.DeepCopy()
		meta.FindStatusCondition(after.Status.Conditions, applied).Reason = "Rejected"

		desired := internalv1alpha1.NodeSpec{
			SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
			Extensions: []internalv1alpha1.Extension{{Name: nodeletExtension, Digest: testNodeletDigest}},
		}
		require.Equal(t, internalv1alpha1.OSImage{}, publishedOSImage(desired, &before))
		require.Equal(t, internalv1alpha1.OSImage{Digest: running.Digest, RootHash: running.RootHash}, publishedOSImage(desired, after))
		require.True(t, nodeConfigRolloutInputsChanged(&before, after))
	})
}

func TestOSImagePreservedUntilEngineNodeAppliesShippedNodelet(t *testing.T) {
	var digests map[string]map[string]string
	require.NoError(t, json.Unmarshal([]byte(testenv.ImagesDigestsJSON(testContainerdDigest)), &digests))
	delete(digests["nodeManager"], "engine")
	data, err := json.Marshal(digests)
	require.NoError(t, err)

	cluster := mutableCluster(t, string(data),
		dnsService(kubeDNSServiceName, "kube-dns", "10.0.0.10"),
		clusterCAConfigMapObject(testenv.TestClusterCA),
		clusterConfigSecret("clusterDomain: cluster.local\n"),
	)
	r := &Reconciler{sources: sourceReaderOver(cluster)}
	p := newPass()
	p.derivedVersion = &versionResult{version: testenv.TestKubernetesVersion}

	ng := immutableGroup("worker")
	node := nodeInGroup("worker-0", ng.Name)
	legacy := internalv1alpha1.OSImage{Digest: testOldOSImageDigest, Path: "engine/legacy"}
	existing := appliedConfig(node.Name, internalv1alpha1.NodeSpec{
		SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
		OSImage:    legacy,
	})
	existing.Status.Extensions = []internalv1alpha1.ExtensionStatus{
		{Name: nodeletExtension, Digest: "sha256:older", State: extensionStateReady},
	}

	before, err := r.renderNode(t.Context(), ng, &node, &existing, p)
	require.NoError(t, err)
	require.Equal(t, legacy, before.OSImage)

	existing.Status.Extensions[0].Digest = testNodeletDigest
	after, err := r.renderNode(t.Context(), ng, &node, &existing, p)
	require.NoError(t, err)
	require.Equal(t, internalv1alpha1.OSImage{}, after.OSImage)
}
