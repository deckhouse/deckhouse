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

import internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"

// Nodelet v0.2.1 and older reject a NodeConfig without spec.osImage,
// so removing it too early prevents them from updating to v0.2.2 or newer.
func publishedOSImage(desired internalv1alpha1.NodeSpec, existing *internalv1alpha1.NodeConfig) internalv1alpha1.OSImage {
	return publishedOSImageForNodelet(desired, existing, "")
}

func publishedOSImageForNodelet(desired internalv1alpha1.NodeSpec, existing *internalv1alpha1.NodeConfig, bundledNodeletVersion string) internalv1alpha1.OSImage {
	if desired.OSImage != (internalv1alpha1.OSImage{}) {
		return desired.OSImage
	}

	if existing == nil || runsShippedNodelet(desired, existing, bundledNodeletVersion) {
		return internalv1alpha1.OSImage{}
	}

	running := existing.Status.OSImage
	if running == nil || running.Digest == "" || running.TrialDigest != "" {
		return existing.Spec.OSImage
	}

	if existing.Spec.OSImage != (internalv1alpha1.OSImage{}) {
		if running.Digest == existing.Spec.OSImage.Digest {
			return existing.Spec.OSImage
		}
	} else if _, refused := configRefused(existing, []string{"Rejected"}); !refused {
		return internalv1alpha1.OSImage{}
	}

	return internalv1alpha1.OSImage{Digest: running.Digest, RootHash: running.RootHash}
}
