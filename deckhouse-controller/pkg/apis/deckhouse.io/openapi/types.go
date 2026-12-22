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
	"slices"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SchemaURL represents a schema url.
type SchemaURL string

// OpenAPIV3Schema is a JSON-Schema following Specification Draft 4 (http://json-schema.org/).
// It is a forked subset of apiextensionsv1.JSONSchemaProps that drops all x-kubernetes-*
// extensions and preserves x-deckhouse-* extensions, with typed fields for known ones.
type OpenAPIV3Schema struct {
	ID          string        `json:"id,omitempty"`
	Schema      SchemaURL     `json:"$schema,omitempty"`
	Ref         *string       `json:"$ref,omitempty"`
	Description string        `json:"description,omitempty"`
	Type        StringOrArray `json:"type,omitempty"`
	Format      string        `json:"format,omitempty"`

	Title string `json:"title,omitempty"`
	// default is a default value for undefined object fields.
	Default *apiextensionsv1.JSON `json:"default,omitempty"`

	Maximum          *float64 `json:"maximum,omitempty"`
	ExclusiveMaximum bool     `json:"exclusiveMaximum,omitempty"`
	Minimum          *float64 `json:"minimum,omitempty"`
	ExclusiveMinimum bool     `json:"exclusiveMinimum,omitempty"`

	MaxLength *int64 `json:"maxLength,omitempty"`
	MinLength *int64 `json:"minLength,omitempty"`
	Pattern   string `json:"pattern,omitempty"`

	MaxItems    *int64 `json:"maxItems,omitempty"`
	MinItems    *int64 `json:"minItems,omitempty"`
	UniqueItems bool   `json:"uniqueItems,omitempty"`

	MultipleOf *float64 `json:"multipleOf,omitempty"`

	// +listType=atomic
	Enum []apiextensionsv1.JSON `json:"enum,omitempty"`

	MaxProperties *int64 `json:"maxProperties,omitempty"`
	MinProperties *int64 `json:"minProperties,omitempty"`

	// +listType=atomic
	Required []string                `json:"required,omitempty"`
	Items    *OpenAPIV3SchemaOrArray `json:"items,omitempty"`

	// +listType=atomic
	AllOf []OpenAPIV3Schema `json:"allOf,omitempty"`
	// +listType=atomic
	OneOf []OpenAPIV3Schema `json:"oneOf,omitempty"`
	// +listType=atomic
	AnyOf                []OpenAPIV3Schema          `json:"anyOf,omitempty"`
	Not                  *OpenAPIV3Schema           `json:"not,omitempty"`
	Properties           map[string]OpenAPIV3Schema `json:"properties,omitempty"`
	AdditionalProperties *OpenAPIV3SchemaOrBool     `json:"additionalProperties,omitempty"`
	PatternProperties    map[string]OpenAPIV3Schema `json:"patternProperties,omitempty"`
	Dependencies         SchemaDependencies         `json:"dependencies,omitempty"`
	AdditionalItems      *OpenAPIV3SchemaOrBool     `json:"additionalItems,omitempty"`
	Definitions          SchemaDefinitions          `json:"definitions,omitempty"`
	ExternalDocs         *ExternalDocumentation     `json:"externalDocs,omitempty"`
	Example              *apiextensionsv1.JSON      `json:"example,omitempty"`
	Nullable             bool                       `json:"nullable,omitempty"`

	// x-deckhouse-grantable-resource binds a string settings field to a grantable
	// cluster resource (multitenancy-manager AvailableClusterResource).
	// +optional
	XGrant string `json:"x-deckhouse-grantable-resource,omitempty"`

	// x-deckhouse-validations describes a list of validation rules written in the CEL expression language.
	// +optional
	// +patchMergeKey=expression
	// +patchStrategy=merge
	// +listType=map
	// +listMapKey=expression
	XValidations []ValidationRule `json:"x-deckhouse-validations,omitempty"`

	// XUILabel is the localized field name shown in the settings form.
	// +optional
	XUILabel *UIText `json:"x-deckhouse-ui-label,omitempty"`

	// XUIDescription is the localized description for the settings form.
	// +optional
	XUIDescription *UIText `json:"x-deckhouse-ui-description,omitempty"`

	// XUIHint is the localized input hint.
	// +optional
	XUIHint *UIText `json:"x-deckhouse-ui-hint,omitempty"`

	// XUIOptions labels enum values independently of their order in the schema.
	// +optional
	// +listType=atomic
	XUIOptions []UIOption `json:"x-deckhouse-ui-options,omitempty"`

	// x-deckhouse-ui-advanced marks a settings field as "advanced", hiding it behind
	// a toggle in the web console UI.
	// +optional
	XUIAdvanced bool `json:"x-deckhouse-ui-advanced,omitempty"`

	// x-deckhouse-immutable marks a settings field as editable only when the
	// application is created: the web console renders it read-only when editing.
	// +optional
	XImmutable bool `json:"x-deckhouse-immutable,omitempty"`

	// x-deckhouse-ui-order sets the display order of a settings field in the
	// web console UI: fields with lower values are shown first.
	// +optional
	XUIOrder *int64 `json:"x-deckhouse-ui-order,omitempty"`

	// x-deckhouse-ui-validation-message overrides the validation error.
	// +optional
	XUIValidationMessage string `json:"x-deckhouse-ui-validation-message,omitempty"`

	// x-deckhouse-ui-resource-name binds a string settings field to a live selection of
	// cluster resources of the given kind: the web console renders a dropdown of
	// matching resource names from the application's namespace.
	// +optional
	XUIResourceName *UIResourceNameSelector `json:"x-deckhouse-ui-resource-name,omitempty"`

	// x-deckhouse-ui-group renders a settings field inside the named root-level group
	// of the web console form; the field's path in settings stays unchanged.
	// +optional
	XUIGroup string `json:"x-deckhouse-ui-group,omitempty"`

	// x-deckhouse-ui-sizing-memory marks an integer settings field that stores a memory
	// size in bytes: the web console renders it as a quantity input with unit suffixes
	// instead of a plain number field.
	// +optional
	XUISizingMemory *UISizingMemory `json:"x-deckhouse-ui-sizing-memory,omitempty"`

	// x-deckhouse-ui-text-area marks a string settings field the web console renders as a
	// multi-line text area instead of a single-line input.
	// +optional
	XUITextArea bool `json:"x-deckhouse-ui-text-area,omitempty"`

	// x-deckhouse-ui-secure-field marks a string or numeric settings field whose input the web
	// console masks like a password; the settings value itself is stored as is.
	// +optional
	XUISecureField bool `json:"x-deckhouse-ui-secure-field,omitempty"`

	// x-deckhouse-enum-switch-settings, declared on a oneOf branch, lists the confirmation
	// dialogs the web console shows before switching the branch discriminator from a value
	// of that branch to one of the listed target values.
	// +optional
	// +listType=atomic
	XEnumSwitchSettings []EnumSwitchSetting `json:"x-deckhouse-enum-switch-settings,omitempty"`

	// Extensions holds unrecognized x-deckhouse-* fields at this schema node.
	Extensions map[string]json.RawMessage `json:"-"`
}

