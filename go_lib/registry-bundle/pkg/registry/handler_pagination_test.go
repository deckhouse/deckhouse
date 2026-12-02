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

package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/deckhouse/deckhouse/go_lib/registry-bundle/pkg/errs"
	"github.com/deckhouse/deckhouse/go_lib/registry-bundle/pkg/registry/mocks"
)

// More than the default page size of go-containerregistry (1000).
const manyItems = 2500

func sortedNames(prefix string, count int) []string {
	names := make([]string, 0, count)
	for i := range count {
		names = append(names, fmt.Sprintf("%s%05d", prefix, i))
	}
	slices.Sort(names)
	return names
}

func afterLast(items []string, last string) []string {
	if last == "" {
		return items
	}
	i, found := slices.BinarySearch(items, last)
	if found {
		i++
	}
	return items[i:]
}

func paginatedRegistry(repos []string, tags map[string][]string) *mocks.MockRegistry {
	reg := mocks.NopRegistry()
	reg.SortedReposFunc = func() []string { return repos }
	reg.SortedTagsFunc = func(_ context.Context, repo, last string) ([]string, error) {
		repoTags, ok := tags[repo]
		if !ok {
			return nil, errs.ErrUnknownRepository
		}
		return afterLast(repoTags, last), nil
	}
	return reg
}

// nextPage parses `Link: <url>; rel="next"`; it returns "" when there is no next page.
func nextPage(t *testing.T, header http.Header) string {
	t.Helper()

	link := header.Get("Link")
	if link == "" {
		return ""
	}

	end := strings.Index(link, ">")
	if !strings.HasPrefix(link, "<") || end < 0 || link[end:] != `>; rel="next"` {
		t.Fatalf("malformed Link header: %q", link)
	}
	return link[1:end]
}

// walkPages follows Link headers starting from first and returns the decoded pages.
func walkPages[T any](t *testing.T, h http.Handler, first string) []T {
	t.Helper()

	var pages []T
	for target := first; target != ""; {
		if len(pages) > manyItems {
			t.Fatalf("too many pages, last request %q", target)
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, body = %s", target, rec.Code, rec.Body.String())
		}

		var page T
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
		pages = append(pages, page)
		target = nextPage(t, rec.Header())
	}
	return pages
}

func firstMismatch(a, b []string) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

func TestHandleTagsPagination(t *testing.T) {
	const repo = "deckhouse/ee/install"

	tests := []struct {
		name      string
		tags      []string
		first     string
		wantPages int
	}{
		{
			name:      "small list",
			tags:      []string{"v1", "v2", "v3"},
			first:     "/v2/" + repo + "/tags/list?n=2",
			wantPages: 2,
		},
		{
			name:      "more than 1000 tags",
			tags:      sortedNames("v1.", manyItems),
			first:     "/v2/" + repo + "/tags/list?n=1000",
			wantPages: 3,
		},
		{
			name:      "count is a multiple of n",
			tags:      sortedNames("v1.", 2000),
			first:     "/v2/" + repo + "/tags/list?n=1000",
			wantPages: 2,
		},
		{
			name:      "n is larger than the list",
			tags:      []string{"v1", "v2"},
			first:     "/v2/" + repo + "/tags/list?n=10",
			wantPages: 1,
		},
		{
			name:      "no n",
			tags:      sortedNames("v1.", manyItems),
			first:     "/v2/" + repo + "/tags/list",
			wantPages: 1,
		},
		{
			name:      "starting from last",
			tags:      []string{"v1", "v2", "v3", "v4", "v5"},
			first:     "/v2/" + repo + "/tags/list?last=v1&n=2",
			wantPages: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler(paginatedRegistry(nil, map[string][]string{repo: tt.tags}))

			first, err := url.Parse(tt.first)
			if err != nil {
				t.Fatal(err)
			}
			want := afterLast(tt.tags, first.Query().Get("last"))

			pages := walkPages[listTags](t, h, tt.first)
			if len(pages) != tt.wantPages {
				t.Errorf("pages = %d, want %d", len(pages), tt.wantPages)
			}

			var got []string
			for _, page := range pages {
				if page.Name != repo {
					t.Errorf("name = %q, want %q", page.Name, repo)
				}
				got = append(got, page.Tags...)
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %d tags, want %d; first mismatch at %d", len(got), len(want), firstMismatch(got, want))
			}
		})
	}
}

