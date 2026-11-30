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

package hooks

import (
	"context"
	"fmt"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/pwgen"
)

const (
	sharedDexAuthenticatorNamespace = "d8-user-authn"

	sharedDexAuthenticatorSecretLength = 32
	// sharedDexAuthenticatorDecisionKeyLength is the length of the key the proxy signs the
	// decisions of its access checks with: 64 letters and digits, more than the 256 bits of the
	// HMAC-SHA256 it is the key of.
	sharedDexAuthenticatorDecisionKeyLength = 64
)

// sharedDexAuthenticatorInstances are the names of the instances: the one of the DexAuthenticator
// objects of the d8-* namespaces and the one of all the others.
var sharedDexAuthenticatorInstances = []string{"dex-authenticator-system", "dex-authenticator"}

// instanceSecret is a secret of each instance the module renders into a Secret of its own and the
// hook keeps across restarts.
type instanceSecret struct {
	// snapshot names the snapshot of the Secrets.
	snapshot string
	// suffix makes the name of the Secret of an instance: <instance>-<suffix>.
	suffix string
	// key is the key of the value in the data of the Secret.
	key string
	// path holds the value of each instance, by the name of the instance.
	path   string
	length int
}

var instanceSecrets = []instanceSecret{
	{
		// The Redis of the replicas of an instance talk to each other with the password.
		snapshot: "redis_passwords", suffix: "redis", key: "password",
		path:   "userAuthn.internal.sharedDexAuthenticator.redisPasswords",
		length: sharedDexAuthenticatorSecretLength,
	},
	{
		// The proxy signs the decisions of its access checks it shares through Redis with the key, so
		// that whoever can write to Redis cannot let a user in. The key is not the Redis password.
		snapshot: "decision_keys", suffix: "decisions", key: "key",
		path:   "userAuthn.internal.sharedDexAuthenticator.decisionKeys",
		length: sharedDexAuthenticatorDecisionKeyLength,
	},
}

// storedSecret is a Secret of an instance with its value.
type storedSecret struct {
	Name  string
	Value string
}

func secretFilter(key string) go_hook.FilterFunc {
	return func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
		secret := &v1.Secret{}
		if err := sdk.FromUnstructured(obj, secret); err != nil {
			return nil, fmt.Errorf("convert the secret: %w", err)
		}

		return storedSecret{Name: secret.Name, Value: string(secret.Data[key])}, nil
	}
}

func instanceSecretBindings() []go_hook.KubernetesConfig {
	bindings := make([]go_hook.KubernetesConfig, 0, len(instanceSecrets))
	for _, s := range instanceSecrets {
		bindings = append(bindings, go_hook.KubernetesConfig{
			Name:       s.snapshot,
			ApiVersion: "v1",
			Kind:       "Secret",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{MatchNames: []string{sharedDexAuthenticatorNamespace}},
			},
			NameSelector: &types.NameSelector{MatchNames: s.names()},
			FilterFunc:   secretFilter(s.key),
		})
	}

	return bindings
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{Kubernetes: instanceSecretBindings()}, sharedDexAuthenticator)

func (s instanceSecret) names() []string {
	names := make([]string, 0, len(sharedDexAuthenticatorInstances))
	for _, instance := range sharedDexAuthenticatorInstances {
		names = append(names, s.name(instance))
	}

	return names
}

func (s instanceSecret) name(instance string) string {
	return instance + "-" + s.suffix
}

// sharedDexAuthenticator keeps the secrets of each shared dex-authenticator instance across
// restarts: it reads each back from the Secret the module renders and generates a new one only
// when there is none.
func sharedDexAuthenticator(_ context.Context, input *go_hook.HookInput) error {
	for _, s := range instanceSecrets {
		stored := map[string]string{}
		for secret, err := range sdkobjectpatch.SnapshotIter[storedSecret](input.Snapshots.Get(s.snapshot)) {
			if err != nil {
				return fmt.Errorf("unmarshal the '%s' snapshot: %w", s.snapshot, err)
			}
			stored[secret.Name] = secret.Value
		}

		// The whole map is set at once: the values have no map to add a key to before the first run.
		values := make(map[string]string, len(sharedDexAuthenticatorInstances))
		current := input.Values.Get(s.path).Map()
		for _, instance := range sharedDexAuthenticatorInstances {
			value := current[instance].String()
			if value == "" {
				value = stored[s.name(instance)]
			}
			if value == "" {
				value = pwgen.AlphaNum(s.length)
			}
			values[instance] = value
		}
		input.Values.Set(s.path, values)
	}

	return nil
}
