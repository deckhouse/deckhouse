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

// Package metrics provides centralized metric names for deckhouse-controller.
// All metric names use constants to ensure consistency and prevent typos.
// The deckhouse_ placeholder is replaced by the metrics storage with the appropriate prefix.
package metrics

import (
	"fmt"

	"github.com/deckhouse/deckhouse/go_lib/telemetry"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
	"github.com/deckhouse/deckhouse/pkg/metrics-storage/options"
)

// Metric name constants organized by functional area.
// Each constant represents a unique metric name used throughout deckhouse-controller.
const (
	// ============================================================================
	// Module Manager Metrics
	// ============================================================================
	// Migration and experimental module tracking
	MigratedModuleNotFoundMetricName        = "d8_migrated_module_not_found"
	MigratedModuleNotDownloadedMetricName   = "d8_migrated_module_not_downloaded"
	ExperimentalModulesAreAllowedMetricName = "is_experimental_modules_allowed"
	ExperimentalModuleIsEnabled             = "is_experimental_module_enabled"
	DeprecatedModuleIsEnabled               = "is_deprecated_module_enabled"

	// ============================================================================
	// Deckhouse Release Controller Metrics
	// ============================================================================
	// Registry and digest check counters
	DeckhouseRegistryCheckTotal          = "deckhouse_registry_check_total"
	DeckhouseKubeImageDigestCheckTotal   = "deckhouse_kube_image_digest_check_total"
	DeckhouseRegistryCheckErrorsTotal    = "deckhouse_registry_check_errors_total"
	DeckhouseKubeImageDigestCheckSuccess = "deckhouse_kube_image_digest_check_success"

	// Update status gauges
	D8IsUpdating       = "d8_is_updating"
	D8UpdatingIsFailed = "d8_updating_is_failed"

	// ============================================================================
	// Module Config Controller Metrics
	// ============================================================================
	// Configuration status tracking
	D8ModuleConfigObsoleteVersion  = "d8_module_config_obsolete_version"
	D8ModuleAtConflict             = "d8_module_at_conflict"
	D8ModuleConfigAllowedToDisable = "d8_moduleconfig_allowed_to_disable"

	// ============================================================================
	// Module Source Controller Metrics
	// ============================================================================
	// Source validation and sequence tracking
	D8ModuleUpdatingModuleIsNotValid = "d8_module_updating_module_is_not_valid"
	D8ModuleUpdatingBrokenSequence   = "d8_module_updating_broken_sequence"

	// Package and Module v2 alert metrics
	PackageReadinessProbeFailed             = "d8_package_readiness_probe_failed"
	PackageUpdateNotificationFailed         = "d8_package_update_notification_failed"
	PackageWorkloadsDegraded                = "d8_package_workloads_degraded"
	PackageSettingsApplyPending             = "d8_package_settings_apply_pending"
	D8ModuleDevTagResolutionFailed          = "d8_module_dev_tag_resolution_failed"
	PackageRepositoryScanReferenceTimestamp = "d8_package_repository_scan_reference_timestamp_seconds"
	PackageRepositoryScanInterval           = "d8_package_repository_scan_interval_seconds"
	PackageQueueHeadAge                     = "d8_package_queue_head_age_seconds"
	PackageDownloadInterrupted              = "d8_package_download_interrupted"
	PackageRunFailed                        = "d8_package_run_failed"
	PackageDeleteFailed                     = "d8_package_delete_failed"
	PackageRepositoryScanFailed             = "d8_package_repository_scan_failed"
	PackageMaintenanceMode                  = "d8_package_maintenance_mode"
	D8ModuleAllowedToDisable                = "d8_module_allowed_to_disable"
	D8ModuleSettingsVersionObsolete         = "d8_module_settings_version_obsolete"
	D8ModuleTargetUnavailable               = "d8_module_target_unavailable"
	D8ModuleDeprecated                      = "d8_module_deprecated"
	PackageSettingsInvalid                  = "d8_package_settings_invalid"
	PackageManualUpdateDepth                = "d8_package_manual_update_depth"
	PackageUpdateMajorGap                   = "d8_package_update_major_gap"
	D8ModuleUpdateChannelUnreachable        = "d8_module_update_channel_unreachable"
	PackageUpdateRequirementsUnmet          = "d8_package_update_requirements_unmet"

	// ============================================================================
	// Module Release Controller Metrics
	// ============================================================================
	// ============================================================================
	// Licensing Controller Metrics
	// ============================================================================
	D8LicenseComplianceState        = "d8_license_compliance_state"
	D8LicenseLicensed               = "d8_license_licensed"
	D8LicenseLimit                  = "d8_license_limit"
	D8LicenseConsumption            = "d8_license_consumption"
	D8LicenseNodes                  = "d8_license_nodes"
	D8LicenseUnlicensedVCPU         = "d8_license_unlicensed_vcpu"
	D8LicenseKeyExpiresInSeconds    = "d8_license_key_expires_in_seconds"
	D8LicenseOverLimitSeconds       = "d8_license_over_limit_seconds"
	D8LicenseRecords                = "d8_license_records"
	D8LicenseRejectedKeys           = "d8_license_rejected_keys"
	D8LicenseRecordActive           = "d8_license_record_active"
	D8LicenseRecordAccepted         = "d8_license_record_accepted"
	D8LicenseRecordGrant            = "d8_license_record_grant"
	D8LicenseRecordExpiresInSeconds = "d8_license_record_expires_in_seconds"
	D8LicenseClusterKeyValid        = "d8_license_cluster_key_valid"

	ModulePullSecondsTotal     = "deckhouse_module_pull_seconds_total"
	ModuleSizeBytesTotal       = "deckhouse_module_size_bytes_total"
	ModuleUpdatePolicyNotFound = "deckhouse_module_update_policy_not_found"
	ModuleConfigurationError   = "deckhouse_module_configuration_error"

	// ============================================================================
	// Application Metrics
	// ============================================================================
	// ApplicationMaintenance is 1 while an application is in maintenance.
	ApplicationMaintenance = "deckhouse_application_maintenance"

	// ApplicationAutoscalerMissing is 1 for each range of an application's resource
	// requests that no autoscaler applies, so it falls back to fixed values; the
	// ApplicationHorizontalPodAutoscalerMissing and ApplicationVerticalPodAutoscalerMissing
	// alerts fire on it.
	ApplicationAutoscalerMissing = "deckhouse_application_autoscaler_missing"
	// ApplicationAutoscalerPinned is 1 for each fixed value of an application's resource
	// requests that an autoscaler scales, so the autoscaler is pinned to it; the
	// ApplicationHorizontalPodAutoscalerPinned and ApplicationVerticalPodAutoscalerPinned
	// alerts fire on it.
	ApplicationAutoscalerPinned = "deckhouse_application_autoscaler_pinned"

	// ============================================================================
	// Module Installer Metrics
	// ============================================================================
	// Module image downloads interrupted while the erofs image was built from them
	D8ModuleImageDownloadInterrupted = "d8_module_image_download_interrupted"
)

