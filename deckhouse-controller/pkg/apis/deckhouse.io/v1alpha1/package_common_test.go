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

package v1alpha1_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
)

// TestPackageApplyNow checks the same update range for applications and modules.
func TestPackageApplyNow(t *testing.T) {
	for _, tc := range []struct {
		name, current, target, limit string
		want                         bool
	}{
		{"intermediate", "v0.0.1", "v0.0.2", "v0.0.3", true},
		{"inclusive limit", "v0.0.2", "v0.0.3", "v0.0.3", true},
		{"above limit", "v0.0.1", "v0.0.10", "v0.0.3", false},
		{"unchanged", "v0.0.3", "v0.0.3", "v0.0.3", false},
		{"downgrade", "v0.0.4", "v0.0.3", "v0.0.3", false},
		{"no annotation", "v0.0.1", "v0.0.2", "", false},
		{"invalid limit", "v0.0.1", "v0.0.2", "invalid", false},
		{"no installed version", "", "v0.0.2", "v0.0.2", false},
		{"invalid target", "v0.0.1", "invalid", "v0.0.3", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var app v1alpha1.Application
			var mod v1beta1.Module
			app.Spec.PackageVersion = tc.target
			mod.Spec.PackageVersion = tc.target
			if tc.current != "" {
				app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: tc.current}
				mod.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: tc.current}
			}
			if tc.limit != "" {
				annotations := map[string]string{v1alpha1.PackageAnnotationApplyNow: tc.limit}
				app.Annotations = annotations
				mod.Annotations = annotations
			}

			require.Equal(t, tc.want, app.ApplyNow())
			require.Equal(t, tc.want, mod.ApplyNow())
		})
	}
}

// TestPackageApplyNowAutomaticVersion checks that the planned upgrade takes precedence over spec.
func TestPackageApplyNowAutomaticVersion(t *testing.T) {
	annotations := map[string]string{v1alpha1.PackageAnnotationApplyNow: "v0.0.3"}

	var app v1alpha1.Application
	app.Annotations = annotations
	app.Spec.Update = &v1alpha1.ApplicationUpdate{Mode: "Auto"}
	app.Spec.PackageVersion = "v0.0.1"
	app.Status.CurrentVersion = &v1alpha1.ApplicationStatusVersion{Version: "v0.0.1"}
	app.Status.Update = &v1alpha1.ApplicationStatusUpdate{AutomaticVersion: "v0.0.2"}
	require.True(t, app.ApplyNow())

	var mod v1beta1.Module
	mod.Annotations = annotations
	mod.Spec.Update = &v1beta1.ModuleUpdate{Mode: "Auto"}
	mod.Spec.PackageVersion = "v0.0.1"
	mod.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: "v0.0.1"}
	mod.Status.Update = &v1beta1.ModuleStatusUpdate{AutomaticVersion: "v0.0.2"}
	require.True(t, mod.ApplyNow())
}
