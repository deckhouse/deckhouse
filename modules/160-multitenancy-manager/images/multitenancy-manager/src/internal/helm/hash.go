/*
Copyright 2024 Flant JSC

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

package helm

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"hash"
	"maps"
	"slices"
)

// hashString hashes natively rendered manifests for release change detection. The manifests already
// encode the project name and resolved parameters, so the string alone is a sufficient release key.
func hashString(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// postRendererRevision names what the post-renderer adds to the render of a Helm text, and goes into
// the release hash of the text. That hash decides whether a release is up to date, and it is taken
// over the chart and the values only: a release applied before the post-renderer began to add
// something would go on lacking it for as long as the text and the values stay as they are. Change it
// whenever the post-renderer changes what it writes into a Helm render.
//
// Revisions: "template-labels" (1.78.0); "unmanaged-main-namespace" (1.78.5), where an unmanaged main
// namespace stays in the release as the template renders it on an upgrade too: a release that an
// upgrade of 1.78.4 or older left with the bare namespace gets it back.
const postRendererRevision = "unmanaged-main-namespace"

// helmTextHash is the release hash of a Helm text: its chart, its values and postRendererRevision.
func helmTextHash(templates map[string][]byte, values map[string]any) string {
	return helmTextHashAt(templates, values, postRendererRevision)
}

// helmTextHashAt is the release hash of a Helm text at a revision of the post-renderer.
func helmTextHashAt(templates map[string][]byte, values map[string]any, revision string) string {
	hashed := make(map[string]any, len(values)+1)
	maps.Copy(hashed, values)
	hashed["postRendererRevision"] = revision
	return hashMD5(templates, hashed)
}

func hashMD5(templates map[string][]byte, values map[string]any) string {
	tmp := make(map[string]any, len(templates))
	for k, v := range templates {
		tmp[k] = v
	}
	sum := make(map[string]any)
	maps.Copy(sum, tmp)
	for k, v := range values {
		sum[k] = v
	}
	hash := md5.New()
	hashObject(sum, &hash)
	return hex.EncodeToString(hash.Sum(nil))
}

func hashObject(sum map[string]any, hash *hash.Hash) {
	keys := sortedKeys(sum)
	for _, key := range keys {
		v := sum[key]
		escapeKey(key, hash)
		switch o := v.(type) {
		case map[string]any:
			hashObject(o, hash)
		case []any:
			hashArray(o, hash)
		default:
			escapeValue(o, hash)
		}
	}
}

func hashArray(array []any, hash *hash.Hash) {
	for _, v := range array {
		switch o := v.(type) {
		case map[string]any:
			hashObject(o, hash)
		case []any:
			hashArray(o, hash)
		default:
			escapeValue(o, hash)
		}
	}
}

func escapeKey(key string, writer *hash.Hash) {
	(*writer).Write([]byte(key))
}

func escapeValue(value any, writer *hash.Hash) {
	fmt.Fprintf(*writer, `%T`, value)
	fmt.Fprintf(*writer, "%v", value)
}

func sortedKeys(sum map[string]any) []string {
	keys := make([]string, 0, len(sum))
	for k := range sum {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
