/*
Copyright 2021 Flant JSC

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

package hooks

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/tidwall/gjson"

	"github.com/deckhouse/deckhouse/go_lib/encoding"
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
}, kubeconfigNamesHandler)

// kubeconfigPublishAPIClientID is the client_id of the OAuth2Client that
// covers the publishAPI kubeconfig entry. Mirrored verbatim in
// `templates/dex/kubeconfig-oauth2clients.yaml`,
// `templates/dex/kubernetes-dex-client-configuration.yaml` and the trustedPeers
// list in `templates/dex/kubernetes-oauth2client.yaml`. Keep them in sync.
const kubeconfigPublishAPIClientID = "kubeconfig-publish-api"

var retiredKubeconfigSlug = regexp.MustCompile(`^generator(-[0-9]+)?$`)

// Keep in sync with the user_authn_kubeconfig_client_id Helm helper.
func kubeconfigClientID(id string) string {
	s := strings.ReplaceAll(id, "@", "-at-")
	s = strings.ReplaceAll(s, ":", "-")
	if retiredKubeconfigSlug.MatchString(s) {
		return "console-kubeconfig-" + s
	}
	return "kubeconfig-" + s
}

func kubeconfigNamesHandler(_ context.Context, input *go_hook.HookInput) error {
	const (
		kubeconfigsPath             = "userAuthn.kubeconfigGenerator"
		clientEncodedNamesPath      = "userAuthn.internal.kubeconfigClientEncodedNames"
		publishAPIEncodedNamePath   = "userAuthn.internal.kubeconfigPublishAPIEncodedName"
		publishAPIEnabledPath       = "userAuthn.internal.publishAPI.enabled"
		publishAPIAddKubeconfigPath = "userAuthn.internal.publishAPI.addKubeconfigGeneratorEntry"
	)

	kubeconfigs := input.ConfigValues.Get(kubeconfigsPath).Array()
	clientEncodedNames := make([]string, 0, len(kubeconfigs))
	clientIDs := make([]string, 0, len(kubeconfigs))

	for _, entry := range kubeconfigs {
		id := entry.Get("id").String()
		clientID := kubeconfigClientID(id)
		clientIDs = append(clientIDs, clientID)
		clientEncodedNames = append(clientEncodedNames, encoding.ToFnvLikeDex(clientID))
	}

	if err := validateKubeconfigClientIDs(kubeconfigs, clientIDs); err != nil {
		return err
	}

	if !input.ConfigValues.Exists(kubeconfigsPath) {
		input.Values.Remove(clientEncodedNamesPath)
	} else {
		input.Values.Set(clientEncodedNamesPath, clientEncodedNames)
	}

	if input.Values.Get(publishAPIEnabledPath).Bool() && input.Values.Get(publishAPIAddKubeconfigPath).Bool() {
		input.Values.Set(publishAPIEncodedNamePath, encoding.ToFnvLikeDex(kubeconfigPublishAPIClientID))
	} else {
		input.Values.Remove(publishAPIEncodedNamePath)
	}

	return nil
}

func validateKubeconfigClientIDs(kubeconfigs []gjson.Result, clientIDs []string) error {
	seen := make(map[string]int, len(clientIDs))
	for i, clientID := range clientIDs {
		if clientID == kubeconfigPublishAPIClientID {
			return fmt.Errorf("userAuthn.kubeconfigGenerator[%d].id=%q produces reserved client_id %q", i, kubeconfigs[i].Get("id").String(), clientID)
		}
		if prev, ok := seen[clientID]; ok {
			return fmt.Errorf(
				"userAuthn.kubeconfigGenerator[%d].id=%q and [%d].id=%q slugify to the same client_id %q; "+
					"ids must produce distinct client_ids after replacing '@'→'-at-' and ':'→'-'",
				prev, kubeconfigs[prev].Get("id").String(),
				i, kubeconfigs[i].Get("id").String(),
				clientID)
		}
		seen[clientID] = i
	}
	return nil
}
