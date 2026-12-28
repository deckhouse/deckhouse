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

package digests

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type ImagesDigests = map[string]map[string]any

var ErrImageNotFound = errors.New("image digest not found")

type imageNotFoundError string

func (e imageNotFoundError) Error() string {
	return string(e)
}

func (e imageNotFoundError) Is(target error) bool {
	return target == ErrImageNotFound
}

// The candi image of this installer. Its name is also the name of the directory it is unpacked into.
const (
	CandiSection = "common"
	CandiImage   = "candi"
)

// TerraformManagerImage is the provider bundle image, in a provider's section and in a module image.
const TerraformManagerImage = "terraformManager"

// ProviderImagesSection is the section a provider's images live under.
func ProviderImagesSection(provider string) string {
	return "cloudProvider" + strings.ToUpper(provider[:1]) + provider[1:]
}

func GetAllDigests() (ImagesDigests, error) {
	content, err := imagesDigestsContent()
	if err != nil {
		return nil, fmt.Errorf("Could not load image digests: %w", err)
	}

	var digests ImagesDigests

	if err := json.Unmarshal(content, &digests); err != nil {
		return nil, fmt.Errorf("Could not unmarshal image digests: %w", err)
	}
	if digests == nil {
		return nil, fmt.Errorf("Could not unmarshal image digests: top-level value is null")
	}

	return digests, nil
}

func GetImage(section, name string) (string, error) {
	digests, err := GetAllDigests()
	if err != nil {
		return "", err
	}

	sec, ok := digests[section]
	if ok && sec == nil {
		return "", fmt.Errorf("Image digests section '%s' is null", section)
	}
	if !ok || len(sec) == 0 {
		return "", imageNotFoundError(fmt.Sprintf("Image digests section '%s' not found or empty", section))
	}

	imgRaw, ok := sec[name]
	if !ok {
		return "", imageNotFoundError(fmt.Sprintf("Image '%s' not found in section '%s'", name, section))
	}

	img, ok := imgRaw.(string)
	if !ok {
		return "", fmt.Errorf("Image '%s' in section '%s' is not a string. It is %T", name, section, imgRaw)
	}

	return img, nil
}
