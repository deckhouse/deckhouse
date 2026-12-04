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

package manifests

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/registry/models/bashible"
)

func compareDeployments(t *testing.T, depl1, depl2 *appsv1.Deployment) {
	depl1Yaml, err := yaml.Marshal(depl1)
	if err != nil {
		t.Errorf("deployment from struct unmarshal: %v", err)
	}
	depl2Yaml, err := yaml.Marshal(depl2)
	if err != nil {
		t.Errorf("deployment from yaml unmarshal: %v", err)
	}

	depl1Lines := strings.Split(string(depl1Yaml), "\n")
	depl2Lines := strings.Split(string(depl2Yaml), "\n")

	if len(depl1Lines) != len(depl2Lines) {
		t.Logf("depl1 lines: %d, depl2 lines: %d", len(depl1Lines), len(depl2Lines))
	}

	i := 0
	diff := 0

	builder := strings.Builder{}
	builder.WriteString("\n")
	for {
		l1 := ""
		l2 := ""

		if i < len(depl1Lines) {
			l1 = depl1Lines[i]
		}

		if i < len(depl2Lines) {
			l2 = depl2Lines[i]
		}

		mark := " "
		if l1 != l2 {
			mark = "!"
			diff++
		}

		builder.WriteString(fmt.Sprintf("%s %-70s %-35s\n", mark, l1, l2))

		i++
		if i >= len(depl1Lines) && i >= len(depl2Lines) {
			break
		}
	}

	if diff > 0 {
		t.Fatalf("%s", builder.String())
	}
}

func Test_struct_vs_unmarshal(t *testing.T) {
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
	}()

	err = os.WriteFile("/deckhouse/version", []byte("dev"), 0o666)
	if err != nil {
		panic(err)
	}

	defer func() {
		os.Remove("/deckhouse/version")
	}()

	params := DeckhouseDeploymentParams{
		Registry:   "registry.example.com/deckhouse:master",
		LogLevel:   "debug",
		Bundle:     "default",
		DeployTime: time.Now(),
	}

	depl1, err := DeckhouseDeployment(params)
	require.NoError(t, err)
	depl2, err := DeckhouseDeployment(params)
	require.NoError(t, err)

	compareDeployments(t, depl1, depl2)
}

func Test_DeployTime(t *testing.T) {
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
	}()

	err = os.WriteFile("/deckhouse/version", []byte("dev"), 0o666)
	if err != nil {
		panic(err)
	}

	defer func() {
		os.Remove("/deckhouse/version")
	}()

	paramsGet := func() DeckhouseDeploymentParams {
		return DeckhouseDeploymentParams{
			Registry: "registry.example.com/deckhouse:master",
			LogLevel: "debug",
			Bundle:   "default",
		}
	}

	t.Run("set non zero deploy time if DeployTime param does not pass", func(t *testing.T) {
		p := paramsGet()

		depl, err := DeckhouseDeployment(p)
		require.NoError(t, err)
		tm := GetDeckhouseDeployTime(depl)

		require.False(t, tm.IsZero())
	})

	t.Run("set same deploy time as DeployTime from param if it present", func(t *testing.T) {
		expectTime, _ := time.Parse(time.RFC822, "02 Jan 06 15:04 MST")

		p := paramsGet()
		p.DeployTime = expectTime

		depl, err := DeckhouseDeployment(p)
		require.NoError(t, err)
		tm := GetDeckhouseDeployTime(depl)

		require.False(t, tm.IsZero())
		require.Equal(t, tm.UnixNano(), expectTime.UnixNano())
	})
}

func Test_DoNotMutateDeployment(t *testing.T) {
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
	}()

	err = os.WriteFile("/deckhouse/version", []byte("dev"), 0o666)
	if err != nil {
		panic(err)
	}

	defer func() {
		os.Remove("/deckhouse/version")
	}()

	tc := []struct {
		name   string
		params DeckhouseDeploymentParams
	}{
		{
			name: "Kube Service",
			params: DeckhouseDeploymentParams{
				Registry:         "registry.example.com/deckhouse:master",
				LogLevel:         "debug",
				Bundle:           "default",
				KubeadmBootstrap: true,
			},
		},
		{
			name: "Master NodeSelector",
			params: DeckhouseDeploymentParams{
				Registry:           "registry.example.com/deckhouse:master",
				LogLevel:           "debug",
				Bundle:             "default",
				MasterNodeSelector: true,
			},
		},
		{
			name: "All in",
			params: DeckhouseDeploymentParams{
				Registry:           "registry.example.com/deckhouse:master",
				LogLevel:           "debug",
				Bundle:             "default",
				KubeadmBootstrap:   true,
				MasterNodeSelector: true,
			},
		},
		{
			name: "With time",
			params: DeckhouseDeploymentParams{
				Registry:           "registry.example.com/deckhouse:master",
				LogLevel:           "debug",
				Bundle:             "default",
				DeployTime:         time.Now(),
				KubeadmBootstrap:   true,
				MasterNodeSelector: true,
			},
		},
	}

	for _, c := range tc {
		t.Run(c.name, func(t *testing.T) {
			depl, err := DeckhouseDeployment(c.params)
			require.NoError(t, err)

			if c.params.DeployTime.IsZero() {
				c.params.DeployTime = time.Now()
			}

			newDepl, err := ParameterizeDeckhouseDeployment(depl, c.params)
			require.NoError(t, err)
			compareDeployments(t, depl, newDepl)
		})
	}
}

func TestDeckhouseDeploymentPodIP(t *testing.T) {
	t.Setenv("DHCTL_TEST", "yes")
	deployment, err := DeckhouseDeployment(DeckhouseDeploymentParams{
		Registry: "registry.example.com/deckhouse:main",
	})
	require.NoError(t, err)

	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "DECKHOUSE_POD_IP" {
			require.NotNil(t, env.ValueFrom)
			require.NotNil(t, env.ValueFrom.FieldRef)
			require.Equal(t, "status.podIP", env.ValueFrom.FieldRef.FieldPath)
			require.Empty(t, env.Value)
			return
		}
	}
	t.Fatal("DECKHOUSE_POD_IP is missing from the bootstrap deployment")
}

// Test_RegistryBashibleConfigSecretIsMarked: the node registry configuration the installer writes
// carries the mark of exactly the document it holds. Without it the registry module's switch gate
// reads an installation with no registry settings as a v1 `Direct` cluster and an installation from a
// bundle as a v1 `Local` one, and refuses them.
func Test_RegistryBashibleConfigSecretIsMarked(t *testing.T) {
	document := []byte("mode: Local\nproxyEndpoints:\n- ${discovered_node_ip}:5001\n")

	secret := RegistryBashibleConfigSecret(map[string][]byte{"config": document})

	require.Equal(t, bashible.InstallerMark(document), secret.Annotations[bashible.InstallerMarkAnnotation])
	require.True(t, bashible.WrittenByInstaller(secret.Annotations, secret.Data["config"]))
	require.Equal(t, "keep", secret.Annotations["helm.sh/resource-policy"],
		"the mark is added to the annotations the module's release relies on, not in place of them")
}
