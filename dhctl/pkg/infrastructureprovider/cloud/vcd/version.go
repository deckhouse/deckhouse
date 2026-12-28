// Copyright 2025 Flant JSC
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

package vcd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/Masterminds/semver/v3"
	"github.com/vmware/go-vcloud-director/v3/govcd"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud/settings"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud/version"
)

func VersionContentProvider(ctx context.Context, s settings.ProviderSettings, metaConfig *config.MetaConfig) ([]byte, string, error) {
	if metaConfig.Operation == "bootstrap" {
		selected, found, err := config.TerraformVersionForMetaConfig(metaConfig)
		if err != nil {
			return nil, "", err
		}

		if found {
			return version.GetVersionContent(s, selected), selected, nil
		}
	}

	client, err := newVcdCloudClientFromMetaConfig(metaConfig)
	if err != nil {
		return nil, "", err
	}
	return versionContentProviderWithClient(ctx, client, s)
}

type cloudClient interface {
	GetVersion(ctx context.Context) (string, error)
}

type vcdCloudClient struct {
	client *govcd.VCDClient
}

func newVcdCloudClientFromMetaConfig(m *config.MetaConfig) (cloudClient, error) {
	if m.ClusterType != config.CloudClusterType || len(m.ProviderClusterConfig) == 0 {
		return nil, fmt.Errorf("current cluster type is not a cloud type")
	}
	if m.ProviderName != ProviderName {
		return nil, fmt.Errorf("current provider type is not VCD")
	}

	return newVcdCloudClient(m.ProviderClusterConfig)
}

func newVcdCloudClient(pcc map[string]json.RawMessage) (cloudClient, error) {
	raw, ok := pcc["provider"]
	if !ok {
		return nil, fmt.Errorf("unable to unmarshal provider configuration: provider key missing")
	}

	var providerConfiguration providerConfig
	if err := json.Unmarshal(raw, &providerConfiguration); err != nil {
		return nil, fmt.Errorf("unable to unmarshal provider configuration: %v", err)
	}

	vcdURL, err := url.ParseRequestURI(fmt.Sprintf("%s/api", providerConfiguration.Server))
	if err != nil {
		return nil, fmt.Errorf("unable to parse VCD provider url: %v", err)
	}

	vcdClient := govcd.NewVCDClient(*vcdURL, providerConfiguration.Insecure)
	vcdClient.Client.APIVCDMaxVersionIs("")
	vcdClient.Client.MaxRetryTimeout = 10 // seconds

	return &vcdCloudClient{client: vcdClient}, nil
}

func (v *vcdCloudClient) GetVersion(context.Context) (string, error) {
	apiVersion, err := v.client.Client.MaxSupportedVersion()
	if err != nil {
		return "", fmt.Errorf("unable to get VCD API version: %v", err)
	}
	return apiVersion, nil
}

func versionConstraintAction(ctx context.Context, apiVersion string, action func(legacy bool) error) error {
	ver, err := semver.NewVersion(apiVersion)
	if err != nil {
		return fmt.Errorf("failed to parse VCD API version '%s': %v", apiVersion, err)
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("VCD API version '%s'", apiVersion))

	const versionConstraintStr = "<37.2"

	versionConstraint, err := semver.NewConstraint(versionConstraintStr)
	if err != nil {
		return fmt.Errorf("failed to parse version constraint '%s': %v", versionConstraintStr, err)
	}

	if versionConstraint.Check(ver) {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Using legacy VCD version %s (%s). Using legacy mode (true)", ver, versionConstraintStr))
		return action(true)
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Using latest VCD version %s (%s)", ver, versionConstraintStr))
	return action(false)
}

func versionContentProviderWithClient(ctx context.Context, client cloudClient, s settings.ProviderSettings) ([]byte, string, error) {
	apiVersion, err := client.GetVersion(ctx)
	if err != nil {
		return nil, "", err
	}

	var content []byte
	var resultVersion string

	err = versionConstraintAction(ctx, apiVersion, func(legacy bool) error {
		versions := s.Versions()
		if len(versions) != 2 {
			return fmt.Errorf("expected 2 versions, got %d", len(versions))
		}

		ver := legacyVersion
		if !legacy {
			for _, v := range versions {
				if v != legacyVersion {
					ver = v
				}
			}
		}

		resultVersion = ver
		content = version.GetVersionContent(s, ver)
		return nil
	})

	if err != nil {
		return nil, "", err
	}

	return content, resultVersion, nil
}
