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

package conversion

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/itchyny/gojq"
	"sigs.k8s.io/yaml"
)

var settingsConversionFileName = regexp.MustCompile(`^v[0-9]+\.ya?ml$`)

// IsSettingsConversionFile reports whether a filename names a settings conversion:
// v<N>.yaml or v<N>.yml.
func IsSettingsConversionFile(name string) bool {
	return settingsConversionFileName.MatchString(name)
}

type Converter struct {
	latest      int
	conversions map[int]string
	down        map[int]string // nil for legacy callers, empty for an upgrade-only package chain
}

// NewConverterFromDir reads conversion files from the given directory
// and builds a Converter that can transform settings between schema versions.
// Reads v<N>.yaml and v<N>.yml files; each must contain a "version" field and
// a "conversions" list of jq expressions.
func NewConverterFromDir(pathToConversions string) (*Converter, error) {
	return newConverterFromDir(pathToConversions, false)
}

// NewPackageConverterFromDir also accepts directional conversions for Module v2 and Application.
func NewPackageConverterFromDir(dir string) (*Converter, error) {
	return newConverterFromDir(dir, true)
}

func newConverterFromDir(pathToConversions string, directional bool) (*Converter, error) {
	c := &Converter{conversions: make(map[int]string), latest: 1}
	steps := make(map[int]Step)
	conversionsDir, err := os.ReadDir(pathToConversions)
	if err != nil {
		return nil, fmt.Errorf("read dir: %w", err)
	}
	for _, file := range conversionsDir {
		if file.IsDir() || !IsSettingsConversionFile(file.Name()) {
			continue
		}
		data, err := os.ReadFile(path.Join(pathToConversions, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("read file: %w", err)
		}
		var fileData struct {
			Version     int
			Conversions Step
		}
		if err = yaml.Unmarshal(data, &fileData); err != nil {
			return nil, fmt.Errorf("read conversions %s: %w", file.Name(), err)
		}
		v, step := fileData.Version, fileData.Conversions
		if directional {
			if _, ok := steps[v]; ok {
				return nil, fmt.Errorf("duplicate conversion version %d", v)
			}
			steps[v] = step
			continue
		}
		if step.Down != nil {
			return nil, errors.New("directional conversions require Module v2 or Application")
		}
		conversion := strings.Join(step.Up, " | ")
		if v > c.latest {
			c.latest = v
		}
		c.conversions[v] = conversion
	}
	if directional {
		return NewPackageConverter(steps)
	}
	return c, nil
}

// NewConverter builds a Converter from in-memory conversions: version → jq expressions bringing
// settings of version-1 to version. The versions must form a gapless chain starting at 2.
func NewConverter(conversions map[int][]string) (*Converter, error) {
	c := &Converter{conversions: make(map[int]string, len(conversions)), latest: 1}
	for v, expressions := range conversions {
		if v < 2 {
			return nil, fmt.Errorf("conversion version %d: must be at least 2", v)
		}
		conversion := strings.Join(expressions, " | ")
		if _, err := gojq.Parse(conversion); err != nil {
			return nil, fmt.Errorf("parse conversion version %d: %w", v, err)
		}
		if v > c.latest {
			c.latest = v
		}
		c.conversions[v] = conversion
	}
	for v := 2; v <= c.latest; v++ {
		if _, ok := c.conversions[v]; !ok {
			return nil, fmt.Errorf("conversion version %d is missing, the latest is %d", v, c.latest)
		}
	}
	return c, nil
}

// Step describes the transition between version N-1 and N. Legacy lists
// have only Up. A directional step must explicitly define both directions.
type Step struct {
	Up   []string `json:"up"`
	Down []string `json:"down"`
}

func (s *Step) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '[' {
		*s = Step{}
		return json.Unmarshal(data, &s.Up)
	}
	type directions Step
	var d directions
	if err := json.Unmarshal(data, &d); err != nil {
		return err
	}
	if len(d.Up) == 0 || len(d.Down) == 0 {
		return errors.New("conversions.up and conversions.down must both be non-empty")
	}
	*s = Step(d)
	return nil
}