// ============================================================================
// Metric Groups
// ============================================================================
const (
	MigratedModuleNotFoundGroup      = "migrated_module_not_found"
	MigratedModuleNotDownloadedGroup = "migrated_module_not_downloaded"
	D8Updating                       = "d8_updating"
	D8ModuleUpdatingGroup            = "d8_module_updating_group"
	ModuleReleaseGroup               = "module_release_group"
	// LicensingGroup holds every licensing gauge, so that a series for a record
	// or a resource that disappeared from the policy expires with the group
	// instead of being exported forever at its last value.
	LicensingGroup = "d8_licensing"
)

// Prefix is what every deckhouse-controller metric name starts with; the libraries' "{PREFIX}"
// placeholders resolve to it.
const Prefix = "deckhouse_"

// Group templates for dynamic metric names using fmt.Sprintf
const (
	ObsoleteConfigMetricGroupTemplate      = "obsoleteVersion_%s"
	ModuleConflictMetricGroupTemplate      = "module_%s_at_conflict"
	ModuleImageDownloadMetricGroupTemplate = "module_%s_image_download"
)

// ModuleReleaseMetricsGroupName returns the unique metrics group name for a module release.
// This is a convenience function to standardize the naming of module release metrics groups in a centralized way.
func ModuleReleaseMetricsGroupName(moduleName, version string) string {
	return ModuleReleaseGroup + moduleName + version
}

