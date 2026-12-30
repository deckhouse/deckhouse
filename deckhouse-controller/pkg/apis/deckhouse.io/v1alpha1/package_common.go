/*
Copyright 2025 Flant JSC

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

package v1alpha1

import (
	"maps"

	"github.com/Masterminds/semver/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/openapi"
)

// This file holds the package vocabulary shared by applications and modules. A type belongs
// here only if both flavours use it — ApplicationPackage and ModulePackage, or their version
// counterparts; anything specific to one kind stays in that kind's file. The metadata keys
// below are the exception: the whole packages.deckhouse.io label and annotation vocabulary is
// declared here whichever kind writes it, so that one key never grows two names.

// Labels of the packages.deckhouse.io vocabulary. The same key means the same thing wherever
// it is set — on a package version, on a PackageRepositoryOperation, or on a resource a
// package chart rendered — so each key has exactly one constant.
const (
	// PackageLabelPackage names the package: the package a version belongs to, or the
	// package whose chart rendered the resource.
	PackageLabelPackage = "packages.deckhouse.io/package"

	// PackageLabelRepository names the PackageRepository the object came from.
	PackageLabelRepository = "packages.deckhouse.io/repository"

	// PackageLabelInstance names the application instance that owns the resource;
	// modules render no instance, so only application charts carry it.
	PackageLabelInstance = "packages.deckhouse.io/instance"

	// PackageLabelDraft marks a package version whose metadata has not been loaded yet;
	// the version controller drops the label once loading succeeds.
	PackageLabelDraft = "packages.deckhouse.io/draft"

	// PackageLabelTranslated marks an application package version whose image contains a settings translation file.
	PackageLabelTranslated = "packages.deckhouse.io/translated"

	// PackageLabelExistInRegistry records whether the version's bundle image is still
	// present in the registry.
	PackageLabelExistInRegistry = "packages.deckhouse.io/exist-in-registry"

	// PackageLabelLegacy marks a module package version restored from a legacy module
	// release rather than scanned out of a repository.
	PackageLabelLegacy = "packages.deckhouse.io/legacy"

	// PackageLabelOperationType mirrors a PackageRepositoryOperation's spec.type as a
	// selectable label; its values are the PackageRepositoryOperationType constants.
	PackageLabelOperationType = "packages.deckhouse.io/operation-type"

	// PackageLabelOperationTrigger records what started a PackageRepositoryOperation:
	// PackageOperationTriggerAuto for the repository's own scan interval,
	// PackageOperationTriggerManual for an operation a user created.
	PackageLabelOperationTrigger = "packages.deckhouse.io/operation-trigger"

	PackageOperationTriggerManual = "manual"
	PackageOperationTriggerAuto   = "auto"
)

// Annotations of the packages.deckhouse.io vocabulary.
const (
	// PackageAnnotationManagedBy marks a Helm release as owned by the package release
	// layer; PackageAnnotationManagedByValue is the only value it carries.
	PackageAnnotationManagedBy      = "packages.deckhouse.io/managed-by"
	PackageAnnotationManagedByValue = "deckhouse"

	// PackageAnnotationRegistrySpecChanged is stamped on every Application and Module of
	// a repository whose registry spec changed, to make their controllers re-read the
	// registry; each controller removes it once it has.
	PackageAnnotationRegistrySpecChanged = "packages.deckhouse.io/registry-spec-changed"

	// PackageAnnotationRegistrySpecChecksum holds the checksum of the registry spec a
	// PackageRepository was last reconciled with; a mismatch is what fans
	// PackageAnnotationRegistrySpecChanged out.
	PackageAnnotationRegistrySpecChecksum = "packages.deckhouse.io/registry-spec-checksum"

	// PackageAnnotationForceRemove, set to "true" on an Application or Module being deleted, makes
	// the next boot skip restoring it: its release is deleted by name, without hooks or a purge of
	// its leftovers. The way out for a package that cannot be restored, e.g. one missing from the
	// registry. No effect on a resource not being deleted.
	PackageAnnotationForceRemove = "packages.deckhouse.io/force-remove"

	// PackageAnnotationAllowDisabling confirms disabling or deleting a package whose version asks
	// for confirmation; the Module controller removes it once the module is disabled.
	PackageAnnotationAllowDisabling = "packages.deckhouse.io/allow-disabling"

	// PackageAnnotationDevMode selects an image tag in spec.packageVersion when set to "true".
	PackageAnnotationDevMode = "packages.deckhouse.io/dev-mode"

	// PackageAnnotationApplyNow skips update windows for upgrades through the annotated version inclusive.
	PackageAnnotationApplyNow = "packages.deckhouse.io/apply-now"
)

// ShouldApplyNow reports whether the target is an upgrade within the apply-now limit.
func ShouldApplyNow(current, target, limit string) bool {
	if limit == "" {
		return false
	}

	maxVersion, err := semver.NewVersion(limit)
	if err != nil {
		return false
	}

	installed, err := semver.NewVersion(current)
	if err != nil {
		return false
	}

	next, err := semver.NewVersion(target)
	if err != nil {
		return false
	}

	return installed.LessThan(next) && next.LessThanEqual(maxVersion)
}

// IsForceRemoved reports whether obj is being deleted with PackageAnnotationForceRemove set to "true".
func IsForceRemoved(obj metav1.Object) bool {
	return !obj.GetDeletionTimestamp().IsZero() && obj.GetAnnotations()[PackageAnnotationForceRemove] == "true"
}

// PackageReleaseChannels maps repository name -> release channel name -> version.
type PackageReleaseChannels map[string]map[string]string

// SetChannels replaces the channels repoName offers the package on, and reports whether that changed
// anything. Nil channels mean the scan could not read them and leave the row untouched; an empty set
// drops the row rather than storing an empty one.
func (c *PackageReleaseChannels) SetChannels(repoName string, channels map[string]string) bool {
	if channels == nil {
		return false
	}

	if len(channels) == 0 {
		return c.RemoveChannels(repoName)
	}

	if maps.Equal((*c)[repoName], channels) {
		return false
	}

	if *c == nil {
		*c = make(PackageReleaseChannels, 1)
	}
	(*c)[repoName] = maps.Clone(channels)

	return true
}

// RemoveChannels drops the channels repoName offered, and reports whether there were any.
func (c *PackageReleaseChannels) RemoveChannels(repoName string) bool {
	if _, ok := (*c)[repoName]; !ok {
		return false
	}

	delete(*c, repoName)

	if len(*c) == 0 {
		*c = nil
	}

	return true
}

// PackageSchema wraps an OpenAPI v3 schema in the same JSON shape as
// apiextensionsv1.CustomResourceValidation and retains all x-deckhouse-* fields.
type PackageSchema struct {
	// +optional
	OpenAPIV3Schema *openapi.OpenAPIV3Schema `json:"openAPIV3Schema,omitempty"`
}

// PackageVersionStatusSchemas holds the settings and values schemas of a package version,
// shared by applications and modules.
type PackageVersionStatusSchemas struct {
	// SettingsSchema is the OpenAPI v3 schema used to validate the user-supplied
	// settings of the package. Stored as an opaque object because its contents
	// form a recursive JSON schema that cannot be expressed structurally in a
	// CRD; the controller validates this subtree in Go when loading package
	// metadata.
	// +optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	// +mapType=atomic
	SettingsSchema *PackageSchema `json:"settingsSchema,omitempty"`

	// ValuesSchema is the OpenAPI v3 schema used to validate the effective
	// values (defaults merged with settings) passed to the package's hooks and
	// charts. Stored as an opaque object because its contents form a recursive
	// JSON schema that cannot be expressed structurally in a CRD; the
	// controller validates this subtree in Go when loading package metadata.
	// +optional
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	// +mapType=atomic
	ValuesSchema *PackageSchema `json:"valuesSchema,omitempty"`

	// Conversions between adjacent settings schema versions, sorted by version in ascending order.
	//
	// Empty when the package has a single settings schema version.
	// +optional
	SettingsConversions []PackageSettingsConversion `json:"settingsConversions,omitempty"`
}

// PackageSettingsConversion defines how to convert settings between two adjacent schema versions.
//
// Each entry contains either `expr` or both `up` and `down`. The list can contain entries in both formats.
// +kubebuilder:validation:XValidation:rule="has(self.expr) != has(self.up) && has(self.up) == has(self.down)",message="specify either expr alone or both up and down"
type PackageSettingsConversion struct {
	// Higher of the two adjacent settings schema versions.
	//
	// This is the target version for `up` and `expr` and the source version for `down`.
	Version int `json:"version"`

	// Ordered list of jq expressions that convert settings from the previous schema version to `version`.
	//
	// Deprecated: Use `up` and `down` together for bidirectional conversions. `expr` supports only upgrades.
	// +optional
	// +kubebuilder:validation:MinItems=1
	Expr []string `json:"expr,omitempty"`

	// Ordered list of jq expressions that convert settings from the previous schema version to `version`.
	// +optional
	// +kubebuilder:validation:MinItems=1
	Up []string `json:"up,omitempty"`

	// Ordered list of jq expressions that convert settings from `version` to the previous schema version.
	// +optional
	// +kubebuilder:validation:MinItems=1
	Down []string `json:"down,omitempty"`

	// Localized description of the changes in this settings schema version.
	// +optional
	Descriptions *PackageSettingsConversionDescriptions `json:"descriptions,omitempty"`
}

// PackageSettingsConversionDescriptions holds localized descriptions of a settings conversion.
type PackageSettingsConversionDescriptions struct {
	// Russian description of the conversion.
	// +optional
	Ru string `json:"ru,omitempty"`

	// English description of the conversion.
	// +optional
	En string `json:"en,omitempty"`
}

// PackageDisableOptions describes the package's disable protection surfaced to the UI.
type PackageDisableOptions struct {
	// Whether confirmation is required to disable the package.
	// +optional
	Confirmation bool `json:"confirmation,omitempty"`

	// Localized disable confirmation messages.
	// +optional
	Messages *PackageDisableMessages `json:"messages,omitempty"`
}

// PackageDisableMessages holds localized disable confirmation messages for the package.
type PackageDisableMessages struct {
	// Russian disable confirmation message.
	// +optional
	Ru string `json:"ru,omitempty"`

	// English disable confirmation message.
	// +optional
	En string `json:"en,omitempty"`
}

// PackageRequirements describes the platform and module dependencies of a package,
// surfaced as part of the package version status.
type PackageRequirements struct {
	// Required Deckhouse Platform version.
	// +optional
	Deckhouse *VersionConstraint `json:"deckhouse,omitempty"`

	// Required Kubernetes version.
	// +optional
	Kubernetes *VersionConstraint `json:"kubernetes,omitempty"`

	// Required modules, partitioned into mandatory, conditional, anyOf, and noneOf dependencies.
	// +optional
	Modules *PackageModulesRequirements `json:"modules,omitempty"`
}

// VersionConstraint wraps a single semver constraint expression (e.g. ">= 1.26").
type VersionConstraint struct {
	// Semver constraint expression.
	// +optional
	Constraint string `json:"constraint,omitempty"`
}

// PackageModulesRequirements groups module dependencies by how they affect startup.
type PackageModulesRequirements struct {
	// Mandatory dependencies — must be present (and satisfy the constraint, if any)
	// for the package to start.
	// +optional
	Mandatory []PackageModuleDependency `json:"mandatory,omitempty"`

	// Conditional dependencies — not required to be present, but if installed must
	// satisfy the constraint for the package to function correctly. Replaces the
	// legacy "!optional" suffix from the v1 requirements format.
	// +optional
	Conditional []PackageModuleDependency `json:"conditional,omitempty"`

	// AnyOf groups of alternative dependencies — at least one member of each group
	// must be installed (and satisfy its constraint, if any) for the package to
	// start. Groups are checker-only and add no edges to the dependency graph.
	// +optional
	AnyOf []PackageModuleGroup `json:"anyOf,omitempty"`

	// NoneOf groups of forbidden dependencies — no member of any group may be
	// installed for the package to start. A member with no constraint is forbidden
	// at any version; a member with a constraint is forbidden only at versions
	// matching that constraint. Groups are checker-only and add no edges to the
	// dependency graph.
	// +optional
	NoneOf []PackageModuleGroup `json:"noneOf,omitempty"`
}

// PackageModuleDependency is a single named module dependency with an optional
// semver constraint. An empty constraint means "any version".
type PackageModuleDependency struct {
	// Module name.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Semver constraint expression.
	// +optional
	Constraint string `json:"constraint,omitempty"`
}

// PackageModuleGroup is a named group of module dependencies: alternatives in anyOf,
// forbidden modules in noneOf. The Name is required and surfaces in scheduler
// diagnostics; the Description is optional human-facing documentation.
type PackageModuleGroup struct {
	// Stable identifier used by the scheduler in diagnostics.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Human-readable description of the group's purpose.
	// +optional
	Description string `json:"description,omitempty"`

	// Module dependencies in this group.
	Modules []PackageModuleDependency `json:"modules"`
}

// PackageDescription holds the localized descriptions of a package.
type PackageDescription struct {
	// Russian description of the package.
	// +optional
	Ru string `json:"ru,omitempty"`

	// English description of the package.
	// +optional
	En string `json:"en,omitempty"`
}

// PackageLicensing holds per-edition licensing of a package.
type PackageLicensing struct {
	// Licensing information for different package editions.
	// +optional
	Editions map[string]PackageEditionLicense `json:"editions,omitempty"`
}

// PackageEditionLicense is a single edition's licensing, shared by applications
// and modules: whether the edition is available and which bundles enable the
// package by default. Bundle membership is meaningful for modules; applications
// have no bundles and typically leave EnabledInBundles empty.
type PackageEditionLicense struct {
	// Whether this edition is available for use.
	// +optional
	Available bool `json:"available,omitempty"`

	// Bundles that enable the module by default in this edition.
	// +optional
	EnabledInBundles []string `json:"enabledInBundles,omitempty"`
}

// Default compatibility limits, applied to every unset limit; -1 is unlimited, 0 forbids the change.
const (
	// DefaultUpgradePatches allows an upgrade across any number of patches.
	DefaultUpgradePatches int32 = -1
	// DefaultUpgradeMinor allows an upgrade to the next minor only.
	DefaultUpgradeMinor int32 = 1
	// DefaultUpgradeMajor forbids an upgrade to another major.
	DefaultUpgradeMajor int32 = 0
	// DefaultDowngradePatches allows a downgrade across any number of patches.
	DefaultDowngradePatches int32 = -1
	// DefaultDowngradeMinor forbids a minor downgrade.
	DefaultDowngradeMinor int32 = 0
	// DefaultDowngradeMajor forbids a major downgrade.
	DefaultDowngradeMajor int32 = 0
)

// PackageVersionCompatibilityRules bounds which versions this one may be upgraded or downgraded to, and which versions
// may be upgraded to it.
type PackageVersionCompatibilityRules struct {
	// Compatibility rules for upgrading to and from this version.
	// +kubebuilder:default={step:{patches:-1,minor:1,major:0}}
	// +optional
	Upgrade *PackageVersionUpgradeRule `json:"upgrade,omitempty"`

	// Compatibility rules for downgrading from this version.
	// +kubebuilder:default={step:{patches:-1,minor:0,major:0}}
	// +optional
	Downgrade *PackageVersionCompatibilityRule `json:"downgrade,omitempty"`
}

// PackageVersionUpgradeRule is the upgrade direction's rule: which versions may be upgraded to this one, and the
// skip allowances of the upgrade from it.
type PackageVersionUpgradeRule struct {
	// SemVer constraint on the versions that may be upgraded to this one. When set, it takes priority over the step of the version upgraded from.
	// +optional
	From string `json:"from,omitempty"`

	// Step defines the compatibility rule for this direction.
	// +optional
	Step PackageVersionCompatibilityRuleStep `json:"step,omitempty"`
}

// PackageVersionCompatibilityRule is one direction's version range and skip allowances.
type PackageVersionCompatibilityRule struct {
	// Step defines the compatibility rule for this direction.
	// +optional
	Step PackageVersionCompatibilityRuleStep `json:"step,omitempty"`
}

// PackageVersionCompatibilityRuleStep is a single step in a compatibility rule.
type PackageVersionCompatibilityRuleStep struct {
	// How many patch versions can be skipped; -1 is unlimited, 0 forbids the change. Defaults to -1.
	// +optional
	// +kubebuilder:validation:Minimum=-1
	Patches *int32 `json:"patches,omitempty"`

	// How many minor versions can be skipped; -1 is unlimited, 0 forbids the change. Defaults to 1 on upgrade, 0 on downgrade.
	// +optional
	// +kubebuilder:validation:Minimum=-1
	Minor *int32 `json:"minor,omitempty"`

	// How many major versions can be skipped; -1 is unlimited, 0 forbids the change. Defaults to 0.
	// +optional
	// +kubebuilder:validation:Minimum=-1
	Major *int32 `json:"major,omitempty"`
}

// IsCompatible reports whether from may move to to; pass the rules of from, the version left in either direction.
// A missing rule or limit takes the direction's default, the same the package parser fills; unparsable versions are incompatible.
func (r *PackageVersionCompatibilityRules) IsCompatible(from, to string) bool {
	fromVer, err := semver.NewVersion(from)
	if err != nil {
		return false
	}

	toVer, err := semver.NewVersion(to)
	if err != nil {
		return false
	}

	if toVer.Equal(fromVer) {
		return true
	}

	upgrade := toVer.GreaterThan(fromVer)

	step := r.downgradeStep()
	if upgrade {
		step = r.upgradeStep()
	}

	patches, minor, major := DefaultDowngradePatches, DefaultDowngradeMinor, DefaultDowngradeMajor
	if upgrade {
		patches, minor, major = DefaultUpgradePatches, DefaultUpgradeMinor, DefaultUpgradeMajor
	}

	switch {
	case fromVer.Major() != toVer.Major():
		return withinLimit(fromVer.Major(), toVer.Major(), limitOr(step.Major, major))
	case fromVer.Minor() != toVer.Minor():
		return withinLimit(fromVer.Minor(), toVer.Minor(), limitOr(step.Minor, minor))
	default:
		return withinLimit(fromVer.Patch(), toVer.Patch(), limitOr(step.Patches, patches))
	}
}

// IsCompatibleWith reports whether from may move to to like IsCompatible, except that target, the rules of to, decide
// an upgrade by their upgrade.from when they set it: the version upgraded to names the versions that may upgrade to
// it, over the step of the version left. A constraint that does not parse allows no upgrade.
func (r *PackageVersionCompatibilityRules) IsCompatibleWith(from, to string, target *PackageVersionCompatibilityRules) bool {
	constraint := target.upgradeFrom()
	if constraint == "" || !newerVersion(to, from) {
		return r.IsCompatible(from, to)
	}

	return satisfiesConstraint(constraint, from)
}

// IsModuleCompatibleWith checks module compatibility, allowing the legacy 0-to-1 upgrade when the target has no upgrade.from.
func (r *PackageVersionCompatibilityRules) IsModuleCompatibleWith(from, to string, target *PackageVersionCompatibilityRules) bool {
	if target.upgradeFrom() == "" {
		fromVer, err := semver.NewVersion(from)
		if err == nil && fromVer.Major() == 0 {
			toVer, err := semver.NewVersion(to)
			if err == nil && toVer.Major() == 1 {
				return true
			}
		}
	}

	return r.IsCompatibleWith(from, to, target)
}

// upgradeFrom returns the upgrade.from constraint; empty when it is unset.
func (r *PackageVersionCompatibilityRules) upgradeFrom() string {
	if r == nil || r.Upgrade == nil {
		return ""
	}

	return r.Upgrade.From
}

// upgradeStep returns the step of the upgrade rule; without the rule every limit is unset.
func (r *PackageVersionCompatibilityRules) upgradeStep() PackageVersionCompatibilityRuleStep {
	if r == nil || r.Upgrade == nil {
		return PackageVersionCompatibilityRuleStep{}
	}

	return r.Upgrade.Step
}

// downgradeStep returns the step of the downgrade rule; without the rule every limit is unset.
func (r *PackageVersionCompatibilityRules) downgradeStep() PackageVersionCompatibilityRuleStep {
	if r == nil || r.Downgrade == nil {
		return PackageVersionCompatibilityRuleStep{}
	}

	return r.Downgrade.Step
}

// satisfiesConstraint reports whether version satisfies the SemVer constraint; an unparsable constraint or version
// does not.
func satisfiesConstraint(constraint, version string) bool {
	c, err := semver.NewConstraint(constraint)
	if err != nil {
		return false
	}

	v, err := semver.NewVersion(version)
	if err != nil {
		return false
	}

	return c.Check(v)
}

// limitOr returns the limit, or def when it is unset.
func limitOr(limit *int32, def int32) int32 {
	if limit == nil {
		return def
	}

	return *limit
}

// withinLimit reports whether the distance between a and b fits limit; a negative limit means unlimited.
func withinLimit(a, b uint64, limit int32) bool {
	return limit < 0 || max(a, b)-min(a, b) <= uint64(limit)
}
