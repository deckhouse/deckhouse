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

package openapi

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

var jsTrue = []byte("true")
var jsFalse = []byte("false")

// schemaFields uses the default JSON codec for this node. Child schemas
// still use OpenAPIV3Schema's methods and retain their own extensions.
type schemaFields OpenAPIV3Schema

const extensionPrefix = "x-deckhouse-"

var typedExtensions = func() map[string]bool {
	names := make(map[string]bool)
	t := reflect.TypeFor[OpenAPIV3Schema]()
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if strings.HasPrefix(name, extensionPrefix) {
			names[name] = true
		}
	}
	return names
}()

func isExtraExtension(name string) bool {
	return strings.HasPrefix(name, extensionPrefix) && !typedExtensions[name]
}

func (s *OpenAPIV3Schema) UnmarshalJSON(data []byte) error {
	var schema schemaFields
	if err := json.Unmarshal(data, &schema); err != nil {
		return err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name, value := range fields {
		if isExtraExtension(name) {
			if schema.Extensions == nil {
				schema.Extensions = make(map[string]json.RawMessage)
			}
			schema.Extensions[name] = value
		}
	}
	*s = OpenAPIV3Schema(schema)
	return nil
}

func (s OpenAPIV3Schema) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(schemaFields(s))
	if err != nil || len(s.Extensions) == 0 {
		return data, err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for name, value := range s.Extensions {
		if isExtraExtension(name) {
			fields[name] = value
		}
	}
	return json.Marshal(fields)
}

func (s OpenAPIV3SchemaOrBool) MarshalJSON() ([]byte, error) {
	if s.Schema != nil {
		return json.Marshal(s.Schema)
	}
	if s.Schema == nil && !s.Allows {
		return jsFalse, nil
	}
	return jsTrue, nil
}

func (s *OpenAPIV3SchemaOrBool) UnmarshalJSON(data []byte) error {
	var nw OpenAPIV3SchemaOrBool
	switch {
	case len(data) == 0:
	case data[0] == '{':
		var sch OpenAPIV3Schema
		if err := json.Unmarshal(data, &sch); err != nil {
			return err
		}
		nw.Allows = true
		nw.Schema = &sch
	case len(data) == 4 && string(data) == "true":
		nw.Allows = true
	case len(data) == 5 && string(data) == "false":
		nw.Allows = false
	default:
		return errors.New("boolean or JSON schema expected")
	}
	*s = nw
	return nil
}

func (s OpenAPIV3SchemaOrStringArray) MarshalJSON() ([]byte, error) {
	if len(s.Property) > 0 {
		return json.Marshal(s.Property)
	}
	if s.Schema != nil {
		return json.Marshal(s.Schema)
	}
	return []byte("null"), nil
}

func (s *OpenAPIV3SchemaOrStringArray) UnmarshalJSON(data []byte) error {
	var first byte
	if len(data) > 1 {
		first = data[0]
	}
	var nw OpenAPIV3SchemaOrStringArray
	if first == '{' {
		var sch OpenAPIV3Schema
		if err := json.Unmarshal(data, &sch); err != nil {
			return err
		}
		nw.Schema = &sch
	}
	if first == '[' {
		if err := json.Unmarshal(data, &nw.Property); err != nil {
			return err
		}
	}
	*s = nw
	return nil
}

func (s StringOrArray) MarshalJSON() ([]byte, error) {
	if len(s) == 1 {
		return json.Marshal(s[0])
	}
	return json.Marshal([]string(s))
}

func (s *StringOrArray) UnmarshalJSON(data []byte) error {
	var first byte
	if len(data) > 1 {
		first = data[0]
	}
	if first == '[' {
		var parsed []string
		if err := json.Unmarshal(data, &parsed); err != nil {
			return err
		}
		*s = parsed
		return nil
	}
	if string(data) == "null" {
		*s = nil
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err != nil {
		return err
	}
	*s = StringOrArray{single}
	return nil
}

func (s OpenAPIV3SchemaOrArray) MarshalJSON() ([]byte, error) {
	if len(s.JSONSchemas) > 0 {
		return json.Marshal(s.JSONSchemas)
	}
	return json.Marshal(s.Schema)
}

func (s *OpenAPIV3SchemaOrArray) UnmarshalJSON(data []byte) error {
	var nw OpenAPIV3SchemaOrArray
	var first byte
	if len(data) > 1 {
		first = data[0]
	}
	if first == '{' {
		var sch OpenAPIV3Schema
		if err := json.Unmarshal(data, &sch); err != nil {
			return err
		}
		nw.Schema = &sch
	}
	if first == '[' {
		if err := json.Unmarshal(data, &nw.JSONSchemas); err != nil {
			return err
		}
	}
	*s = nw
	return nil
}

// UnmarshalJSON accepts English strings from settings.yaml and localized
// objects when reading a previously stored package version.
func (t *UIText) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		*t = UIText{}
		return json.Unmarshal(data, &t.En)
	}
	type localizedText UIText
	return json.Unmarshal(data, (*localizedText)(t))
}
