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

package core

import (
	"context"
	"time"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/pkg/errors"
	certificatesv1 "k8s.io/api/certificates/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/hooks/tls_certificate"
	"github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/internal/kubeconfig"
)

const (
	clusterAPINamespace         = "d8-cloud-instance-manager"
	clusterAPIStaticClusterName = "static"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 100},
	Queue:        "/modules/node-manager",
	Kubernetes:   []go_hook.KubernetesConfig{infraProviderBinding()},
	Schedule: []go_hook.ScheduleConfig{
		{
			Name:    "capi_kubeconfig_secret",
			Crontab: "0 1 * * *",
		},
	},
}, dependency.WithExternalDependencies(handleCreateCAPIStaticKubeconfig))

func handleCreateCAPIStaticKubeconfig(ctx context.Context, input *go_hook.HookInput, dc dependency.Container) error {
	provider, err := readInfraProvider(input)
	if err != nil {
		return err
	}

	for _, cluster := range capiKubeconfigRequests(input, provider) {
		if err := generateKubeconfigSecret(input, dc, cluster); err != nil {
			return err
		}
	}

	return nil
}

func capiKubeconfigRequests(input *go_hook.HookInput, provider *v1alpha1.InfraProvider) []string {
	requests := []string{}
	state := infraProviderState(provider)
	capiEnabled := input.Values.Get("nodeManager.internal.capiControllerManagerEnabled")

	capiClusterName := input.Values.Get("nodeManager.internal.cloudProvider.capiClusterName").String()
	if state != infraProviderUnknown && state != infraProviderRejected &&
		capiEnabled.Exists() && capiEnabled.Bool() && capiClusterName != "" {
		requests = append(requests, capiClusterName)
	}

	capsEnabled := input.Values.Get("nodeManager.internal.capsControllerManagerEnabled")
	if capsEnabled.Exists() && capsEnabled.Bool() {
		requests = append(requests, clusterAPIStaticClusterName)
	}

	return requests
}

func generateKubeconfigSecret(input *go_hook.HookInput, dc dependency.Container, cluster string) error {
	restConfig, err := dc.GetClientConfig()
	if err != nil {
		return errors.Wrap(err, "failed to get kubeconfig")
	}

	certExirationSeconds := int32((180 * 24 * time.Hour).Seconds())

	cert, err := tls_certificate.IssueCertificate(input, dc, tls_certificate.OrderCertificateRequest{
		CommonName: "capi-controller-manager",
		Groups: []string{
			"d8:node-manager:capi-controller-manager:manager-role",
		},
		Usages: []certificatesv1.KeyUsage{
			certificatesv1.UsageClientAuth,
		},
		ExpirationSeconds: &certExirationSeconds,
	})
	if err != nil {
		return errors.Wrap(err, "failed to issue certificate")
	}

	config, err := kubeconfig.New(cluster, restConfig.Host, restConfig.CAData, []byte(cert.Key), []byte(cert.Certificate))
	if err != nil {
		return errors.Wrap(err, "failed to generate a kubeconfig")
	}

	configYAML, err := clientcmd.Write(*config)
	if err != nil {
		return errors.Wrap(err, "failed to serialize kubeconfig to yaml")
	}

	secret := kubeconfig.GenerateSecret(cluster, clusterAPINamespace, configYAML)

	secretUnstructured, err := runtime.DefaultUnstructuredConverter.ToUnstructured(secret)
	if err != nil {
		return errors.Wrap(err, "failed to convert secret to unstructured")
	}

	input.PatchCollector.CreateOrUpdate(secretUnstructured)

	return nil
}
