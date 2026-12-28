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
	"fmt"
	"text/template"
)

func ValidateMachineClassTemplate(name string, content []byte) error {
	return validateTemplate(name, content, machineClassFuncMap)
}

func ValidateChecksumTemplate(name string, content []byte) error {
	return validateTemplate(name, content, FuncMap())
}

func validateTemplate(name string, content []byte, functions template.FuncMap) error {
	if _, err := template.New(name).Funcs(functions).Parse(string(content)); err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}

	return nil
}
