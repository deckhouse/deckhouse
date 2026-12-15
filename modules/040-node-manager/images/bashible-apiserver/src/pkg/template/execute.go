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

package template

import (
	"bytes"
	"strings"
)

type RenderedTemplate struct {
	Content  *bytes.Buffer
	FileName string
}

// RenderTemplate renders the template using the wrapper knowing the template name, its body and the template data to fill in.
func RenderTemplate(name string, content []byte, data map[string]interface{}) (*RenderedTemplate, error) {
	return renderTemplate(Engine{Name: name, Data: data}, content)
}

func renderSharedTemplate(name string, content []byte, data map[string]any) (*RenderedTemplate, error) {
	return renderTemplate(Engine{Name: name, Data: data, sharedData: true}, content)
}

func renderTemplate(e Engine, content []byte) (*RenderedTemplate, error) {
	out, err := e.Render(content)
	if err != nil {
		return nil, err
	}

	rendered := &RenderedTemplate{
		Content:  out,
		FileName: strings.TrimSuffix(e.Name, ".tpl"),
	}

	return rendered, nil
}
