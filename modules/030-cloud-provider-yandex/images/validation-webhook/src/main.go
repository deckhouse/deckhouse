// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"

	cpvaladmission "github.com/deckhouse/deckhouse/go_lib/cloud-provider/validation/admission"
	cpwebhook "github.com/deckhouse/deckhouse/go_lib/cloud-provider/webhook"
	ycicv1 "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/api/instanceclass/v1"
	ycicv1alpha1 "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/api/instanceclass/v1alpha1"
	ycmeta "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/meta"
	ycval "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/validation"

	"cloud-provider-yandex-validation-webhook/webhooks"
)

var (
	nodeGroupGVK    = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1", Kind: "NodeGroup"}
	moduleConfigGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleConfig"}
	// With Module v2 the Module holds the settings and the webhook configuration points here instead.
	moduleGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1beta1", Kind: "Module"}
)

// moduleV2Env is set by the module template from global.moduleV2Enabled.
const moduleV2Env = "DECKHOUSE_ENABLE_MODULE_V2"

func main() {
	serverConfig := cpwebhook.DefaultServerConfig()
	logConfig := cpwebhook.DefaultLogConfig()

	rootCmd := &cobra.Command{
		Use:   "validation-webhook",
		Short: "Admission webhook for cloud-provider-yandex",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := cpwebhook.SetupLogger(logConfig); err != nil {
				return fmt.Errorf("setup logger: %w", err)
			}

			setupLog := ctrl.Log.WithName("setup")
			setupLog.Info(
				"starting validation webhook",
				"webhookPort", serverConfig.WebhookPort,
				"webhookCertDir", serverConfig.WebhookCertDir,
				"metricsBindAddress", serverConfig.MetricsBindAddress,
				"healthProbeBindAddress", serverConfig.HealthProbeBindAddress,
			)

			scheme := clientgoscheme.Scheme
			utilruntime.Must(clientgoscheme.AddToScheme(scheme))
			utilruntime.Must(cpwebhook.RegisterUnstructuredGVKs(
				scheme,
				nodeGroupGVK,
				moduleConfigGVK,
				moduleGVK,
				ycicv1.GroupVersionKind,
				ycicv1alpha1.GroupVersionKind,
			))

			cfg := ctrl.GetConfigOrDie()

			server, err := cpwebhook.NewServer(cfg, scheme, serverConfig)
			if err != nil {
				setupLog.Error(err, "failed to initialize webhook server")
				return fmt.Errorf("init webhook server: %w", err)
			}

			// With Module v2 the settings live in the Module, so it is reviewed instead of the ModuleConfig.
			useModuleV2 := os.Getenv(moduleV2Env) == "true"

			factory := ycval.NewAdmissionStateBuilderFactory(
				server.Client(),
				cpvaladmission.StateBuilderConfig{
					ModuleName:       ycmeta.ModuleName,
					NamespaceName:    ycmeta.Namespace,
					InstanceClassGVK: ycicv1.GroupVersionKind,
					UseModuleV2:      useModuleV2,
				},
			)

			moduleObjectGVK := moduleConfigGVK
			if useModuleV2 {
				moduleObjectGVK = moduleGVK
			}

			// Only the storage version is registered. The ValidatingWebhookConfiguration uses
			// matchPolicy: Equivalent, so the apiserver converts a v1alpha1 write to v1 and
			// delivers it to this path - one registration covers both served versions, and every
			// rule always sees the v1 representation (the only one carrying spec.etcdDiskSizeGB).
			registrars := []cpwebhook.Registrar{
				webhooks.NewCredentialSecretValidator(factory),
				webhooks.NewModuleValidator(factory, newWebhookObject(moduleObjectGVK)),
				webhooks.NewNodeGroupValidator(factory, newWebhookObject(nodeGroupGVK)),
				webhooks.NewYandexInstanceClassValidator(factory, newWebhookObject(ycicv1.GroupVersionKind)),
			}

			for _, registrar := range registrars {
				if err := server.Register(registrar); err != nil {
					setupLog.Error(err, "failed to register validation webhook")
					return fmt.Errorf("register validation webhook: %w", err)
				}
			}

			setupLog.Info("validation webhook server is starting")

			if err := server.Start(ctrl.SetupSignalHandler()); err != nil {
				setupLog.Error(err, "validation webhook server stopped with error")
				return fmt.Errorf("start webhook server: %w", err)
			}

			setupLog.Info("validation webhook server stopped")

			return nil
		},
	}

	cpwebhook.InitServerFlags(rootCmd.Flags(), &serverConfig)
	cpwebhook.InitLogFlags(rootCmd.Flags(), &logConfig)

	if err := rootCmd.Execute(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newWebhookObject(gvk schema.GroupVersionKind) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	return obj
}
