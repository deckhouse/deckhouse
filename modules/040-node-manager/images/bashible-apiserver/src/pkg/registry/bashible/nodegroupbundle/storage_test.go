/*
Copyright 2023 Flant JSC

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

package nodegroupbundle

import (
	"errors"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"bashible-apiserver/pkg/apis/bashible"
	"bashible-apiserver/pkg/template"
	"bashible-apiserver/pkg/util"
)

func TestNodegroupbundle(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Nodegroupbundle Suite")
}

var _ = Describe("Module :: node-manager :: bashible-apiserver :: nodegroupbundle storage", func() {
	It("returns a cloned pre-rendered bundle with checksum annotation", func() {
		sourceBundle := map[string]string{
			"000_common.sh": "echo common",
			"050_custom.sh": "echo custom",
		}
		ctx := &testTemplateContext{
			bundle:   sourceBundle,
			checksum: "abc123",
		}

		storage, err := NewStorage(ctx)
		Expect(err).To(BeNil())

		obj, err := storage.Render("worker")
		Expect(err).To(BeNil())

		ngBundle, ok := obj.(*bashible.NodeGroupBundle)
		Expect(ok).To(BeTrue())
		Expect(ngBundle.Name).To(Equal("worker"))
		Expect(ngBundle.CreationTimestamp.IsZero()).To(BeFalse())
		Expect(ngBundle.Annotations).To(Equal(map[string]string{
			util.ConfigurationChecksumAnnotation: "abc123",
		}))
		Expect(ngBundle.Data).To(Equal(sourceBundle))

		ngBundle.Data["000_common.sh"] = "mutated"
		ngBundle.Data["999_extra.sh"] = "extra"

		Expect(sourceBundle).To(Equal(map[string]string{
			"000_common.sh": "echo common",
			"050_custom.sh": "echo custom",
		}))
	})

	It("omits checksum annotation when checksum is empty", func() {
		ctx := &testTemplateContext{
			bundle: map[string]string{"000_common.sh": "echo common"},
		}

		storage, err := NewStorage(ctx)
		Expect(err).To(BeNil())

		obj, err := storage.Render("worker")
		Expect(err).To(BeNil())

		ngBundle := obj.(*bashible.NodeGroupBundle)
		Expect(ngBundle.Annotations).To(BeNil())
	})

	It("maps ContextNotFoundError to nodegroup not found error", func() {
		ctx := &testTemplateContext{
			errVal: &template.ContextNotFoundError{Key: "bundle-missing"},
		}

		storage, err := NewStorage(ctx)
		Expect(err).To(BeNil())

		_, err = storage.Render("missing")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(Equal(`cannot get nodegroup bundle for nodeGroup "missing": nodegroup not found`))
	})

	It("propagates unexpected context errors", func() {
		sentinel := errors.New("boom")
		ctx := &testTemplateContext{
			errVal: sentinel,
		}

		storage, err := NewStorage(ctx)
		Expect(err).To(BeNil())

		_, err = storage.Render("worker")
		Expect(err).To(HaveOccurred())
		Expect(errors.Is(err, sentinel)).To(BeTrue())
	})
})

type testTemplateContext struct {
	returnedVal map[string]any
	bundle      map[string]string
	errVal      error
	checksum    string
}

func (c *testTemplateContext) Get(_ string) (map[string]any, error) {
	return c.returnedVal, c.errVal
}

func (c *testTemplateContext) GetBootstrapContext(string) (map[string]any, error) {
	return c.returnedVal, c.errVal
}

func (c *testTemplateContext) GetNodeGroupBundle(string) (map[string]string, string, error) {
	return c.bundle, c.checksum, c.errVal
}

func (c *testTemplateContext) GetConfigurationChecksum(string) (string, bool) {
	if c.checksum == "" {
		return "", false
	}
	return c.checksum, true
}
