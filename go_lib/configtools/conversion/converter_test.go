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
	"os"
	"path/filepath"
	"testing"
)

func TestConvertToLatest(t *testing.T) {
	t.Run("should convert from 1 to latest version", func(t *testing.T) {
		err := TestConvert(
			`
simpleField: simpleValue
objectField:
  arrayFieldInObjectValue:
    - value1
    - value2
    - value3
  mapFieldInObjectValue:
    key1: val1
    key2: val2
  simpleFieldInObjectValue: 2
arrayField:
  - val1
  - val2
  - val3
mapField:
  simpleFieldInObjectValue: 2
  arrayFieldInMapValue:
    - v1
    - v2
    - v3
  mapFieldInObjectValue:
    k1: 1
    k2: 2
objectFirst:
  check: true
objectForDelete:
  key: val
`,
			`
simpleField: value
objectField:
  arrayFieldInObjectValue:
    - value1
    - value2
    - value3
  mapFieldInObjectValue:
    key1: val2
  simpleFieldInObjectValue: 2
mapField:
  arrayFieldInMapValue:
    - v1
    - v2
    - v3
    - v4
  mapFieldInObjectValue:
    k1: 1
    k2: 2
    k3: 3
newField: value
objectFirst:
  objectSecond:
    objectThird:
      check: true
arrayField:
  - v1
  - v2
  - v3
`,
			"testdata",
			1,
			0)
		if err != nil {
			t.Error(err)
		}
	})
}

func TestNewConverter(t *testing.T) {
	t.Run("should convert along an in-memory chain", func(t *testing.T) {
		converter, err := NewConverter(map[int][]string{
			2: {".b = .a", "del(.a)"},
			3: {".c = .b", "del(.b)"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if converter.LatestVersion() != 3 {
			t.Fatalf("expected latest 3, got %d", converter.LatestVersion())
		}
		version, converted, err := converter.ConvertToLatest(1, map[string]interface{}{"a": "value"})
		if err != nil {
			t.Fatal(err)
		}
		if version != 3 || len(converted) != 1 || converted["c"] != "value" {
			t.Fatalf("expected {c: value} at 3, got %v at %d", converted, version)
		}
	})

	t.Run("should have latest 1 without conversions", func(t *testing.T) {
		converter, err := NewConverter(nil)
		if err != nil {
			t.Fatal(err)
		}
		if converter.LatestVersion() != 1 {
			t.Fatalf("expected latest 1, got %d", converter.LatestVersion())
		}
	})

	t.Run("should reject a gap in the chain", func(t *testing.T) {
		if _, err := NewConverter(map[int][]string{2: {"."}, 4: {"."}}); err == nil {
			t.Fatal("expected an error for the missing version 3")
		}
	})

	t.Run("should reject a version below 2", func(t *testing.T) {
		if _, err := NewConverter(map[int][]string{1: {"."}}); err == nil {
			t.Fatal("expected an error for version 1")
		}
	})

	t.Run("should reject an invalid expression", func(t *testing.T) {
		if _, err := NewConverter(map[int][]string{2: {".a = "}}); err == nil {
			t.Fatal("expected an error for the invalid expression")
		}
	})
}

func TestNewConverterFromDirVersionFiles(t *testing.T) {
	for _, filename := range []string{"v2.yaml", "v2.yml"} {
		t.Run(filename, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				filename: `version: 2
conversions:
  - .newField = .oldField | del(.oldField)
`,
				"testcases.yaml": "testcases: []\n",
				"README.yaml":    "not: [valid YAML",
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(dir, "v3.yaml"), 0755); err != nil {
				t.Fatal(err)
			}

			converter, err := NewConverterFromDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if converter.IsKnownVersion(0) {
				t.Fatal("testcases.yaml was loaded as a conversion")
			}
			version, settings, err := converter.ConvertToLatest(1, map[string]interface{}{"oldField": "value"})
			if err != nil {
				t.Fatal(err)
			}
			if version != 2 || len(settings) != 1 || settings["newField"] != "value" {
				t.Fatalf("expected {newField: value} at version 2, got %v at version %d", settings, version)
			}
		})
	}
}

func TestPackageConversions(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"v2.yaml": `version: 2
conversions:
  up: [.b = .a, del(.a)]
  down: [.a = .b, del(.b)]
`,
		"v3.yml": `version: 3
conversions:
  up: [.c = .b, del(.b)]
  down: [.b = .c, del(.c)]
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewConverterFromDir(dir); err == nil {
		t.Fatal("legacy loader accepted directional conversions")
	}
	for _, tc := range []struct {
		from, to        int
		input, expected string
	}{
		{1, 0, "a: value", "c: value"},
		{1, 2, "a: value", "b: value"},
		{3, 2, "c: value", "b: value"},
		{3, 1, "c: value", "a: value"},
		{2, 2, "b: value", "b: value"},
	} {
		if err := TestConvert(tc.input, tc.expected, dir, tc.from, tc.to); err != nil {
			t.Errorf("%d -> %d: %v", tc.from, tc.to, err)
		}
	}
}

func TestMixedPackageConversions(t *testing.T) {
	c, err := NewPackageConverter(map[int]Step{
		2: {Up: []string{".b = .a | del(.a)"}},
		3: {Up: []string{".c = .b | del(.b)"}, Down: []string{".b = .c | del(.c)"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	v, settings, err := c.ConvertToLatest(1, map[string]any{"a": "value"})
	if err != nil || v != 3 || settings["c"] != "value" {
		t.Fatalf("upgrade: %d %v %v", v, settings, err)
	}
	v, got, err := c.ConvertTo(3, 2, settings)
	if err != nil || v != 2 || got["b"] != "value" {
		t.Fatalf("downgrade: %d %v %v", v, got, err)
	}
	for _, pair := range [][2]int{{3, 1}, {4, 2}, {2, 4}, {0, 1}, {2, -1}} {
		if _, got, err := c.ConvertTo(pair[0], pair[1], settings); err == nil || got != nil {
			t.Errorf("%v: expected failure, got %v, %v", pair, got, err)
		}
	}
}

func TestInvalidPackageConversion(t *testing.T) {
	for _, input := range []string{
		"up: [.]",
		"down: [.]",
		"up: []\n  down: [.]",
		"up: [.]\n  down: []",
		"up: [.]\n  down: ['.a =']",
		"up: ['.a =']\n  down: [.]",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "v2.yaml"), []byte("version: 2\nconversions:\n  "+input+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewPackageConverterFromDir(dir); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}
