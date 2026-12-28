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

package bootstrapsecrets

import (
	"context"
	"encoding/json"
	"fmt"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/bootstrap"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/bashiblecontext"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
)

// imagesDigestsKey is the ConfigMap key the digests live under; the ConfigMap
// name itself is bootstrap.ImagesDigestsConfigMapName, shared with every other
// consumer of the render.
const imagesDigestsKey = "images_digests.json"

// BuildInput collects everything the bootstrap templates read for one NodeGroup.
// The readers are bashiblecontext's, not copies: ReadEndpoints alone carries the
// pod-readiness rules a second implementation would drift from silently.
//
// token is what the render writes to /var/lib/bashible/bootstrap-token: a minted
// token for the Secrets this controller writes, the <<BOOTSTRAP_TOKEN>> literal
// for the MCM machine-class Secret, where machine-controller-manager substitutes
// a token of its own per machine.
func BuildInput(ctx context.Context, svc *bashiblecontext.Service, resolved derived_status.ResolvedNodeGroup, provider cloudprovider.Registration, token string) (bootstrap.Input, error) {
	// Helm held this gate as `clusterUUID | required`: with an empty UUID rpp-get
	// asks the packages proxy for a prefix-less path, gets a 404, and the node
	// hangs for the whole bootstrap timeout instead of failing loudly.
	clusterUUID := svc.ReadGlobals(ctx).ClusterUUID
	if clusterUUID == "" {
		return bootstrap.Input{}, fmt.Errorf("build bootstrap input for NodeGroup %s: cluster UUID is empty", resolved.Name)
	}

	// The same gate for the same reason: ReadKubernetesCA returns "" on any failed
	// read, and an empty ca.crt yields a valid-looking Secret whose node cannot verify
	// the apiserver. The discover_kubernetes_ca hook returned that read error too.
	kubernetesCA := svc.ReadKubernetesCA()
	if kubernetesCA == "" {
		return bootstrap.Input{}, fmt.Errorf("build bootstrap input for NodeGroup %s: kubernetes CA is empty", resolved.Name)
	}

	endpoints, err := svc.ReadEndpoints(ctx)
	if err != nil {
		return bootstrap.Input{}, fmt.Errorf("read kube-apiserver endpoints: %w", err)
	}

	files, err := bootstrap.LoadFiles(ctx, svc.Client)
	if err != nil {
		return bootstrap.Input{}, err
	}

	files, err = providerBootstrapFiles(ctx, svc, provider, files)
	if err != nil {
		return bootstrap.Input{}, err
	}

	images, err := readImages(ctx, svc.Client)
	if err != nil {
		return bootstrap.Input{}, err
	}

	minget, err := bootstrap.EncodeMinget(files.Binary("minget"))
	if err != nil {
		return bootstrap.Input{}, err
	}

	return bootstrap.Input{
		NodeGroup:              resolved.ToMap(),
		APIServerEndpoints:     endpoints.APIServerEndpoints,
		ClusterMasterEndpoints: endpoints.ClusterMasterEndpoints,
		ClusterUUID:            clusterUUID,
		Images:                 images,
		PackagesProxy:          map[string]any{"token": svc.ReadPackagesProxyToken(ctx)},
		MingetB64:              minget,
		Provider:               provider.Type,
		KubernetesCA:           kubernetesCA,
		BootstrapToken:         token,
		SSHPublicKey:           provider.SSHPublicKey,
		CloudConfigMounts:      provider.CloudConfigMounts,
		Files:                  files,
	}, nil
}

