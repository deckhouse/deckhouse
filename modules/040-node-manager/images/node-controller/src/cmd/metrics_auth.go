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
	"fmt"
	"net/http"

	"github.com/go-logr/logr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kuberbacauth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
)

func metricsAuthFilterProvider(cfg *rest.Config, httpClient *http.Client) (metricsserver.Filter, error) {
	client, err := kubernetes.NewForConfigAndClient(cfg, httpClient)
	if err != nil {
		return nil, fmt.Errorf("build metrics review client: %w", err)
	}

	return metricsAuthFilter(client)
}

func metricsAuthFilter(client kubernetes.Interface) (metricsserver.Filter, error) {
	middleware, err := kuberbacauth.New(client, kuberbacauth.Config{
		Rules: []kuberbacauth.Rule{{
			Path: "/",
			ResourceAttributes: kuberbacauth.ResourceAttributes{
				Namespace:   "d8-cloud-instance-manager",
				APIGroup:    "apps",
				APIVersion:  "v1",
				Resource:    "deployments",
				Subresource: "prometheus-metrics",
				Name:        "node-controller",
			},
		}},
		ExcludePaths: []string{"/healthz"},
	})
	if err != nil {
		return nil, fmt.Errorf("configure metrics authentication: %w", err)
	}

	return func(_ logr.Logger, handler http.Handler) (http.Handler, error) {
		return middleware.Handler(handler), nil
	}, nil
}