// OpenAPIV3SchemaOrArray represents a value that can either be an OpenAPIV3Schema
// or an array of OpenAPIV3Schema.
type OpenAPIV3SchemaOrArray struct {
	Schema      *OpenAPIV3Schema  `json:"-"`
	JSONSchemas []OpenAPIV3Schema `json:"-"`
}

// OpenAPIV3SchemaOrBool represents an OpenAPIV3Schema or a boolean value.
// Defaults to true for the boolean property.
type OpenAPIV3SchemaOrBool struct {
	Allows bool             `json:"-"`
	Schema *OpenAPIV3Schema `json:"-"`
}

// OpenAPIV3SchemaOrStringArray represents an OpenAPIV3Schema or a string array.
type OpenAPIV3SchemaOrStringArray struct {
	Schema   *OpenAPIV3Schema `json:"-"`
	Property []string         `json:"-"`
}

// StringOrArray keeps the JSON Schema "type" field, which holds either one
// type name or a list of alternatives (e.g. [integer, string]). A single name
// marshals back to the plain string form.
type StringOrArray []string

// Contains reports whether the type list names the given type.
func (s StringOrArray) Contains(value string) bool {
	return slices.Contains(s, value)
}

// SchemaDependencies represent a dependencies property.
type SchemaDependencies map[string]OpenAPIV3SchemaOrStringArray

// SchemaDefinitions contains the models explicitly defined in this spec.
type SchemaDefinitions map[string]OpenAPIV3Schema

// ExternalDocumentation allows referencing an external resource for extended documentation.
type ExternalDocumentation struct {
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
}

// ValidationRule describes a validation rule written in the CEL expression language.
// The expression key matches the shape module and application schema files use
// and the values CEL validator reads.
type ValidationRule struct {
	// Expression is the CEL expression evaluated against the scoped value.
	// The `self` variable in the expression is bound to that value.
	Expression string `json:"expression"`

	// Message represents the message displayed when validation fails.
	Message string `json:"message,omitempty"`

	// MessageExpression declares a CEL expression that evaluates to the
	// validation failure message that is returned when this rule fails.
	// +optional
	MessageExpression string `json:"messageExpression,omitempty"`

	// Reason provides a machine-readable validation failure reason.
	// +optional
	Reason *string `json:"reason,omitempty"`

	// FieldPath represents the field path returned when the validation fails.
	// +optional
	FieldPath string `json:"fieldPath,omitempty"`
}

// UIText holds the default English text and an optional Russian translation.
type UIText struct {
	En string `json:"en"`
	Ru string `json:"ru,omitempty"`
}

// UIOption associates a localized label with a string, number or boolean enum value.
type UIOption struct {
	Value apiextensionsv1.JSON `json:"value"`
	Label UIText               `json:"label"`
}

// UIResourceNameSelector selects objects of a cluster resource kind (apiVersion + kind); the
// optional labelSelector narrows the selection to objects whose labels match it.
type UIResourceNameSelector struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`

	// +optional
	LabelSelector *metav1.LabelSelector `json:"labelSelector,omitempty"`
}

// UISizingMemory configures the web console quantity input of an integer settings field
// that stores a memory size in bytes.
type UISizingMemory struct {
	// DefaultUnit is the unit the field uses to display the stored bytes when the form
	// opens: a binary suffix of the Kubernetes quantity notation — Ki, Mi, Gi or Ti.
	// Storage is not affected: the settings value stays in bytes.
	DefaultUnit string `json:"defaultUnit"`
}

// EnumSwitchSetting describes one confirmation the web console shows before the oneOf branch
// discriminator switches to one of the target values. Target values are matched against the
// discriminator value converted to a string, so boolean discriminators are addressed as
// "true"/"false".
type EnumSwitchSetting struct {
	// To lists the target discriminator values the confirmation applies to.
	// +listType=atomic
	To []string `json:"to"`

	// Impact is the severity of the switch: info (default), warning or destructive.
	// A destructive switch is applied only after an explicit acknowledgement, and the web
	// console records it with the applications.deckhouse.io/allow-destructive-settings-switch
	// annotation on the Application.
	// +optional
	Impact string `json:"impact,omitempty"`

	// Messages holds the dialog markdown text keyed by language code (en, ru).
	// +optional
	Messages map[string]string `json:"messages,omitempty"`
}
