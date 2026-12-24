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
	"encoding/base64"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Global hooks :: discovery :: publish_api ::", func() {
	const secret = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-publish-api-config
  namespace: kube-system
data:
`
	const path = "global.discovery.publishAPI"
	f := HookExecutionConfigInit(`{"global":{"discovery":{}}}`, `{}`)

	It("tracks the endpoint exported by CPM and clears it when the Secret disappears", func() {
		run := func(state string) {
			f.BindingContexts.Set(f.KubeStateSet(state))
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
		}
		encode := base64.StdEncoding.EncodeToString
		// During upgrade the existing Secret can still have only the older fields.
		run(secret + "  httpsMode: " + encode([]byte("SelfSigned")))
		Expect(f.ValuesGet(path).Exists()).To(BeFalse())

		host := "  host: " + encode([]byte("api.example.org"))
		run(secret + host)
		Expect(f.ValuesGet(path).Exists()).To(BeFalse())

		run(secret + host + "\n  externalURL: " + encode([]byte("http://lb.example.org:8080")))
		Expect(f.ValuesGet(path)).To(MatchJSON(`{"host":"api.example.org","externalURL":"http://lb.example.org:8080"}`))

		run(secret + "  host: " + encode([]byte("kube-api.example.org")) + "\n  externalURL: " + encode([]byte("https://kube-api.example.org")))
		Expect(f.ValuesGet(path)).To(MatchJSON(`{"host":"kube-api.example.org","externalURL":"https://kube-api.example.org"}`))

		run("")
		Expect(f.ValuesGet(path).Exists()).To(BeFalse())
	})
})
