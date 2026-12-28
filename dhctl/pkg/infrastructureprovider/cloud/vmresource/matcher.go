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

package vmresource

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/plan"
)

// Match reports whether rc matches rule.
func Match(rc plan.ResourceChange, rule *Rule) bool {
	if rule == nil {
		return false
	}
	if rc.Type != rule.Type {
		return false
	}
	if rule.FieldEquals == nil {
		return true
	}
	path := strings.Split(rule.FieldEquals.Path, ".")
	value, found, err := unstructured.NestedString(rc.Change.After, path...)
	if err != nil {
		return false
	}
	if !found {
		// A pure delete carries no After, so the kind is only in Before.
		value, found, err = unstructured.NestedString(rc.Change.Before, path...)
		if err != nil || !found {
			return false
		}
	}
	return value == rule.FieldEquals.Value
}
