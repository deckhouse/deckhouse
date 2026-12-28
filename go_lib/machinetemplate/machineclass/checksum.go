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

package machineclass

import (
	"bytes"
	"fmt"
	"text/template"
)

// RenderChecksum renders a provider instance-class checksum template. Every template reads
// .nodeGroup; some (vcd CAPI) additionally require
// .Values.nodeManager.internal.cloudProvider.<type> and fail rendering without it, so the
// cloud-provider tree is always part of the context — callers cannot omit it.
func RenderChecksum(templateContent []byte, nodeGroupValues, cloudProvider map[string]interface{}) (string, error) {
	return RenderChecksumWithProvider(templateContent, nodeGroupValues, cloudProvider, nil)
}

func RenderChecksumWithProvider(
	templateContent []byte,
	nodeGroupValues, cloudProvider, provider map[string]any,
) (string, error) {
	ctx := map[string]interface{}{
		"nodeGroup": nodeGroupValues,
		"provider":  provider,
		"Values": map[string]interface{}{
			"nodeManager": map[string]interface{}{
				"internal": map[string]interface{}{
					"cloudProvider": cloudProvider,
				},
			},
		},
	}

	t, err := template.New("machine-class.checksum").Funcs(FuncMap()).Parse(string(templateContent))
	if err != nil {
		return "", fmt.Errorf("parse checksum template: %w", err)
	}

	var buf bytes.Buffer
	if err := t.Execute(&buf, ctx); err != nil {
		return "", fmt.Errorf("render checksum template: %w", err)
	}

	checksum := buf.String()
	if checksum == "" {
		return "", fmt.Errorf("empty checksum")
	}
	return checksum, nil
}