func providerBootstrapFiles(
	ctx context.Context,
	svc *bashiblecontext.Service,
	provider cloudprovider.Registration,
	files *bootstrap.Files,
) (*bootstrap.Files, error) {
	if provider.Type == "" {
		return files, nil
	}

	reader := svc.Reader
	if reader == nil {
		reader = svc.Client
	}

	if provider.Snapshot != nil && provider.Snapshot.Provider != nil {
		bashible := provider.Snapshot.Provider.Spec.Machines.Bashible
		if bashible != nil && bashible.SecretRef != nil {
			ref := bashible.SecretRef

			secret, err := (cloudprovider.SecretReader{Reader: reader}).GetProviderSecret(
				ctx, provider.Snapshot.Provider.Name, ref.Namespace, ref.Name)
			if err != nil {
				return nil, fmt.Errorf("read bootstrap networks for provider %s: %w", provider.Type, err)
			}

			return files.WithProviderBootstrapNetworks(
				provider.Type, string(secret.Data[infrav1alpha1.SecretKeyBootstrapNetworks])), nil
		}
	}

	secrets := &corev1.SecretList{}
	if err := reader.List(ctx, secrets,
		client.InNamespace(nodecommon.KubeSystemNamespace),
		client.MatchingLabels{
			"cloud-provider.deckhouse.io/bashible": "bootstrap",
			"cloud-provider.deckhouse.io/name":     provider.Type,
		}); err != nil {
		return nil, fmt.Errorf("list legacy bootstrap Secrets for provider %s: %w", provider.Type, err)
	}

	if len(secrets.Items) > 1 {
		return nil, fmt.Errorf("duplicate bootstrap Secrets for provider %s in %s: %d matches",
			provider.Type, nodecommon.KubeSystemNamespace, len(secrets.Items))
	}

	if len(secrets.Items) == 0 {
		return files, nil
	}

	return files.WithProviderBootstrapNetworks(
		provider.Type, string(secrets.Items[0].Data[infrav1alpha1.SecretKeyBootstrapNetworks])), nil
}

func readImages(ctx context.Context, r client.Reader) (map[string]any, error) {
	cm := &corev1.ConfigMap{}
	key := types.NamespacedName{Namespace: nodecommon.MachineNamespace, Name: bootstrap.ImagesDigestsConfigMapName}
	if err := r.Get(ctx, key, cm); err != nil {
		return nil, fmt.Errorf("read image digests %s: %w", key, err)
	}

	raw, ok := cm.Data[imagesDigestsKey]
	if !ok {
		return nil, fmt.Errorf("configmap %s has no %q key", key, imagesDigestsKey)
	}
	var images map[string]any
	if err := json.Unmarshal([]byte(raw), &images); err != nil {
		return nil, fmt.Errorf("parse %s of %s: %w", imagesDigestsKey, key, err)
	}
	return images, nil
}

// capiSecretNames returns every name a CAPI bootstrap Secret of this group must
// exist under: the per-zone name new MachineDeployments are given, plus the name
// each existing one already carries. The two differ on clusters migrated from the
// checksum-named Secret — a MachineDeployment keeps its dataSecretName forever,
// because changing a spec.template field replaces every node of the group.
func (r *Reconciler) capiSecretNames(ctx context.Context, ng *deckhousev1.NodeGroup, zones []string, clusterUUID string) ([]string, error) {
	names := make(map[string]struct{}, len(zones))
	for _, zone := range zones {
		// The name capi gives the Secret of a new MachineDeployment.
		names[ngcommon.MachineDeploymentSuffix(ng.Name, clusterUUID, zone)] = struct{}{}
	}

	mds := &unstructured.UnstructuredList{}
	mds.SetGroupVersionKind(schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "MachineDeploymentList"})
	if err := r.Client.List(ctx, mds,
		client.InNamespace(nodecommon.MachineNamespace),
		client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name},
	); err != nil {
		return nil, fmt.Errorf("list CAPI MachineDeployments of NodeGroup %s: %w", ng.Name, err)
	}
	for i := range mds.Items {
		md := &mds.Items[i]
		name, _, err := unstructured.NestedString(md.Object, "spec", "template", "spec", "bootstrap", "dataSecretName")
		if err != nil {
			return nil, fmt.Errorf("read dataSecretName of MachineDeployment %s: %w", md.GetName(), err)
		}
		if name != "" {
			names[name] = struct{}{}
		}
	}

	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	return out, nil
}
