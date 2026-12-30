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

package modulepackageversion

import (
	"archive/tar"
	"bytes"
	"context"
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

func TestModuleDirectionalConversions(t *testing.T) {
	raw := `version: 2
conversions:
  up: [.new = .old, del(.old)]
  down: [.old = .new, del(.new)]
description:
  en: Rename old to new.
`
	img := metadataTar(t, map[string]string{"openapi/conversions/v2.yaml": raw})
	meta, err := (&reconciler{}).parseVersionMetadataByImage(t.Context(), img)
	require.NoError(t, err)
	mpv := new(v1alpha1.ModulePackageVersion)
	mpv.Status.PackageSchemas = meta.schemas
	step := meta.schemas.SettingsConversions[0]
	require.Equal(t, []string{".new = .old", "del(.old)"}, step.Up)
	require.Nil(t, step.Expr)
	require.Equal(t, []string{".old = .new", "del(.new)"}, step.Down)
	require.Equal(t, "Rename old to new.", step.Descriptions.En)
	converter, err := mpv.DeepCopy().Status.PackageSchemas.SettingsConverter()
	require.NoError(t, err)
	version, settings, err := converter.ConvertTo(2, 1, map[string]any{"new": "value"})
	require.NoError(t, err)
	require.Equal(t, 1, version)
	require.Equal(t, map[string]any{"old": "value"}, settings)
}
