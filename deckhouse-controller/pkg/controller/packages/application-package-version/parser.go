// Copyright 2025 Flant JSC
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
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"golang.org/x/text/language"

	"gopkg.in/yaml.v3"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/dto"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/pkg/deckhouse-registry/release"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	// versionFile is the name of the JSON file inside the image tar that contains the package version.
	versionFile = "version.json"

	// valuesSchemaFile is the OpenAPI schema validating the computed Helm values for the package.
	valuesSchemaFile = "openapi/values.yaml"

	// settingsSchemaFile is the OpenAPI schema validating user-supplied Application.spec.settings.
	settingsSchemaFile      = "openapi/settings.yaml"
	settingsTranslationFile = "openapi/settings.ru.yaml"

	// maxMetadataFileSize limits the size of individual metadata files extracted from tar archives.
	// This guards against OOM from malicious or corrupted images containing oversized entries.
	maxMetadataFileSize = 1 << 20 // 1 MB
)

// packageMetadata holds all metadata extracted from a package image tar archive.
type packageMetadata struct {
	version            string
	changelog          map[string]any
	definition         dto.ApplicationDefinition
	schemas            *v1alpha1.PackageVersionStatusSchemas
	hasTranslationFile bool
}

// metadataReader buffers the raw content of each metadata file extracted from the tar.
// Each buffer may remain empty if the corresponding file is absent from the archive.
type metadataReader struct {
	definitionReader     *bytes.Buffer
	versionReader        *bytes.Buffer
	changelogReader      *bytes.Buffer
	valuesSchemaReader   *bytes.Buffer
	settingsSchemaReader *bytes.Buffer
	settingsTranslation  []byte
	hasTranslationFile   bool
	// conversions holds the raw settings conversion files, one per file.
	conversions [][]byte
}

// parseVersionMetadataByImage extracts package metadata from a tar-formatted image reader.
// It looks for version.json, package.yaml (definition), changelog.yaml, the openapi
// schema files (settings.yaml, settings.ru.yaml, values.yaml) and
// the settings conversion files (openapi/conversions/v<N>.yaml or v<N>.yml).
// All files are optional; missing files result in zero-value fields in the returned metadata.
func (r *reconciler) parseVersionMetadataByImage(_ context.Context, img io.Reader) (*packageMetadata, error) {
	meta := new(packageMetadata)

	mr := &metadataReader{
		versionReader:        bytes.NewBuffer(nil),
		changelogReader:      bytes.NewBuffer(nil),
		definitionReader:     bytes.NewBuffer(nil),
		valuesSchemaReader:   bytes.NewBuffer(nil),
		settingsSchemaReader: bytes.NewBuffer(nil),
	}

	if err := mr.untarMetadata(img); err != nil {
		return nil, fmt.Errorf("untar metadata: %w", err)
	}

	if mr.versionReader.Len() > 0 {
		version := struct {
			Version string `json:"version"`
		}{}

		if err := json.NewDecoder(mr.versionReader).Decode(&version); err != nil {
			return nil, fmt.Errorf("unmarshal version file: %w", err)
		}

		meta.version = version.Version
	}

	if mr.definitionReader.Len() > 0 {
		if err := yaml.Unmarshal(mr.definitionReader.Bytes(), &meta.definition); err != nil {
			return nil, fmt.Errorf("unmarshal package definition: %w", err)
		}
	}

	if mr.changelogReader.Len() > 0 {
		changelog, err := release.ParseChangelog(mr.changelogReader.Bytes())
		if err != nil {
			r.logger.Warn("unmarshal package changelog", log.Err(err))
		} else {
			meta.changelog = changelog
		}
	}

	schemas, err := v1alpha1.ParsePackageSchemas(mr.settingsSchemaReader.Bytes(), mr.valuesSchemaReader.Bytes(), mr.conversions)
	if err != nil {
		return nil, fmt.Errorf("parse package schemas: %w", err)
	}

	if len(mr.settingsTranslation) > 0 && schemas != nil && schemas.SettingsSchema != nil {
		if err := applyRussianTranslations(schemas.SettingsSchema.OpenAPIV3Schema, mr.settingsTranslation); err != nil {
			r.logger.Warn("skipping invalid Russian settings translations", log.Err(err))
		}
	}
	meta.schemas = schemas
	meta.hasTranslationFile = mr.hasTranslationFile

	return meta, nil
}

// untarMetadata iterates through the tar archive and copies the content of recognized
// metadata files (version.json, changelog.yaml/yml, package.yaml, the openapi schema and
// settings conversion files) into their respective buffers. Unrecognized entries are
// skipped. Each file read is bounded by maxMetadataFileSize. The whole archive is read:
// the number of conversion files is not known upfront.
func (r *metadataReader) untarMetadata(rc io.Reader) error {
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		switch hdr.Name {
		case versionFile:
			if _, err = io.Copy(r.versionReader, io.LimitReader(tr, maxMetadataFileSize)); err != nil {
				return err
			}
		case valuesSchemaFile:
			if _, err = io.Copy(r.valuesSchemaReader, io.LimitReader(tr, maxMetadataFileSize)); err != nil {
				return err
			}
		case settingsSchemaFile:
			if _, err = io.Copy(r.settingsSchemaReader, io.LimitReader(tr, maxMetadataFileSize)); err != nil {
				return err
			}
		case release.ChangelogFile, release.ChangelogFileAlt:
			if _, err = io.Copy(r.changelogReader, io.LimitReader(tr, maxMetadataFileSize)); err != nil {
				return err
			}
		case dto.DefinitionFile:
			if _, err = io.Copy(r.definitionReader, io.LimitReader(tr, maxMetadataFileSize)); err != nil {
				return err
			}
		default:
			if hdr.Typeflag == tar.TypeReg && isSettingsTranslationFile(hdr.Name) {
				// Index every language, but only read the currently supported translation.
				r.hasTranslationFile = true
				if hdr.Name == settingsTranslationFile {
					r.settingsTranslation, err = io.ReadAll(io.LimitReader(tr, maxMetadataFileSize+1))
					if err != nil {
						return err
					}
				}
				continue
			}
			if !v1alpha1.IsSettingsConversionFile(hdr.Name) {
				continue
			}

			if len(r.conversions) == v1alpha1.MaxSettingsConversions {
				return fmt.Errorf("more than %d settings conversion files", v1alpha1.MaxSettingsConversions)
			}

			conversion, err := io.ReadAll(io.LimitReader(tr, maxMetadataFileSize))
			if err != nil {
				return err
			}

			r.conversions = append(r.conversions, conversion)
		}
	}
}

func isSettingsTranslationFile(name string) bool {
	suffix, ok := strings.CutPrefix(name, "openapi/settings.")
	if !ok {
		return false
	}
	tag, ok := strings.CutSuffix(suffix, ".yaml")
	if !ok || tag == "" {
		return false
	}
	_, err := language.Parse(tag)
	return err == nil
}