// ModuleConfigurationErrorLabels returns standard labels for the ModuleConfigurationError metric.
// This ensures consistent label usage across the codebase and matches the registered metric labels.
func ModuleConfigurationErrorLabels(moduleName, version, errorMsg string) map[string]string {
	return map[string]string{
		LabelModule:  moduleName,
		LabelVersion: version,
		LabelError:   errorMsg,
	}
}

// ============================================================================
// Metric Registration Functions
// ============================================================================

// RegisterDeckhouseControllerMetrics registers all metrics used by deckhouse-controller.
// This function should be called during controller initialization to ensure all metrics
// are available when needed.
func RegisterDeckhouseControllerMetrics(metricStorage metricsstorage.Storage) error {
	if err := registerModuleManagerMetrics(metricStorage); err != nil {
		return fmt.Errorf("register module manager metrics: %w", err)
	}

	if err := registerDeckhouseReleaseMetrics(metricStorage); err != nil {
		return fmt.Errorf("register deckhouse release metrics: %w", err)
	}

	if err := registerModuleControllerMetrics(metricStorage); err != nil {
		return fmt.Errorf("register module controller metrics: %w", err)
	}

	if err := registerLicensingMetrics(metricStorage); err != nil {
		return fmt.Errorf("register licensing metrics: %w", err)
	}

	if err := registerApplicationMetrics(metricStorage); err != nil {
		return fmt.Errorf("register application metrics: %w", err)
	}

	if err := registerModuleInstallerMetrics(metricStorage); err != nil {
		return fmt.Errorf("register module installer metrics: %w", err)
	}

	if err := registerPackageMetrics(metricStorage); err != nil {
		return fmt.Errorf("register package metrics: %w", err)
	}

	return nil
}

// registerLicensingMetrics registers the gauges published by the licensing
// controller. The names are the contract of the licensing alerts.
func registerLicensingMetrics(metricStorage metricsstorage.Storage) error {
	gauges := []struct {
		name   string
		labels []string
		help   string
	}{
		{D8LicenseComplianceState, []string{LabelReason}, "Compliance state of the license policy (0 = Valid, 1 = Warning, 2 = Grace, 3 = Violation, 4 = NoUpdateRight); reason carries the check that produced it, empty while Valid"},
		{D8LicenseLicensed, nil, "Whether the cluster is licensed (1.0 = yes, that is the state is Valid or Warning)"},
		{D8LicenseLimit, []string{LabelResource}, "Current quota of a metric; always a number. servers, vCPU and cores are always exported, 0 when no license record in force names them; any other metric while a record in force names it"},
		{D8LicenseConsumption, []string{LabelResource}, "Consumption of a metric over the licensable nodes"},
		{D8LicenseNodes, []string{LabelBilling}, "Number of nodes by billing group (Server, VCPU, Cores, CoresVCPU, Unlicensed)"},
		{D8LicenseUnlicensedVCPU, nil, "vCPU of the nodes that are not covered by the license"},
		{D8LicenseKeyExpiresInSeconds, nil, "Seconds until the license key expires; the series is absent for a key that never expires"},
		{D8LicenseOverLimitSeconds, nil, "Seconds since the over-limit episode began, 0 outside an episode"},
		{D8LicenseRecords, []string{LabelType, LabelStatus}, "Number of license records by type and status (accepted or the rejection reason)"},
		{D8LicenseRejectedKeys, nil, "Number of installed license keys rejected as a whole: bad signature, malformed, wrong type or unsupported version; they carry no records"},
		{D8LicenseRecordActive, []string{LabelRecordID, LabelLicense}, "Whether a license record contributes to the policy right now (1.0 = yes)"},
		{D8LicenseRecordAccepted, []string{LabelRecordID, LabelLicense}, "Whether a license record passed every check (1.0 = yes)"},
		{D8LicenseRecordGrant, []string{LabelRecordID, LabelLicense, LabelResource}, "Quota a single license record grants for a metric it names; always a number"},
		{D8LicenseRecordExpiresInSeconds, []string{LabelRecordID, LabelLicense}, "Seconds until an active license record expires"},
		{D8LicenseClusterKeyValid, nil, "Whether the Secret d8-system/cluster-key holds a usable cluster key (1.0 = yes); without one the policy is still computed, but the cluster data file is not rebuilt and records bound to the cluster key are not accepted"},
	}

	for _, g := range gauges {
		if _, err := metricStorage.RegisterGauge(g.name, g.labels, options.WithHelp(g.help)); err != nil {
			return fmt.Errorf("failed to register %s: %w", g.name, err)
		}
	}

	return nil
}

