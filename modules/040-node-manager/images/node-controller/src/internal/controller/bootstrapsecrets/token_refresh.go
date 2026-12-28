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
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/bootstrap"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
)

func bootstrapGateEngine(ng *deckhousev1.NodeGroup, provider cloudprovider.Registration) string {
	engine := strings.ToLower(ng.Status.Engine)
	if engine == cloudprovider.EngineCAPI || engine == cloudprovider.EngineMCM {
		return engine
	}

	if provider.HasCAPI() {
		return cloudprovider.EngineCAPI
	}

	if provider.MachineClassKind != "" {
		return cloudprovider.EngineMCM
	}

	return ""
}

func (r *Reconciler) refreshExistingTokens(ctx context.Context, ngName, token string) error {
	names, err := r.existingBootstrapSecretNames(ctx, ngName)
	if err != nil {
		return err
	}

	var errs []error

	for name := range names {
		secret := &corev1.Secret{}
		if err := r.apiReader.Get(ctx, types.NamespacedName{Namespace: nodecommon.MachineNamespace, Name: name}, secret); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}

			errs = append(errs, fmt.Errorf("get bootstrap Secret %s: %w", name, err))

			continue
		}

		changed := false

		for _, key := range []string{"value", "cloud-config", "bootstrap.sh"} {
			payload, ok := secret.Data[key]
			if !ok {
				continue
			}

			updated, keyChanged := bootstrap.RenewBootstrapToken(payload, token)
			if keyChanged {
				secret.Data[key] = updated
				changed = true
			}
		}

		if !changed {
			continue
		}

		if err := r.Client.Update(ctx, secret); err != nil {
			errs = append(errs, fmt.Errorf("renew token in bootstrap Secret %s: %w", name, err))
		}
	}

	return errors.Join(errs...)
}

func (r *Reconciler) existingBootstrapSecretNames(ctx context.Context, ngName string) (map[string]struct{}, error) {
	names := map[string]struct{}{manualSecretPrefix + ngName: {}}
	secrets := &metav1.PartialObjectMetadataList{}
	secrets.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("SecretList"))

	if err := r.apiReader.List(ctx, secrets, client.InNamespace(nodecommon.MachineNamespace),
		client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ngName}); err != nil {
		return nil, fmt.Errorf("list existing bootstrap Secrets: %w", err)
	}

	for i := range secrets.Items {
		names[secrets.Items[i].Name] = struct{}{}
	}

	deployments := &unstructured.UnstructuredList{}
	deployments.SetGroupVersionKind(schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "MachineDeploymentList"})

	if err := r.apiReader.List(ctx, deployments, client.InNamespace(nodecommon.MachineNamespace),
		client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ngName}); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return names, nil
		}

		return nil, fmt.Errorf("list MachineDeployments for bootstrap token renewal: %w", err)
	}

	for i := range deployments.Items {
		name, _, err := unstructured.NestedString(deployments.Items[i].Object,
			"spec", "template", "spec", "bootstrap", "dataSecretName")
		if err != nil {
			return nil, fmt.Errorf("read bootstrap Secret name from MachineDeployment %s: %w", deployments.Items[i].GetName(), err)
		}

		if name != "" {
			names[name] = struct{}{}
		}
	}

	return names, nil
}
