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

package hooks

import (
	"context"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const publishAPISnapshot = "publishAPIConfig"

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Kubernetes: []go_hook.KubernetesConfig{{
		Name:         publishAPISnapshot,
		ApiVersion:   "v1",
		Kind:         "Secret",
		NameSelector: &types.NameSelector{MatchNames: []string{"d8-publish-api-config"}},
		NamespaceSelector: &types.NamespaceSelector{
			NameSelector: &types.NameSelector{MatchNames: []string{"kube-system"}},
		},
		FilterFunc: filterPublishAPIEndpoint,
	}},
}, discoverPublishAPIEndpoint)

type publishAPIEndpoint struct {
	Host        string `json:"host"`
	ExternalURL string `json:"externalURL"`
}

func filterPublishAPIEndpoint(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var secret corev1.Secret
	if err := sdk.FromUnstructured(obj, &secret); err != nil {
		return nil, err
	}

	return publishAPIEndpoint{
		Host:        string(secret.Data["host"]),
		ExternalURL: string(secret.Data["externalURL"]),
	}, nil
}

func discoverPublishAPIEndpoint(_ context.Context, input *go_hook.HookInput) error {
	const path = "global.discovery.publishAPI"

	var endpoint publishAPIEndpoint
	if snaps := input.Snapshots.Get(publishAPISnapshot); len(snaps) > 0 {
		if err := snaps[0].UnmarshalTo(&endpoint); err != nil {
			return err
		}
	}

	if endpoint.Host == "" || endpoint.ExternalURL == "" {
		input.Values.Remove(path)
		return nil
	}

	input.Values.Set(path, endpoint)

	return nil
}
