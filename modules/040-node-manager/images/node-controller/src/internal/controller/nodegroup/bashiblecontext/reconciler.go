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

package bashiblecontext

import (
	"context"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
)

type Reconciler struct {
	Client        client.Client
	Context       *Service
	DerivedStatus *derived_status.Service
}

func (r *Reconciler) Assemble(ctx context.Context) error {
	logger := log.FromContext(ctx)

	integrityEnabled, err := r.Context.readContainerdIntegrityEnabled(ctx)
	if err != nil {
		return err
	}

	prior, err := r.readPriorNodeGroups(ctx)
	if err != nil {
		return fmt.Errorf("read prior context Secret: %w", err)
	}
	publishedStatic := publishedStaticBlock(prior)
	var keptCIDRs []string

	ngList := &v1.NodeGroupList{}
	if err := r.Client.List(ctx, ngList); err != nil {
		return fmt.Errorf("list nodegroups: %w", err)
	}

	// Loaded once for the whole context, not once per NodeGroup: resolving inside the loop meant
	// one registration read per NodeGroup on every write of the Secret.
	pCatalog, err := cloudprovider.GetCatalog(ctx, r.Client)
	if err != nil {
		return err
	}

	nodeGroups := make([]map[string]interface{}, 0, len(ngList.Items))
	for i := range ngList.Items {
		ng := &ngList.Items[i]
		provider := pCatalog.ByNodeGroup(ng)

		resolved, errStr, err := r.DerivedStatus.ResolveNodeGroup(ctx, ng, provider)
		if err != nil {
			return fmt.Errorf("resolve NodeGroup %s: %w", ng.Name, err)
		}

		integrityForGenericOS := integrityEnabled && !v1.IsDeckhouseEngine(ng.Spec.SystemType)
		if errStr != "" {
			logger.Info("NodeGroup failed validation", "nodeGroup", ng.Name, "error", errStr)
			if p, ok := prior[ng.Name]; ok {
				if !integrityForGenericOS {
					delete(p, integritySetting)
				}
				nodeGroups = append(nodeGroups, withProviderType(p, provider))
			}
			continue
		}

		entry := resolved.ToMap()
		if integrityForGenericOS && resolved.CRIType == string(v1.CRITypeContainerdV2) {
			entry[integritySetting] = true
		}
		// Nodes match their own IP against internalNetworkCIDRs (candi/bashible/common-steps/all/
		// 000_discover_node_ip.sh.tpl:23), so a static group that lost them keeps the published
		// ones — only that block, the rest of the entry stays fresh — and the pass reports it.
		if publishedStatic != nil && ng.Spec.NodeType == v1.NodeTypeStatic && !hasInternalNetworkCIDRs(entry) {
			entry["static"] = publishedStatic
			keptCIDRs = append(keptCIDRs, ng.Name)
		}

		nodeGroups = append(nodeGroups, entry)
	}

	sort.Slice(nodeGroups, func(i, j int) bool {
		return nodeGroupName(nodeGroups[i]) < nodeGroupName(nodeGroups[j])
	})

	setNodeGroupInfo(nodeGroups)

	if err := r.Context.WriteSecret(ctx, nodeGroups, pCatalog); err != nil {
		return err
	}
	if len(keptCIDRs) > 0 {
		return fmt.Errorf("static-cluster-configuration no longer has internalNetworkCIDRs, "+
			"but the published context has %v: kept for NodeGroups %v instead of clearing them silently; "+
			"restore the field, or delete Secret %s/%s to republish without it",
			publishedStatic["internalNetworkCIDRs"], keptCIDRs, secretNamespace, secretName)
	}
	return nil
}

// withProviderType refreshes the provider of an entry carried over from the last published context:
// an entry written before the key existed names none, and would render without cloud steps.
func withProviderType(entry map[string]interface{}, provider cloudprovider.Registration) map[string]interface{} {
	if provider.IsStatic() {
		delete(entry, "cloudProviderType")
	} else {
		entry["cloudProviderType"] = provider.Type
	}
	return entry
}

// readPriorNodeGroups returns the entries of the currently published context, keyed by NodeGroup
// name. They stay raw parsed maps on purpose: the Secret may have been written by an older
// node-controller, and a shape this build does not model must survive the last-good fallback
// unchanged.
func (r *Reconciler) readPriorNodeGroups(ctx context.Context) (map[string]map[string]interface{}, error) {
	out := map[string]map[string]interface{}{}

	secret := &corev1.Secret{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: secretNamespace, Name: secretName}, secret); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	raw, ok := secret.Data[secretInputKey]
	if !ok {
		return out, nil
	}
	var parsed map[string]interface{}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return out, nil
	}
	ngs, ok := parsed["nodeGroups"].([]interface{})
	if !ok {
		return out, nil
	}
	for _, item := range ngs {
		nodeGroup, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if name := nodeGroupName(nodeGroup); name != "" {
			out[name] = nodeGroup
		}
	}
	return out, nil
}

func nodeGroupName(nodeGroup map[string]interface{}) string {
	name, _ := nodeGroup["name"].(string)
	return name
}