func TestHandleTagsLinkHeader(t *testing.T) {
	h := newTestHandler(paginatedRegistry(nil, map[string][]string{"a/b": {"v1", "v2", "v3"}}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/a/b/tags/list?n=2", nil))

	want := `</v2/a/b/tags/list?last=v2&n=2>; rel="next"`
	if got := rec.Header().Get("Link"); got != want {
		t.Errorf("Link = %q, want %q", got, want)
	}
}

func TestHandleCatalogPagination(t *testing.T) {
	tests := []struct {
		name      string
		repos     []string
		first     string
		wantPages int
		// want is the whole listing, when it is not the repos after the first request's last.
		want []string
	}{
		{
			name:      "a root repository without a name",
			repos:     []string{"", "a", "b"},
			first:     "/v2/_catalog?n=1",
			wantPages: 2,
			want:      []string{"a", "b"},
		},
		{
			name:      "an empty last is the start",
			repos:     []string{"a", "b", "c"},
			first:     "/v2/_catalog?last=&n=2",
			wantPages: 2,
		},
		{
			name:      "small list",
			repos:     []string{"a", "b", "c"},
			first:     "/v2/_catalog?n=2",
			wantPages: 2,
		},
		{
			name:      "more than 1000 repos",
			repos:     sortedNames("deckhouse/modules/m", manyItems),
			first:     "/v2/_catalog?n=1000",
			wantPages: 3,
		},
		{
			name:      "count is a multiple of n",
			repos:     sortedNames("deckhouse/modules/m", 2000),
			first:     "/v2/_catalog?n=1000",
			wantPages: 2,
		},
		{
			name:      "no n",
			repos:     sortedNames("deckhouse/modules/m", manyItems),
			first:     "/v2/_catalog",
			wantPages: 1,
		},
		{
			name:      "starting from last",
			repos:     []string{"a", "b", "c", "d", "e"},
			first:     "/v2/_catalog?last=b&n=2",
			wantPages: 2,
		},
		{
			name:      "last is not a repo",
			repos:     []string{"a", "c", "e"},
			first:     "/v2/_catalog?last=b",
			wantPages: 1,
		},
		{
			name:      "last is after every repo",
			repos:     []string{"a", "b"},
			first:     "/v2/_catalog?last=z&n=1",
			wantPages: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler(paginatedRegistry(tt.repos, nil))

			first, err := url.Parse(tt.first)
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want == nil {
				want = afterLast(tt.repos, first.Query().Get("last"))
			}

			pages := walkPages[catalog](t, h, tt.first)
			if len(pages) != tt.wantPages {
				t.Errorf("pages = %d, want %d", len(pages), tt.wantPages)
			}

			var got []string
			for _, page := range pages {
				got = append(got, page.Repos...)
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %d repos, want %d; first mismatch at %d", len(got), len(want), firstMismatch(got, want))
			}
		})
	}
}

func TestHandleCatalogLinkHeader(t *testing.T) {
	h := newTestHandler(paginatedRegistry([]string{"a/b", "a/c", "a/d"}, nil))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/_catalog?n=2", nil))

	want := `</v2/_catalog?last=a%2Fc&n=2>; rel="next"`
	if got := rec.Header().Get("Link"); got != want {
		t.Errorf("Link = %q, want %q", got, want)
	}
}

// A root repository without a name is not listed, so no Link carries an empty last.
func TestHandleCatalogLinkHeaderSkipsARootWithoutAName(t *testing.T) {
	h := newTestHandler(paginatedRegistry([]string{"", "a", "b"}, nil))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v2/_catalog?n=1", nil))

	want := `</v2/_catalog?last=a&n=1>; rel="next"`
	if got := rec.Header().Get("Link"); got != want {
		t.Errorf("Link = %q, want %q", got, want)
	}
}

// The registry-syncer lists the bundle with go-containerregistry, which takes
// a page without a Link header for the last one.
func TestGoContainerRegistryListsAllPages(t *testing.T) {
	const repo = "deckhouse/ee/install"

	repos := sortedNames("deckhouse/modules/m", manyItems)
	tags := sortedNames("v1.", manyItems)

	srv := httptest.NewServer(newTestHandler(paginatedRegistry(repos, map[string][]string{repo: tags})))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")

	t.Run("tags", func(t *testing.T) {
		ref, err := name.NewRepository(host+"/"+repo, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}

		got, err := remote.List(ref)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tags) {
			t.Errorf("got %d tags, want %d; first mismatch at %d", len(got), len(tags), firstMismatch(got, tags))
		}
	})

	t.Run("catalog", func(t *testing.T) {
		reg, err := name.NewRegistry(host, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}

		got, err := remote.Catalog(context.Background(), reg)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, repos) {
			t.Errorf("got %d repos, want %d; first mismatch at %d", len(got), len(repos), firstMismatch(got, repos))
		}
	})

	// go-containerregistry follows a Link without noticing that it leads back to the same page.
	t.Run("catalog with a root repository without a name", func(t *testing.T) {
		srv := httptest.NewServer(newTestHandler(paginatedRegistry([]string{"", "a", "b"}, nil)))
		defer srv.Close()

		reg, err := name.NewRegistry(strings.TrimPrefix(srv.URL, "http://"), name.Insecure)
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		got, err := remote.Catalog(ctx, reg, remote.WithPageSize(1))
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"a", "b"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}
