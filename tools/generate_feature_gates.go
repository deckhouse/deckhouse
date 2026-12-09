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

package main

//go:generate go run ./feature_gates_generator/ -input=../modules/040-control-plane-manager/feature_gates_map.yml -output-py=../modules/040-control-plane-manager/webhooks/validating/feature_gates_generated.py -output-go=../go_lib/controlplane/featuregates/feature_gates_generated.go
