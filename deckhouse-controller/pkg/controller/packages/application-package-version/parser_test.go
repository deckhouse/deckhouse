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

package applicationpackageversion

import (
	"archive/tar"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

func TestParseVersionMetadataIgnoresInvalidChangelog(t *testing.T) {
	img := metadataTar(t, map[string]string{
		"version.json":   `{"version": "1.0.0"}`,
		"changelog.yaml": "features: [broken",
	})

	meta, err := (&reconciler{logger: log.NewNop()}).parseVersionMetadataByImage(t.Context(), img)

	require.NoError(t, err)
	require.Equal(t, "1.0.0", meta.version)
	require.Nil(t, meta.changelog)
}

//go:embed testdata/openapi/settings.yaml
var englishSettings string

//go:embed testdata/openapi/settings.ru.yaml
var russianSettings string

func parseTestSettings(t *testing.T, files map[string]string) *v1alpha1.PackageVersionStatusSchemas {
	t.Helper()
	meta, err := (&reconciler{logger: log.NewNop()}).parseVersionMetadataByImage(t.Context(), metadataTar(t, files))
	require.NoError(t, err)
	return meta.schemas
}

func TestSettingsTranslationFilePresence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    bool
	}{
		{"openapi/settings.ru.yaml", "properties: [", true},
		{"openapi/settings.fr.yaml", "", true},
		{"openapi/settings.pt-BR.yaml", "", true},
		{"openapi/settings.yaml", "", false},
		{"openapi/settings..yaml", "", false},
		{"openapi/settings.backup.yaml", "", false},
		{"openapi/settings.ru.yaml.bak", "", false},
		{"openapi/values.ru.yaml", "", false},
		{"other/settings.ru.yaml", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := metadataTar(t, map[string]string{settingsSchemaFile: englishSettings, tc.name: tc.content})
			meta, err := (&reconciler{logger: log.NewNop()}).parseVersionMetadataByImage(t.Context(), img)
			require.NoError(t, err)
			require.Equal(t, tc.want, meta.hasTranslationFile)
		})
	}
}

func TestParseVersionMetadataTranslations(t *testing.T) {
	schemas := parseTestSettings(t, map[string]string{
		"openapi/settings.yaml":    englishSettings,
		"openapi/settings.ru.yaml": russianSettings,
	})
	raw, err := json.Marshal(schemas.DeepCopy())
	require.NoError(t, err)
	var stored v1alpha1.PackageVersionStatusSchemas
	require.NoError(t, json.Unmarshal(raw, &stored))
	services := stored.SettingsSchema.OpenAPIV3Schema.Properties["services"]
	require.Equal(t, "Сервисы", services.XUILabel.Ru)
	profile := services.Items.Schema.Properties["profile"]
	require.Equal(t, "Deployment profile", profile.XUIDescription.En)
	require.Equal(t, "Выберите профиль", profile.XUIHint.Ru)
	require.Equal(t, "Original description", profile.Description)
	require.JSONEq(t, "false", string(profile.Default.Raw))
	require.Len(t, profile.XUIOptions, 3)
	for i, index := range []int{2, 1, 0} {
		require.Equal(t, profile.Enum[index], profile.XUIOptions[i].Value)
	}
	require.Equal(t, "Строка", profile.XUIOptions[2].Label.Ru)
}

func TestSettingsTranslationFallback(t *testing.T) {
	for name, ru := range map[string]string{
		"missing":         "",
		"malformed":       "properties: [",
		"schema override": "properties: {services: {default: []}}",
		"blank":           strings.Replace(russianSettings, "Число", "' '", 1),
		"duplicate":       strings.Replace(russianSettings, "value: false", "value: 1", 1),
		"unknown":         strings.Replace(russianSettings, "value: false", "value: true", 1),
		"non-scalar":      strings.Replace(russianSettings, "value: false", "value: [1]", 1),
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				settingsSchemaFile:         englishSettings,
				"openapi/settings.en.yaml": russianSettings,
			}
			if ru != "" {
				files[settingsTranslationFile] = ru
			}
			schemas := parseTestSettings(t, files)
			expected, err := v1alpha1.ParsePackageSchemas([]byte(englishSettings), nil, nil)
			require.NoError(t, err)
			require.Equal(t, expected, schemas)
			tree, err := settingsTranslations(schemas)
			require.NoError(t, err)
			require.Nil(t, tree)
		})
	}
}

func TestPartialSettingsTranslation(t *testing.T) {
	schemas := parseTestSettings(t, map[string]string{
		settingsSchemaFile:      englishSettings,
		settingsTranslationFile: "properties: {services: {x-deckhouse-ui-label: Сервисы}}",
	})
	tree, err := settingsTranslations(schemas)
	require.NoError(t, err)
	require.Equal(t, "Services", tree.Properties["services"].UI.Label.En)
	require.Equal(t, "Сервисы", tree.Properties["services"].UI.Label.Ru)
	require.Nil(t, tree.Properties["services"].Items)
}

