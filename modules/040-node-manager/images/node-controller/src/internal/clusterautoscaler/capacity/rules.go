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

package capacity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/resource"
)

var (
	bareCapacityNumber      = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)
	errMissingCapacityValue = errors.New("missing capacity value")
)

func capacityFromRules(spec any, catalog *InstanceTypesCatalog, rules *v1alpha1.CapacitySpec) (*InstanceType, error) {
	fields, ok := spec.(map[string]any)
	if !ok {
		data, err := json.Marshal(spec)
		if err != nil {
			return nil, fmt.Errorf("encode InstanceClass spec: %w", err)
		}

		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&fields); err != nil {
			return nil, fmt.Errorf("decode InstanceClass spec: %w", err)
		}
	}
	if fields == nil {
		return nil, ErrInvalidSpec
	}

	if rules.InstanceType != nil && catalog != nil {
		value, err := ruleValue(fields, rules.InstanceType.Field)
		if err != nil {
			return nil, err
		}
		if value == nil {
			value = rules.InstanceType.Default
		}

		name, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("capacity field %q must be a string", rules.InstanceType.Field)
		}
		if it, ok := catalog.Types[name]; name != "" && ok {
			return applyBootDisk(it, fields, rules.RootDisk)
		}
	}

	cpu, err := ruleQuantity(fields, rules.CPU)
	if err != nil {
		return nil, fmt.Errorf("resolve CPU capacity: %w", err)
	}
	memory, err := ruleQuantity(fields, rules.Memory)
	if err != nil {
		return nil, fmt.Errorf("resolve memory capacity: %w", err)
	}

	return applyBootDisk(InstanceType{CPU: cpu, Memory: memory, RootDisk: resource.MustParse("0")}, fields, rules.RootDisk)
}

func applyBootDisk(it InstanceType, spec map[string]any, rule *v1alpha1.CapacityFieldSpec) (*InstanceType, error) {
	if it.BootDisk.IsZero() {
		it.BootDisk = it.RootDisk.DeepCopy()
	}
	if rule == nil {
		return &it, nil
	}

	disk, err := ruleQuantity(spec, rule)
	if errors.Is(err, errMissingCapacityValue) {
		return &it, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve root disk capacity: %w", err)
	}

	it.BootDisk = disk
	return &it, nil
}

func ruleValue(spec map[string]any, path string) (any, error) {
	segments := strings.Split(path, ".")
	if strings.HasPrefix(path, "spec.") || slices.Contains(segments, "") {
		return nil, fmt.Errorf("invalid spec-relative capacity path %q", path)
	}

	var value any = spec
	for _, segment := range segments {
		fields, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("capacity path %q traverses a non-object", path)
		}
		value, ok = fields[segment]
		if !ok {
			return nil, nil
		}
	}

	return value, nil
}

func ruleQuantity(spec map[string]any, rule *v1alpha1.CapacityFieldSpec) (resource.Quantity, error) {
	if rule == nil {
		return resource.Quantity{}, fmt.Errorf("missing capacity rule")
	}

	value, err := ruleValue(spec, rule.Field)
	if err != nil {
		return resource.Quantity{}, err
	}

	var raw string
	switch number := value.(type) {
	case nil:
		if rule.Default == "" {
			return resource.Quantity{}, fmt.Errorf("capacity field %q: %w", rule.Field, errMissingCapacityValue)
		}
		raw = rule.Default
	case int:
		raw = strconv.Itoa(number)
	case int64:
		raw = strconv.FormatInt(number, 10)
	case uint:
		raw = strconv.FormatUint(uint64(number), 10)
	case float64:
		raw = strconv.FormatFloat(number, 'f', -1, 64)
	case json.Number:
		raw = number.String()
	case string:
		raw = number
	default:
		return resource.Quantity{}, fmt.Errorf("capacity field %q must be a number or quantity", rule.Field)
	}
	if value != nil && bareCapacityNumber.MatchString(raw) {
		unit := rule.Unit
		if unit == "K" {
			unit = "k"
		}
		if strings.ContainsAny(unit, ".0123456789") {
			return resource.Quantity{}, fmt.Errorf("invalid unit %q for capacity field %q", unit, rule.Field)
		}
		raw += unit
	}

	quantity, err := resource.ParseQuantity(raw)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("parse capacity field %q: %w", rule.Field, err)
	}
	if quantity.Sign() <= 0 {
		return resource.Quantity{}, fmt.Errorf("capacity field %q must be positive", rule.Field)
	}

	return quantity, nil
}
