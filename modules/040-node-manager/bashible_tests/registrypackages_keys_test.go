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

package bashible_tests

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/deckhouse/deckhouse/testing/library"
)

// A registrypackage image name doubles as the digest map key its consumers use
// to look the package digest up. A missed key does not break the build: index
// yields an empty string, producing bb-package-install "kubelet:", which only
// fails at node bootstrap.
func TestRegistrypackageDigestKeysExist(t *testing.T) {
	digests, ok := library.DefaultImagesDigests["registrypackages"].(map[string]interface{})
	if !ok {
		t.Fatal("library.DefaultImagesDigests has no registrypackages section")
	}

	// crictl has always been named by minor, so its keys describe the Kubernetes
	// versions for which kubelet and kubectl images must exist.
	crictlKey := regexp.MustCompile(`^crictl(\d{3})$`)
	var minors []string
	for key := range digests {
		if m := crictlKey.FindStringSubmatch(key); m != nil {
			minors = append(minors, m[1])
		}
	}
	if len(minors) == 0 {
		t.Fatal("no crictl<minor> key found: the minor reference is broken")
	}

	// library.DefaultImagesDigests is generated with WERF_ENV=FE, where both containerd
	// majors and the separate integrity variant are built.
	required := []string{"containerd1", "containerd2", "containerdIntegrity2", "containerdSysext2"}
	for _, minor := range minors {
		required = append(required,
			fmt.Sprintf("kubelet%s", minor),
			fmt.Sprintf("kubectl%s", minor),
			fmt.Sprintf("kubeletSysext%s", minor),
		)
	}

	for _, key := range required {
		if _, found := digests[key]; !found {
			t.Errorf("registrypackages.%s is missing from the digest map: its consumer would get an empty digest", key)
		}
	}
}

// Checks that no bashible step still pins a key with a patch version in the
// image name: such names change on every patch bump.
func TestBashibleStepsDoNotPinPatchVersions(t *testing.T) {
	chdirToRepositoryRoot(t)
	root := filepath.Join("candi", "bashible")
	bad := regexp.MustCompile(`\b(kubelet|kubectl|kubeletSysext)\d{4,5}\b|\bcontainerd(Integrity|Sysext)?\d{2,}\b`)

	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".tpl") {
			return err
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for i, line := range strings.Split(string(body), "\n") {
			if m := bad.FindString(line); m != "" {
				t.Errorf("%s:%d: key %q pins a patch version; use the minor/major-only image name",
					path, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
}
