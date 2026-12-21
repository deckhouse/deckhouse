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

package applicationpackageversion

import (
	"encoding/json"
	"fmt"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/openapi"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
)

// A translation file may only address fields and supply texts. In particular,
// it cannot change the validation schema, defaults, or widget configuration.
type russianField struct {
	Properties  map[string]russianField `json:"properties"`
	Items       *russianField           `json:"items"`
	Label       *string                 `json:"x-deckhouse-ui-label"`
	Description *string                 `json:"x-deckhouse-ui-description"`
	Hint        *string                 `json:"x-deckhouse-ui-hint"`
	Options     []struct {
		Value apiextensionsv1.JSON `json:"value"`
		Label string               `json:"label"`
	} `json:"x-deckhouse-ui-options"`
}

func applyRussianTranslations(schema *openapi.OpenAPIV3Schema, raw []byte) error {
	if len(raw) > maxMetadataFileSize {
		return fmt.Errorf("translation file exceeds %d bytes", maxMetadataFileSize)
	}
	var file struct {
		Properties map[string]russianField `json:"properties"`
	}
	if err := yaml.UnmarshalStrict(raw, &file); err != nil {
		return err
	}
	// Commit only after the entire translation file has been checked.
	localized := schema.DeepCopy()
	if err := (russianField{Properties: file.Properties}).apply(localized); err != nil {
		return err
	}
	*schema = *localized
	return nil
}

func (ru russianField) apply(schema *openapi.OpenAPIV3Schema) error {
	for _, pair := range []struct {
		text        *openapi.UIText
		translation *string
	}{
		{schema.XUILabel, ru.Label},
		{schema.XUIDescription, ru.Description},
		{schema.XUIHint, ru.Hint},
	} {
		if pair.translation == nil {
			continue
		}
		if pair.text == nil || strings.TrimSpace(pair.text.En) == "" || strings.TrimSpace(*pair.translation) == "" {
			return fmt.Errorf("expected non-empty English and Russian texts")
		}
		pair.text.Ru = *pair.translation
	}
	if len(ru.Options) > 0 {
		labels := make(map[any]*openapi.UIText)
		for i := range schema.XUIOptions {
			option := &schema.XUIOptions[i]
			key, err := scalar(option.Value)
			if err != nil || labels[key] != nil {
				return fmt.Errorf("invalid or duplicate English option at index %d", i)
			}
			labels[key] = &option.Label
		}
		for i, option := range ru.Options {
			key, err := scalar(option.Value)
			if err != nil || labels[key] == nil || strings.TrimSpace(option.Label) == "" {
				return fmt.Errorf("invalid, duplicate or unmatched Russian option at index %d", i)
			}
			labels[key].Ru = option.Label
			delete(labels, key)
		}
	}
	for name, field := range ru.Properties {
		prop, ok := schema.Properties[name]
		if !ok {
			continue
		}
		if err := field.apply(&prop); err != nil {
			return fmt.Errorf("properties.%s: %w", name, err)
		}
	}
	if ru.Items != nil && schema.Items != nil && schema.Items.Schema != nil {
		if err := ru.Items.apply(schema.Items.Schema); err != nil {
			return fmt.Errorf("items: %w", err)
		}
	}
	return nil
}

// Match Console's scalar equality, keeping "1", 1 and true distinct.
func scalar(entry apiextensionsv1.JSON) (any, error) {
	var value any
	if err := json.Unmarshal(entry.Raw, &value); err != nil {
		return nil, err
	}
	switch value.(type) {
	case string, float64, bool:
		return value, nil
	default:
		return nil, fmt.Errorf("expected a string, number or boolean")
	}
}

// Console exposes these files to authenticated users. Only project translated
// texts and their paths, never the full schema, examples or default values.
type translationNode struct {
	Properties map[string]*translationNode `json:"properties,omitempty"`
	Items      *translationNode            `json:"items,omitempty"`
	UI         *translations               `json:"x-ui,omitempty"`
}

type translations struct {
	Label       *openapi.UIText    `json:"label,omitempty"`
	Description *openapi.UIText    `json:"description,omitempty"`
	Hint        *openapi.UIText    `json:"hint,omitempty"`
	Options     []openapi.UIOption `json:"options,omitempty"`
}

func settingsTranslations(schemas *v1alpha1.PackageVersionStatusSchemas) (*translationNode, error) {
	if schemas == nil || schemas.SettingsSchema == nil || schemas.SettingsSchema.OpenAPIV3Schema == nil {
		return nil, nil
	}
	// The root of a Console publication only accepts properties.
	return translateSchema(&openapi.OpenAPIV3Schema{Properties: schemas.SettingsSchema.OpenAPIV3Schema.Properties})
}

func translateSchema(schema *openapi.OpenAPIV3Schema) (*translationNode, error) {
	var node translationNode
	ui := translations{
		Label:       translated(schema.XUILabel),
		Description: translated(schema.XUIDescription),
		Hint:        translated(schema.XUIHint),
	}
	for _, option := range schema.XUIOptions {
		if translated(&option.Label) != nil {
			ui.Options = append(ui.Options, option)
		}
	}
	if ui.Label != nil || ui.Description != nil || ui.Hint != nil || len(ui.Options) > 0 {
		if err := ui.validate(schema); err != nil {
			return nil, err
		}
		node.UI = &ui
	}
	for name, prop := range schema.Properties {
		child, err := translateSchema(&prop)
		if err != nil {
			return nil, fmt.Errorf("properties.%s: %w", name, err)
		}
		if child != nil {
			if node.Properties == nil {
				node.Properties = make(map[string]*translationNode)
			}
			node.Properties[name] = child
		}
	}
	if schema.Items != nil && schema.Items.Schema != nil {
		items, err := translateSchema(schema.Items.Schema)
		if err != nil {
			return nil, fmt.Errorf("items: %w", err)
		}
		node.Items = items
	}
	if node.UI == nil && node.Items == nil && len(node.Properties) == 0 {
		return nil, nil
	}
	return &node, nil
}

func translated(text *openapi.UIText) *openapi.UIText {
	if text == nil || text.Ru == "" {
		return nil
	}
	return text
}

func complete(text *openapi.UIText) bool {
	return strings.TrimSpace(text.En) != "" && strings.TrimSpace(text.Ru) != ""
}

func (t *translations) validate(schema *openapi.OpenAPIV3Schema) error {
	for _, text := range []*openapi.UIText{t.Label, t.Description, t.Hint} {
		if text != nil && !complete(text) {
			return fmt.Errorf("expected non-empty en and ru translations")
		}
	}
	if len(t.Options) == 0 {
		return nil
	}
	allowed := make(map[any]bool)
	for _, entry := range schema.Enum {
		if key, err := scalar(entry); err == nil {
			allowed[key] = true
		}
	}
	for i, option := range t.Options {
		key, err := scalar(option.Value)
		if err != nil || !allowed[key] || !complete(&option.Label) {
			return fmt.Errorf("invalid or duplicate enum value at index %d", i)
		}
		delete(allowed, key)
	}
	return nil
}
