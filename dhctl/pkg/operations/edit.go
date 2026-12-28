// Copyright 2021 Flant JSC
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

package operations

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

// EditOptions bundles the values Edit/SecretEdit used to read from the
// dhctl/pkg/app globals: the editor binary, the scratch directory, and the
// sanity-check flag. Each is optional — empty fields fall back to the same
// defaults the globals carried (EDITOR env / "vi", os.TempDir, false).
type EditOptions struct {
	Editor            string
	TmpDir            string
	SanityCheck       bool
	ProviderBundleDir string
	// OnAbsent runs when the edited Secret does not exist, before SecretEdit
	// falls back to creating it. Returning an error refuses the edit — a
	// missing Secret is sometimes not an invitation to create one (see
	// RejectLegacyProviderEditOnMcFlow).
	OnAbsent func(ctx context.Context, kubeCl *client.KubernetesClient) error
}

// OnAbsentFor returns the guard for the Secret being edited, or nil when a
// missing Secret is genuinely fine to create.
func OnAbsentFor(secret string) func(ctx context.Context, kubeCl *client.KubernetesClient) error {
	if secret == config.LegacyProviderClusterConfigSecret {
		return RejectLegacyProviderEditOnMcFlow
	}
	return nil
}

// SecretLabelsFor returns the labels SecretEdit sets on the edited Secret.
// They must match the ones the Secret gets on bootstrap/converge.
func SecretLabelsFor(secret string) map[string]string {
	return map[string]string{"name": secret}
}

// RejectLegacyProviderEditOnMcFlow refuses to create the legacy
// d8-provider-cluster-configuration Secret on a cluster that is configured
// through the cloud-provider ModuleConfig: writing it would fork the provider
// configuration into two sources of truth.
func RejectLegacyProviderEditOnMcFlow(ctx context.Context, kubeCl *client.KubernetesClient) error {
	usesMC, err := config.ClusterUsesProviderModuleConfig(ctx, kubeCl)
	if err != nil {
		return err
	}
	if usesMC {
		return fmt.Errorf(
			"this cluster is configured via the cloud-provider ModuleConfig (mc-flow), not the legacy %q Secret; "+
				"edit the cloud-provider-<name> ModuleConfig, NodeGroups and instance classes instead",
			config.LegacyProviderClusterConfigSecret)
	}
	return nil
}

func Edit(ctx context.Context, data []byte, globalOptions *options.GlobalOptions, opts EditOptions) ([]byte, error) {
	schemaStore := config.NewSchemaStore(globalOptions)

	editor := opts.Editor
	if editor == "" {
		editor = os.Getenv("EDITOR")
		if editor == "" {
			editor = "vi"
		}
	}

	tmpFile, err := os.CreateTemp(opts.TmpDir, "dhctl-editor.*.yaml")
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("can't save cluster configuration: %s", err))
		return nil, err
	}

	err = os.WriteFile(tmpFile.Name(), data, 0o600)
	if err != nil {
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("can't write cluster configuration to the file %s: %s", tmpFile.Name(), err))
		return nil, err
	}

	cmd := exec.Command(editor, tmpFile.Name())
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err = cmd.Run()
	if err != nil {
		return nil, err
	}

	modifiedData, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		return nil, err
	}

	_, err = schemaStore.Validate(
		ctx,
		&modifiedData,
		config.ValidateOptionValidateExtensions(true),
		config.ValidateOptionProviderBundleDir(opts.ProviderBundleDir),
	)
	if err != nil {
		return nil, err
	}

	modifiedData, err = yaml.JSONToYAML(modifiedData)
	if err != nil {
		return nil, err
	}

	return modifiedData, nil
}