// NewPackageConverter builds a package chain, including legacy upgrade-only steps.
func NewPackageConverter(steps map[int]Step) (*Converter, error) {
	up := make(map[int][]string, len(steps))
	down := make(map[int]string)
	for version, step := range steps {
		up[version] = step.Up
		if step.Down != nil {
			expr := strings.Join(step.Down, " | ")
			if _, err := gojq.Parse(expr); err != nil {
				return nil, fmt.Errorf("parse down conversion version %d: %w", version, err)
			}
			down[version] = expr
		}
	}
	c, err := NewConverter(up)
	if err != nil {
		return nil, err
	}
	c.down = down
	return c, nil
}

func (c *Converter) LatestVersion() int {
	return c.latest
}

func (c *Converter) IsKnownVersion(version int) bool {
	if c.conversions != nil {
		if _, has := c.conversions[version]; has {
			return true
		}
	}
	return version == c.latest || version == 1
}

func (c *Converter) ListVersionsWithoutLatest() []int {
	versions := make([]int, 0)
	if c.conversions == nil {
		return versions
	}
	for ver := range c.conversions {
		if ver != c.latest {
			versions = append(versions, ver)
		}
	}
	return versions
}

func (c *Converter) ConvertToLatest(currentVersion int, settings map[string]interface{}) (int, map[string]interface{}, error) {
	return c.ConvertTo(currentVersion, c.latest, settings)
}

func (c *Converter) ConvertTo(currentVersion, version int, settings map[string]interface{}) (int, map[string]interface{}, error) {
	if version == 0 {
		version = c.latest
	}
	if c.down != nil {
		if !c.IsKnownVersion(currentVersion) || !c.IsKnownVersion(version) {
			return currentVersion, nil, fmt.Errorf("unsupported settings conversion %d -> %d (latest %d)", currentVersion, version, c.latest)
		}
		if settings == nil && currentVersion != version {
			settings = make(map[string]any)
		}
		if currentVersion > version {
			return c.downgrade(currentVersion, version, settings)
		}
	} else if currentVersion == c.latest || settings == nil || c.conversions == nil {
		return currentVersion, settings, nil
	}

	for v := currentVersion + 1; v <= version; v++ {
		var err error
		settings, err = convert(c.conversions[v], settings)
		if err != nil {
			return v, nil, err
		}
	}
	if c.down == nil {
		// Legacy callers expect the latest version even for a partial upgrade.
		return c.latest, settings, nil
	}
	return version, settings, nil
}

func (c *Converter) downgrade(from, to int, settings map[string]any) (int, map[string]any, error) {
	for v := from; v > to; v-- {
		expr := c.down[v]
		if expr == "" {
			return v, nil, fmt.Errorf("missing down conversion from version %d to %d", v, v-1)
		}
		var err error
		settings, err = convert(expr, settings)
		if err != nil {
			return v, nil, fmt.Errorf("convert settings %d -> %d: %w", v, v-1, err)
		}
	}
	return to, settings, nil
}

func convert(conversion string, settings map[string]interface{}) (map[string]interface{}, error) {
	if conversion == "" {
		return nil, errors.New("conversion not found")
	}
	query, err := gojq.Parse(conversion)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	v, _ := query.Run(settings).Next()
	if v == nil {
		return nil, nil
	}
	if err, ok := v.(error); ok {
		return nil, err
	}
	filtered, ok := v.(map[string]interface{})
	if !ok {
		return nil, errors.New("cannot unmarshal after converting")
	}
	return filtered, nil
}

// TestConvert checks a conversion in either direction. A target of zero selects the latest version.
func TestConvert(rawSettings, rawExpected, pathToConversions string, currentVersion, version int) error {
	converter, err := NewPackageConverterFromDir(pathToConversions)
	if err != nil {
		return err
	}

	settings, err := readSettings(rawSettings)
	if err != nil {
		return err
	}
	_, converted, err := converter.ConvertTo(currentVersion, version, settings)
	if err != nil {
		return err
	}
	marshaledConverted, err := json.Marshal(converted)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	expected, err := readSettings(rawExpected)
	if err != nil {
		return err
	}
	marshaledExpected, err := json.Marshal(expected)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if string(marshaledConverted) != string(marshaledExpected) {
		return fmt.Errorf("expected: %s got: %s", marshaledExpected, marshaledConverted)
	}
	return nil
}
func readSettings(settings string) (map[string]interface{}, error) {
	var parsed map[string]interface{}
	err := yaml.Unmarshal([]byte(settings), &parsed)
	if err != nil {
		return parsed, fmt.Errorf("unmarshal: %w", err)
	}
	return parsed, nil
}