func TestParseVersionMetadataConversions(t *testing.T) {
	for _, extension := range []string{".yaml", ".yml"} {
		t.Run(extension, func(t *testing.T) {
			img := metadataTar(t, map[string]string{
				"openapi/conversions/v2" + extension: "version: 2\nconversions:\n  - del(.obsolete)\n",
				"openapi/conversions/testcases.yaml": "testcases:\n  - name: remove obsolete setting\n    currentVersion: 1\n    expectedVersion: 2\n",
				"openapi/conversions/notes.yaml":     "not: [valid",
				"openapi/conversions/nested/v3.yaml": "not: [valid",
				"other/v3.yaml":                      "not: [valid",
			})

			meta, err := (&reconciler{}).parseVersionMetadataByImage(context.Background(), img)

			require.NoError(t, err)
			require.NotNil(t, meta.schemas)
			require.Equal(t, []v1alpha1.PackageSettingsConversion{{
				Version: 2,
				Expr:    []string{"del(.obsolete)"},
			}}, meta.schemas.SettingsConversions)
		})
	}
}

func TestParseVersionMetadataRejectsEmptyConversion(t *testing.T) {
	for _, extension := range []string{".yaml", ".yml"} {
		t.Run(extension, func(t *testing.T) {
			img := metadataTar(t, map[string]string{
				"openapi/conversions/v2" + extension: "version: 2\n",
			})

			_, err := (&reconciler{}).parseVersionMetadataByImage(context.Background(), img)

			require.EqualError(t, err, "parse package schemas: settings conversions: conversion version 2: no conversions")
		})
	}
}

func metadataTar(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()

	var img bytes.Buffer
	writer := tar.NewWriter(&img)
	for name, content := range files {
		require.NoError(t, writer.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}))
		_, err := writer.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())

	return &img
}

func TestParseVersionMetadataSchemaExtensions(t *testing.T) {
	img := metadataTar(t, map[string]string{
		"openapi/settings.yaml": `
x-config-version: v1
type: object
x-deckhouse-custom: [false, null, 2]
x-kubernetes-unknown: true
properties:
  replicas:
    type: integer
    x-deckhouse-ui-order: 0
    x-deckhouse-ui-slider: {min: 1, max: 10}
    unknown: ignored
`,
		"openapi/values.yaml": `
type: array
items:
  type: string
  x-deckhouse-custom: example
`,
	})
	meta, err := (&reconciler{}).parseVersionMetadataByImage(t.Context(), img)
	require.NoError(t, err)

	raw, err := json.Marshal(meta.schemas)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"settingsSchema": {"openAPIV3Schema": {
			"type": "object",
			"x-deckhouse-custom": [false, null, 2],
			"properties": {"replicas": {
				"type": "integer",
				"x-deckhouse-ui-order": 0,
				"x-deckhouse-ui-slider": {"min": 1, "max": 10}
			}}
		}},
		"valuesSchema": {"openAPIV3Schema": {
			"type": "array",
			"items": {"type": "string", "x-deckhouse-custom": "example"}
		}}
	}`, string(raw))

	var restored v1alpha1.PackageVersionStatusSchemas
	require.NoError(t, json.Unmarshal(raw, &restored))
	replicas := restored.SettingsSchema.OpenAPIV3Schema.Properties["replicas"]
	require.NotNil(t, replicas.XUIOrder)
	require.NotContains(t, replicas.Extensions, "x-deckhouse-ui-order")
	require.Contains(t, replicas.Extensions, "x-deckhouse-ui-slider")

	copied := restored.DeepCopy()
	copied.SettingsSchema.OpenAPIV3Schema.Extensions["x-deckhouse-custom"][0] = ' '
	again, err := json.Marshal(restored)
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(again))
}

func TestApplicationDirectionalConversions(t *testing.T) {
	img := metadataTar(t, map[string]string{
		"openapi/conversions/v2.yaml": "version: 2\nconversions: [.b = .a, del(.a)]\n",
		"openapi/conversions/v3.yaml": "version: 3\nconversions:\n  up: [.c = .b, del(.b)]\n  down: [.b = .c, del(.c)]\n",
	})
	meta, err := (&reconciler{}).parseVersionMetadataByImage(t.Context(), img)
	require.NoError(t, err)
	apv := new(v1alpha1.ApplicationPackageVersion)
	apv.Status.PackageSchemas = meta.schemas
	require.Equal(t, []v1alpha1.PackageSettingsConversion{
		{Version: 2, Expr: []string{".b = .a", "del(.a)"}},
		{Version: 3, Up: []string{".c = .b", "del(.b)"}, Down: []string{".b = .c", "del(.c)"}},
	}, meta.schemas.SettingsConversions)
	converter, err := apv.DeepCopy().Status.PackageSchemas.SettingsConverter()
	require.NoError(t, err)
	v, settings, err := converter.ConvertToLatest(1, map[string]any{"a": "value"})
	require.NoError(t, err)
	require.Equal(t, 3, v)
	require.Equal(t, map[string]any{"c": "value"}, settings)
	v, settings, err = converter.ConvertTo(3, 2, settings)
	require.NoError(t, err)
	require.Equal(t, 2, v)
	require.Equal(t, map[string]any{"b": "value"}, settings)
	_, _, err = converter.ConvertTo(2, 1, settings)
	require.ErrorContains(t, err, "missing down conversion")
}
