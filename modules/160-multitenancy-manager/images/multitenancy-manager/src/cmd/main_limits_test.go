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

package main

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"

	"controller/internal/helm"
)

func TestProjectLimits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		want helm.Limits
	}{
		{name: "defaults", want: helm.Limits{Workers: 4, QPS: 40, Burst: 80}},
		{
			name: "set",
			env:  map[string]string{projectWorkersEnv: "8", helmQPSEnv: "60", helmBurstEnv: "100"},
			want: helm.Limits{Workers: 8, QPS: 60, Burst: 100},
		},
		{
			name: "a QPS without a burst gets twice the QPS",
			env:  map[string]string{helmQPSEnv: "30"},
			want: helm.Limits{Workers: 4, QPS: 30, Burst: 60},
		},
		{
			name: "not numbers fall back to the defaults",
			env:  map[string]string{projectWorkersEnv: "four", helmQPSEnv: "1e3", helmBurstEnv: " 80"},
			want: helm.Limits{Workers: 4, QPS: 40, Burst: 80},
		},
		{
			name: "out of range is held at the bound",
			env:  map[string]string{projectWorkersEnv: "0", helmQPSEnv: "1000", helmBurstEnv: "100000"},
			want: helm.Limits{Workers: 1, QPS: 200, Burst: 400},
		},
		{
			name: "the floor of QPS and a burst under the QPS",
			env:  map[string]string{projectWorkersEnv: "64", helmQPSEnv: "1", helmBurstEnv: "1"},
			want: helm.Limits{Workers: 16, QPS: 5, Burst: 5},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := projectLimits(func(name string) string { return tt.env[name] }, logr.Discard())
			assert.Equal(t, tt.want, got)
		})
	}
}
