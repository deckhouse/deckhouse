// Copyright 2021 Flant JSC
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

package converge

import (
	"context"
	"fmt"
	"net/http"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/client-go/kubernetes"

	kuberbacauth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"

	convergectx "github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/context"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/tomb"
)

type AutoConverger struct {
	runner *runner
	params AutoConvergerParams
}

type AutoConvergerParams struct {
	ListenAddress string
	CheckInterval time.Duration
	TmpDir        string
}

func NewAutoConverger(runner *runner, params AutoConvergerParams) *AutoConverger {
	return &AutoConverger{
		params: params,
		runner: runner,
	}
}

func (c *AutoConverger) Start(ctx *convergectx.Context) error {
	defer dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Stopping autoconverger completely")

	dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Start exporter")
	dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), fmt.Sprint("Address: ", c.params.ListenAddress))
	dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), fmt.Sprint("Check interval: ", c.params.CheckInterval))

	// channels to stop converge loop
	shutdownAllCh := make(chan struct{})
	doneCh := make(chan struct{})

	reviewClient, err := ctx.KubeClientCtx(ctx.Ctx())
	if err != nil {
		return fmt.Errorf("build metrics review client: %w", err)
	}

	handler, err := c.getHTTPHandler(reviewClient)
	if err != nil {
		return fmt.Errorf("configure metrics authentication: %w", err)
	}

	serverCtx, stopServer := context.WithCancel(context.Background())
	defer stopServer()

	serverStopped := make(chan struct{})

	tomb.RegisterOnShutdown("Stop auto-converger loop and HTTPS server", func() {
		close(shutdownAllCh)
		<-doneCh

		stopServer()
		<-serverStopped
	})

	go c.convergerLoop(ctx, shutdownAllCh, doneCh)

	err = kuberbacauth.ListenAndServeTLS(serverCtx, kuberbacauth.ServerConfig{
		Address: c.params.ListenAddress,
		Handler: handler,
	})

	close(serverStopped)

	if err != nil {
		return fmt.Errorf("serve auto-converger metrics: %w", err)
	}

	return nil
}

func (c *AutoConverger) convergerLoop(ctx *convergectx.Context, shutdownCh <-chan struct{}, doneCh chan<- struct{}) {
	clearTmp := cache.NewTmpCleaner(cache.ClearTmpParams{
		IsDebug:         false, // always clear in autoconverger
		RemoveTombStone: true,
		TmpDir:          c.params.TmpDir,
		DefaultTmpDir:   c.params.TmpDir, // do not remove root tmp dir
	})

	c.runConverge(ctx, clearTmp)

	ticker := time.NewTicker(c.params.CheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			c.runConverge(ctx, clearTmp)
		case <-shutdownCh:
			doneCh <- struct{}{}
			return
		}
	}
}

func (c *AutoConverger) getHTTPHandler(client kubernetes.Interface) (http.Handler, error) {
	middleware, err := kuberbacauth.New(client, kuberbacauth.Config{
		Rules: []kuberbacauth.Rule{{
			Path: "/",
			ResourceAttributes: kuberbacauth.ResourceAttributes{
				Namespace:   "d8-system",
				APIGroup:    "apps",
				APIVersion:  "v1",
				Resource:    "deployments",
				Subresource: "prometheus-metrics",
				Name:        "terraform-auto-converger",
			},
		}},
		ExcludePaths: []string{"/healthz"},
	})
	if err != nil {
		return nil, err
	}

	indexPageContent := fmt.Sprintf(`<html>
             <head><title>CandI Auto converge</title></head>
             <body>
             <h1>CandI Auto converge terraform state every %s</h1>
             </body>
             </html>`, c.params.CheckInterval.String())

	router := http.NewServeMux()
	router.Handle("/metrics", promhttp.Handler())
	router.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	router.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(indexPageContent))
	})

	return middleware.Handler(router), nil
}

func (c *AutoConverger) runConverge(ctx *convergectx.Context, tmpCleaner cache.TmpCleaner) {
	dhlog.FromContext(ctx.Ctx()).InfoContext(ctx.Ctx(), "Start next converge")

	// The Context is reused across ticks; re-read the live cluster config so
	// operator changes between runs are not masked by the per-run memoisation.
	ctx.ReloadMetaConfig()

	metaConfig, err := ctx.MetaConfig()
	if err != nil {
		dhlog.FromContext(ctx.Ctx()).ErrorContext(ctx.Ctx(), fmt.Sprintf("Cannot get meta config: %v", err))
		return
	}

	provider, err := ctx.ProviderGetter()(ctx.Ctx(), metaConfig)
	if err != nil {
		dhlog.FromContext(ctx.Ctx()).ErrorContext(ctx.Ctx(), fmt.Sprintf("Cannot get provider: %v", err))
		return
	}

	defer func() {
		err = provider.Cleanup()
		if err != nil {
			dhlog.FromContext(ctx.Ctx()).ErrorContext(ctx.Ctx(), fmt.Sprintf("Cannot cleanup provider: %v", err))
			// do not return if error clean whole tmp dir
		}

		tmpCleaner.Cleanup()
	}()

	err = c.runner.RunConverge(ctx)
	if err != nil {
		dhlog.FromContext(ctx.Ctx()).ErrorContext(ctx.Ctx(), fmt.Sprintf("Converge error: %v", err))
	}
}
