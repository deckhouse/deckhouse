// Copyright 2024 Flant JSC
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

package input_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
)

func TestCombineYAMLs(t *testing.T) {
	tests := map[string]struct {
		in  []string
		out string
	}{
		"combine": {
			in: []string{
				`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
enum: [option1, option2]
---
`,
				`
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
description: |
  some text

  some new text
---
`,
				`


---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
spec:
  a: a
  b: b
---
`,
				``,
			},
			out: `apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
enum: [option1, option2]
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
description: |
  some text

  some new text
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
spec:
  a: a
  b: b
`,
		},
		"with ssh key": {
			in: []string{
				`---

---
---
key: |
  -----BEGIN RSA PRIVATE KEY-----
  ZGVja2hvdXNlLXRlc3QtcHJpdmF0ZS1rZXktbm90LWEtcmVhbC1zZWNyZXQtMDEyMzQ1Njc4OWFiY2RlZg==
  -----END RSA PRIVATE KEY-----
---
---
`,
				`---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
---
`,
			},
			out: `key: |
  -----BEGIN RSA PRIVATE KEY-----
  ZGVja2hvdXNlLXRlc3QtcHJpdmF0ZS1rZXktbm90LWEtcmVhbC1zZWNyZXQtMDEyMzQ1Njc4OWFiY2RlZg==
  -----END RSA PRIVATE KEY-----
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
`,
		},
		"empty with --- 1": {
			in: []string{`
---
---
---

---
---
---
---

---


---

`,
				``,
				``,
				`---
---
---`,
			},
			out: ``,
		},
		"empty with --- 2": {
			in: []string{`
---
---
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
---

---
---
---




---

`},
			out: `apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
`,
		},
		"adds \n": {
			in: []string{`apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig`},
			out: `apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
`},
		"comment-only fragments are dropped": {
			in: []string{`# a comment before the leading separator
# another comment
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: first
---
# a comment-only fragment between documents
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: second
`},
			out: `apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: first
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: second
`},
		"comments attached to a document are kept": {
			in: []string{`# a comment belonging to the document
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
`},
			out: `# a comment belonging to the document
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
`},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			out := input.CombineYAMLs(tt.in...)
			assert.Equal(t, tt.out, out)
		})
	}
}

func TestIsBlankOrCommentOnly(t *testing.T) {
	tests := map[string]struct {
		in  string
		out bool
	}{
		"empty":                     {in: ``, out: true},
		"blank lines":               {in: "\n  \n\t\n", out: true},
		"single comment":            {in: `# comment`, out: true},
		"comments and blank lines":  {in: "# one\n\n  # two\n", out: true},
		"content after a comment":   {in: "# comment\napiVersion: v1", out: false},
		"content before a comment":  {in: "kind: A\n# trailing", out: false},
		"yaml directive is content": {in: "%YAML 1.2\n# comment", out: false},
		"indented content":          {in: "  key: value", out: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.out, input.IsBlankOrCommentOnly(tt.in))
		})
	}
}