// registerModuleManagerMetrics registers metrics related to module management,
// including experimental modules, migrations, and deprecation tracking.
func registerModuleManagerMetrics(metricStorage metricsstorage.Storage) error {
	// Register module manager metrics
	moduleLabels := []string{LabelModule}

	// Register experimental modules allowed metric (global setting)
	_, err := metricStorage.RegisterGauge(
		WrapTelemetryMetric(ExperimentalModulesAreAllowedMetricName),
		moduleLabels,
		options.WithHelp("Gauge indicating whether experimental modules are allowed (0.0 = disabled, 1.0 = enabled)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ExperimentalModulesAreAllowedMetricName, err)
	}

	// Register per-module experimental and deprecated metrics
	_, err = metricStorage.RegisterGauge(
		WrapTelemetryMetric(ExperimentalModuleIsEnabled),
		moduleLabels,
		options.WithHelp("Gauge indicating whether a specific experimental module is enabled (0.0 = disabled, 1.0 = enabled)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ExperimentalModuleIsEnabled, err)
	}

	_, err = metricStorage.RegisterGauge(
		WrapTelemetryMetric(DeprecatedModuleIsEnabled),
		moduleLabels,
		options.WithHelp("Gauge indicating whether a specific deprecated module is enabled (0.0 = disabled, 1.0 = enabled)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", DeprecatedModuleIsEnabled, err)
	}

	// Register migrated module metric
	_, err = metricStorage.RegisterGauge(
		MigratedModuleNotFoundMetricName,
		moduleLabels,
		options.WithHelp("Gauge indicating migrated modules that were not found during startup (1.0 = not found)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", MigratedModuleNotFoundMetricName, err)
	}

	// Register migrated module not-downloaded metric. Unlike the not-found metric,
	// this tracks the transient case where the module is offered by a ModuleSource
	// but has not been pre-staged on the filesystem yet.
	_, err = metricStorage.RegisterGauge(
		MigratedModuleNotDownloadedMetricName,
		moduleLabels,
		options.WithHelp("Gauge indicating migrated modules that are available in a ModuleSource but not downloaded yet (1.0 = not downloaded)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", MigratedModuleNotDownloadedMetricName, err)
	}

	return nil
}

// registerDeckhouseReleaseMetrics registers metrics for Deckhouse release operations,
// including registry checks, image digest validation, and update status tracking.
func registerDeckhouseReleaseMetrics(metricStorage metricsstorage.Storage) error {
	// Register registry check counters
	// These counters are incremented during registry operations
	_, err := metricStorage.RegisterCounter(
		DeckhouseRegistryCheckTotal,
		[]string{},
		options.WithHelp("Counter of total registry connectivity checks performed"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", DeckhouseRegistryCheckTotal, err)
	}

	_, err = metricStorage.RegisterCounter(
		DeckhouseKubeImageDigestCheckTotal,
		[]string{},
		options.WithHelp("Counter of total Kubernetes image digest checks performed"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", DeckhouseKubeImageDigestCheckTotal, err)
	}

	_, err = metricStorage.RegisterCounter(
		DeckhouseRegistryCheckErrorsTotal,
		[]string{},
		options.WithHelp("Counter of failed registry connectivity checks"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", DeckhouseRegistryCheckErrorsTotal, err)
	}

	_, err = metricStorage.RegisterCounter(
		DeckhouseKubeImageDigestCheckSuccess,
		[]string{},
		options.WithHelp("Counter of successful Kubernetes image digest checks"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", DeckhouseKubeImageDigestCheckSuccess, err)
	}

	// Register update status gauges
	// These gauges are managed via grouped metrics and are set during release operations
	releaseLabels := []string{LabelDeployingRelease}

	_, err = metricStorage.RegisterGauge(
		D8IsUpdating,
		releaseLabels,
		options.WithHelp("Gauge indicating whether Deckhouse is currently updating (1.0 = updating)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8IsUpdating, err)
	}

	_, err = metricStorage.RegisterGauge(
		D8UpdatingIsFailed,
		releaseLabels,
		options.WithHelp("Gauge indicating whether Deckhouse update has failed (1.0 = failed, 0.0 = not failed)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8UpdatingIsFailed, err)
	}

	return nil
}

// registerModuleControllerMetrics registers metrics for module controllers,
// including config, source, and release controller metrics.
func registerModuleControllerMetrics(metricStorage metricsstorage.Storage) error {
	for _, g := range []struct{ name, help string }{
		{D8ModuleDevTagResolutionFailed, "Whether the last registry lookup of the module dev tag failed"},
		{D8ModuleAllowedToDisable, "Whether the module carries the disable confirmation annotation"},
		{D8ModuleSettingsVersionObsolete, "Latest settings schema version when the stored module settings are obsolete, otherwise zero"},
		{D8ModuleTargetUnavailable, "Whether the selected module version is missing, draft or has a metadata error"},
		{D8ModuleDeprecated, "Whether the enabled module is deprecated"},
		{D8ModuleUpdateChannelUnreachable, "Whether the module update path falls short of its release channel"},
	} {
		if _, err := metricStorage.RegisterGauge(g.name, []string{LabelModule}, options.WithHelp(g.help)); err != nil {
			return fmt.Errorf("register %s: %w", g.name, err)
		}
	}
	// Define common labels for module controller metrics
	moduleLabels := []string{LabelModule, LabelSource}
	configLabels := []string{LabelModule}

	// Register counter for module operations
	// Note: These metrics use deckhouse_ placeholder which is replaced by metrics storage
	_, err := metricStorage.RegisterCounter(
		ModuleUpdatePolicyNotFound,
		moduleLabels,
		options.WithHelp("Counter of modules that do not have an update policy configured"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ModuleUpdatePolicyNotFound, err)
	}

	// Register gauges for module status tracking
	_, err = metricStorage.RegisterGauge(
		ModulePullSecondsTotal,
		moduleLabels,
		options.WithHelp("Gauge showing the duration in seconds for pulling a module release"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ModulePullSecondsTotal, err)
	}

	_, err = metricStorage.RegisterGauge(
		ModuleSizeBytesTotal,
		moduleLabels,
		options.WithHelp("Gauge showing the size in bytes of a module release"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ModuleSizeBytesTotal, err)
	}

	// ModuleConfigurationError uses different labels than other module metrics
	// because it tracks configuration errors per module version, not per source
	moduleConfigErrorLabels := []string{LabelModule, LabelVersion, LabelError}
	_, err = metricStorage.RegisterGauge(
		ModuleConfigurationError,
		moduleConfigErrorLabels,
		options.WithHelp("Gauge indicating module configuration errors (1.0 = error present, 0.0 = no error)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ModuleConfigurationError, err)
	}

	// Register module config controller metrics
	_, err = metricStorage.RegisterGauge(
		D8ModuleConfigObsoleteVersion,
		configLabels,
		options.WithHelp("Gauge indicating modules with obsolete configuration versions (1.0 = obsolete)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8ModuleConfigObsoleteVersion, err)
	}

	_, err = metricStorage.RegisterGauge(
		D8ModuleAtConflict,
		configLabels,
		options.WithHelp("Gauge indicating modules that are in conflict state (1.0 = conflict present)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8ModuleAtConflict, err)
	}

	_, err = metricStorage.RegisterGauge(
		D8ModuleConfigAllowedToDisable,
		configLabels,
		options.WithHelp("Gauge indicating whether a module configuration is allowed to be disabled (1.0 = allowed, 0.0 = not allowed)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8ModuleConfigAllowedToDisable, err)
	}

	// Register module source controller metrics
	_, err = metricStorage.RegisterGauge(
		D8ModuleUpdatingModuleIsNotValid,
		configLabels,
		options.WithHelp("Gauge indicating modules that are updating but not in valid state (1.0 = invalid)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8ModuleUpdatingModuleIsNotValid, err)
	}

	_, err = metricStorage.RegisterGauge(
		D8ModuleUpdatingBrokenSequence,
		configLabels,
		options.WithHelp("Gauge indicating modules with broken update sequence (1.0 = broken sequence)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8ModuleUpdatingBrokenSequence, err)
	}

	return nil
}

// registerApplicationMetrics registers the metrics the package engine publishes about
// applications.
func registerApplicationMetrics(metricStorage metricsstorage.Storage) error {
	_, err := metricStorage.RegisterGauge(
		ApplicationMaintenance,
		[]string{LabelApplicationNamespace, LabelName, LabelState},
		options.WithHelp("Gauge indicating an application in maintenance mode (1.0 = in maintenance)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ApplicationMaintenance, err)
	}

	autoscalerLabels := []string{LabelApplicationNamespace, LabelName, LabelKind, LabelWorkload, LabelContainer, LabelResource, LabelAutoscaler}

	_, err = metricStorage.RegisterGauge(
		ApplicationAutoscalerMissing,
		autoscalerLabels,
		options.WithHelp("Gauge indicating a resource range of an application that no autoscaler applies, so it falls back to fixed values (1.0 = falls back)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ApplicationAutoscalerMissing, err)
	}

	_, err = metricStorage.RegisterGauge(
		ApplicationAutoscalerPinned,
		autoscalerLabels,
		options.WithHelp("Gauge indicating a fixed resource value of an application that an autoscaler scales, so the autoscaler is pinned to it (1.0 = pinned)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", ApplicationAutoscalerPinned, err)
	}

	return nil
}

// registerModuleInstallerMetrics registers metrics for putting module images on the filesystem.
func registerModuleInstallerMetrics(metricStorage metricsstorage.Storage) error {
	_, err := metricStorage.RegisterGauge(
		D8ModuleImageDownloadInterrupted,
		[]string{LabelModule, LabelVersion},
		options.WithHelp("Gauge indicating modules whose image download was interrupted while the erofs image was built (1.0 = interrupted)"),
	)
	if err != nil {
		return fmt.Errorf("failed to register %s: %w", D8ModuleImageDownloadInterrupted, err)
	}

	return nil
}

// ============================================================================
// Utility Functions
// ============================================================================

// WrapTelemetryMetric wraps a metric name with telemetry for consistent usage.
// This is a convenience function to standardize telemetry wrapping across the codebase.
func WrapTelemetryMetric(metricName string) string {
	return telemetry.WrapName(metricName)
}
