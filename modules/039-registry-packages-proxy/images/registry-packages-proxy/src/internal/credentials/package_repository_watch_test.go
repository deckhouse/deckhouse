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

package credentials

import (
	"encoding/base64"
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/deckhouse/deckhouse/pkg/log"
)

func TestProcessPackageRepositoryEvent(t *testing.T) {
	w := NewWatcher(nil, nil, nil, 0, log.NewNop())

	repo := "registry.example.com/custom/modules"
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "PackageRepository",
			"metadata":   map[string]any{"name": "custom"},
			"spec": map[string]any{
				"registry": map[string]any{
					"repo":     repo,
					"scheme":   "HTTPS",
					"login":    "user",
					"password": "secret",
					"ca":       "-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----",
				},
			},
		},
	}

	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Added, Object: obj}); err != nil {
		t.Fatalf("process Added event: %v", err)
	}

	cfg, err := w.Get(repo)
	if err != nil {
		t.Fatalf("Get(%q) after Added: %v", repo, err)
	}
	wantAuth := base64.StdEncoding.EncodeToString([]byte("user:secret"))
	if cfg.Auth != wantAuth || cfg.Scheme != "HTTPS" || !cfg.SkipSignatureCheck {
		t.Fatalf("unexpected client config: %+v", cfg)
	}

	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Deleted, Object: obj}); err != nil {
		t.Fatalf("process Deleted event: %v", err)
	}

	if _, err := w.Get(repo); err == nil {
		t.Fatalf("expected Get(%q) to fail after Deleted", repo)
	}
}

func TestPackageRepositoryDoesNotClobberModuleSource(t *testing.T) {
	w := NewWatcher(nil, nil, nil, 0, log.NewNop())

	repo := "registry.example.com/shared/modules"
	wantMSAuth := base64.StdEncoding.EncodeToString([]byte("ms-user:ms-pass"))
	msDockerCfg := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`{"auths":{"registry.example.com":{"auth":%q}}}`, wantMSAuth)))
	msObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "ModuleSource",
			"metadata":   map[string]any{"name": "deckhouse"},
			"spec": map[string]any{
				"registry": map[string]any{
					"repo":      repo,
					"scheme":    "HTTPS",
					"dockerCfg": msDockerCfg,
				},
			},
		},
	}
	prObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "PackageRepository",
			"metadata":   map[string]any{"name": "deckhouse"},
			"spec": map[string]any{
				"registry": map[string]any{
					"repo":     repo,
					"scheme":   "HTTPS",
					"login":    "pr-user",
					"password": "pr-pass",
				},
			},
		},
	}

	if err := w.processModuleSourceEvent(watch.Event{Type: watch.Added, Object: msObj}); err != nil {
		t.Fatalf("process ModuleSource Added: %v", err)
	}
	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Added, Object: prObj}); err != nil {
		t.Fatalf("process PackageRepository Added: %v", err)
	}

	// ModuleSource credentials remain active while both objects exist.
	cfg, err := w.Get(repo)
	if err != nil {
		t.Fatalf("Get(%q) with both MS and PR: %v", repo, err)
	}
	if cfg.Auth != wantMSAuth {
		t.Fatalf("expected ModuleSource auth, got %q", cfg.Auth)
	}

	// Deleting the mirrored PackageRepository must not wipe the ModuleSource entry.
	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Deleted, Object: prObj}); err != nil {
		t.Fatalf("process PackageRepository Deleted: %v", err)
	}
	cfg, err = w.Get(repo)
	if err != nil {
		t.Fatalf("Get(%q) after PR Deleted: %v", repo, err)
	}
	if cfg.Auth != wantMSAuth {
		t.Fatalf("expected ModuleSource auth to survive PR deletion, got %q", cfg.Auth)
	}

	// Re-add PR and delete MS: falls back to PR credentials.
	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Added, Object: prObj}); err != nil {
		t.Fatalf("process PackageRepository re-Added: %v", err)
	}
	if err := w.processModuleSourceEvent(watch.Event{Type: watch.Deleted, Object: msObj}); err != nil {
		t.Fatalf("process ModuleSource Deleted: %v", err)
	}
	cfg, err = w.Get(repo)
	if err != nil {
		t.Fatalf("Get(%q) after MS Deleted: %v", repo, err)
	}
	wantPRAuth := base64.StdEncoding.EncodeToString([]byte("pr-user:pr-pass"))
	if cfg.Auth != wantPRAuth {
		t.Fatalf("expected fallback to PackageRepository auth %q, got %q", wantPRAuth, cfg.Auth)
	}
}

func TestPackageRepositoryRepoChangeWithdrawsOldRepo(t *testing.T) {
	w := NewWatcher(nil, nil, nil, 0, log.NewNop())

	makePR := func(repo string) *unstructured.Unstructured {
		return &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "deckhouse.io/v1alpha1",
				"kind":       "PackageRepository",
				"metadata":   map[string]any{"name": "custom"},
				"spec": map[string]any{
					"registry": map[string]any{
						"repo":     repo,
						"scheme":   "HTTPS",
						"login":    "user",
						"password": "secret",
					},
				},
			},
		}
	}

	repoA := "registry.example.com/team-a/modules"
	repoB := "registry.example.com/team-b/modules"

	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Added, Object: makePR(repoA)}); err != nil {
		t.Fatalf("Added A: %v", err)
	}
	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Modified, Object: makePR(repoB)}); err != nil {
		t.Fatalf("Modified A->B: %v", err)
	}

	if _, err := w.Get(repoA); err == nil {
		t.Fatalf("expected old repo %q to be withdrawn after Modified A->B", repoA)
	}
	if _, err := w.Get(repoB); err != nil {
		t.Fatalf("expected new repo %q to be present: %v", repoB, err)
	}

	if err := w.processPackageRepositoryEvent(watch.Event{Type: watch.Deleted, Object: makePR(repoB)}); err != nil {
		t.Fatalf("Deleted B: %v", err)
	}
	if _, err := w.Get(repoA); err == nil {
		t.Fatalf("expected old repo %q to remain absent after Deleted B", repoA)
	}
	if _, err := w.Get(repoB); err == nil {
		t.Fatalf("expected repo %q to be absent after Deleted B", repoB)
	}
}
