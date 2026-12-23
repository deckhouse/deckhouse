// Copyright 2024 Flant JSC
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

package credentials

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	toolsWatch "k8s.io/client-go/tools/watch"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/registry"
	"github.com/deckhouse/deckhouse/pkg/log"
)

var _ registry.ClientConfigGetter = (*Watcher)(nil)

type Watcher struct {
	k8sClient                     *kubernetes.Clientset
	k8sDynamicClient              dynamic.Interface
	packageRepositoryClient       ctrlclient.Client
	registrySecretDiscoveryPeriod time.Duration
	sync.RWMutex
	registryClientConfigs map[string]*registry.ClientConfig
	logger                *log.Logger

	// The cluster's own registry, held as an input rather than written straight into the map above,
	// so that the keys it owns can be withdrawn when it changes. See applyClusterRegistry.
	fromRegistrySecret *registry.ClientConfig

	// The cluster's own registry once it pulls through the node agent, which is then the only answer:
	// see applyClusterRegistry for why the secret is not consulted at all while this is set.
	fromImageAddress *registry.ClientConfig

	// How to read the cluster's own STORE, from the secret the module renders only where a store runs.
	// Used while this node has no agent to fetch through — see storeAuthority for why that window
	// exists and why the installer's secret cannot serve in it.
	fromStoreSecret *registry.ClientConfig

	// clusterRegistryKeys are the keys the derivation currently owns, so that they can be withdrawn
	// when the authority changes. Without this, switching from the installer's registry to the store
	// would leave the previous repository behind as a key nothing serves.
	clusterRegistryKeys []string

	dynamicSourceKeys        []string
	moduleSourceConfigs      map[string]*registry.ClientConfig
	packageRepositoryConfigs map[string]*registry.ClientConfig
}

func NewWatcher(
	k8sClient *kubernetes.Clientset,
	k8sDynamicClient dynamic.Interface,
	packageRepositoryClient ctrlclient.Client,
	registrySecretDiscoveryPeriod time.Duration,
	logger *log.Logger,
) *Watcher {
	return &Watcher{
		k8sClient:                     k8sClient,
		k8sDynamicClient:              k8sDynamicClient,
		packageRepositoryClient:       packageRepositoryClient,
		registrySecretDiscoveryPeriod: registrySecretDiscoveryPeriod,
		registryClientConfigs:         make(map[string]*registry.ClientConfig),
		moduleSourceConfigs:           make(map[string]*registry.ClientConfig),
		packageRepositoryConfigs:      make(map[string]*registry.ClientConfig),
		logger:                        logger,
	}
}

// Get is the configuration for fetching from a repository — as dialled, not as recorded.
//
// The translation happens here, at the one place that has to dial, and nowhere else. Everything the
// cluster writes down names `registry.d8-system.svc:5001`, because a recorded address is read by more
// than one party and the agent's loopback belongs in none of them. But this process fetches, and on a
// node where the module manages the pull path the way to fetch is through the agent: it holds the
// credentials for whatever is behind it — the in-cluster store, an upstream — and asks the caller for
// none.
//
// This replaces reading the store's own access secret. That worked, and it was the wrong layer: it
// gave this client credentials for one particular backend, when the point of the agent is that a
// client on a node needs no credentials and no knowledge of which backend answers.
func (w *Watcher) Get(repository string) (*registry.ClientConfig, error) {
	w.RLock()
	defer w.RUnlock()

	clientConfig, ok := w.registryClientConfigs[repository]
	if !ok {
		return nil, fmt.Errorf("registry client config for repository '%s' not found", repository)
	}

	if clientConfig.SkipSignatureCheck {
		if defaultConfig := w.registryClientConfigs[registry.DefaultRepository]; defaultConfig != nil {
			host, _, _ := strings.Cut(defaultConfig.Repository, "/")
			if repository == defaultConfig.Repository || repository == host {
				local := *clientConfig
				local.SkipSignatureCheck = false
				clientConfig = &local
			}
		}
	}

	dialled := throughTheAgent(clientConfig, agentAuthority)
	if dialled != clientConfig {
		return dialled, nil
	}

	// No agent on this node yet — the window the agent's own installation happens in, since the agent is
	// installed from a package fetched through here. The cluster's own store is how that window is
	// crossed: its address, its authority, its read-only account, and nothing that leaves the cluster.
	//
	// Its address as dialled, storageHost, which differs from the recorded one in the port: the
	// recorded `:5001` is the agent's, and the agent is what is missing. The account travels as a plain
	// `auth` value rather than a docker config, so it is not looked up by host and needs no entry for
	// the name dialled.
	//
	// Only for the repository the store serves. A ModuleSource brought its own address and its own
	// credentials, and the store's account authorizes nothing there.
	if w.fromStoreSecret != nil && servedByTheAgent(clientConfig.Repository) {
		return w.fromStoreSecret, nil
	}

	// And nothing after those two, which is the design rather than a gap.
	//
	// There was a third path here — a seed read out of `registry-bashible-config`, fetching from the
	// UPSTREAM with the credentials nodes are told. It existed because on a cache-less cluster there is
	// no store to read and the agent is what this very fetch installs, so a worker could not be given
	// the package that would have made it a node. That circle is now cut where it is actually closed:
	// the installer puts the agent on the first master over its own tunnel, and every node after that
	// fetches through the proxy beside that agent.
	//
	// Removing it also removes the one place credentials reached an upstream from here, which is the
	// rule this implementation is built on: an upstream is the agent's business, and a client on a node
	// needs no credentials at all.
	//
	// For a repository under the recorded in-cluster address this answer cannot be fetched from: the
	// recorded `:5001` resolves to the masters' node addresses, where nothing listens on that port. A
	// `connection refused` to `<master>:5001` therefore means neither an agent nor the store access
	// secret is here yet, not a store on the wrong port. It is still the answer rather than an error:
	// with neither source the recorded configuration is returned unchanged, which is what
	// TestWithNoAgentAndNoStoreNothingIsSubstituted pins.
	return clientConfig, nil
}

// repositoryKeys are the map keys one authority for the cluster's own registry installs.
//
// Three of them, matching what the proxy is asked for: the default repository, which is what a node
// bootstrapping asks for by name, the full repository, and the bare host.
func repositoryKeys(config *registry.ClientConfig) []string {
	return []string{
		registry.DefaultRepository,
		config.Repository,
		strings.Split(config.Repository, "/")[0],
	}
}

// rewatchPeriod is how soon a watch that has stopped is started again.
//
// A RetryWatcher re-establishes a dropped connection by itself, but not a refused one: on 401 or 403
// it passes the API server's Status on as an error event and stops for good. An API server answers
// 403 to every client for a few seconds after it restarts, until its authorizer has read RBAC (job
// 9013941: kubernetes-admin was refused at the same second as this proxy). Left stopped, a watch would
// not see a change of its object until the pod restarted.
var rewatchPeriod = 5 * time.Second

func (w *Watcher) Watch(ctx context.Context) {
	var wg sync.WaitGroup

	for _, follow := range []func(context.Context){
		w.watchSecret,
		w.watchImageAddress,
		w.watchStore,
		w.watchModuleSources,
		w.watchPackageRepositories,
	} {
		wg.Go(func() {
			wait.UntilWithContext(ctx, follow, rewatchPeriod)
		})
	}

	wg.Wait()
}

// eventError is the error a watch event carries instead of an object: on 401 or 403 the RetryWatcher
// passes the API server's Status on as an event of type Error.
func eventError(event watch.Event) error {
	if event.Type != watch.Error {
		return nil
	}

	return fmt.Errorf("watch: %w", apierrors.FromObject(event.Object))
}

// watchStore follows how to read the cluster's own store, for the window in which this node has no
// agent to fetch through. See storeAuthority.
func (w *Watcher) watchStore(ctx context.Context) {
	// The context comes from the retry watcher rather than from the closure: `WatchFunc` is deprecated
	// in favour of `WatchFuncWithContext`, and the point of the replacement is that a re-established
	// watch is cancelled by the caller that re-established it.
	watchFunc := func(ctx context.Context, _ metav1.ListOptions) (watch.Interface, error) {
		return w.k8sClient.CoreV1().Secrets("d8-system").Watch(ctx, metav1.ListOptions{
			FieldSelector: fields.OneTermEqualSelector("metadata.name", storeAccessSecret).String(),
		})
	}

	storeWatcher, err := toolsWatch.NewRetryWatcherWithContext(ctx, "1",
		&cache.ListWatch{WatchFuncWithContext: watchFunc})
	if err != nil {
		w.logger.Error("Watch the store access secret", log.Err(err))
		return
	}
	defer storeWatcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-storeWatcher.Done():
			return
		case event, ok := <-storeWatcher.ResultChan():
			if !ok {
				return
			}
			w.processStoreEvent(event)
		}
	}
}

func (w *Watcher) processStoreEvent(secretEvent watch.Event) {
	secret, ok := secretEvent.Object.(*v1.Secret)
	if !ok {
		return
	}

	w.Lock()
	defer w.Unlock()

	switch secretEvent.Type {
	case watch.Added, watch.Modified:
		// The store as dialled, at the port its replicas serve on, and not the recorded address: this
		// answer is used only where there is no agent, and the recorded `:5001` is the agent's port.
		// While the Service was headless the name resolved to the masters' node addresses, where the
		// agent listens on the loopback only — the recorded address was refused on every master
		// (job 8069309: `dial tcp <master>:5001: connect: connection refused`, the agent never
		// installed, no node joined). Get still matches requests by the recorded address; only what it
		// returns names this one.
		authority := storeAuthority(secret.Data, storeRepository)
		w.fromStoreSecret = authority
		if authority != nil {
			w.logger.Info("the in-cluster store can be read directly while a node has no agent",
				slog.String("repo", authority.Repository))
		} else {
			// Said out loud: a secret that exists but cannot be used is indistinguishable from an absent
			// one in behaviour, and only one of the two is worth investigating.
			w.logger.Info("the store access secret is present but incomplete, so it will not be used")
		}

	case watch.Deleted:
		w.fromStoreSecret = nil
	}
}

func (w *Watcher) watchSecret(ctx context.Context) {
	watchFunc := func(ctx context.Context, _ metav1.ListOptions) (watch.Interface, error) {
		// Get the deckhouse-registry secret
		return w.k8sClient.CoreV1().Secrets("d8-system").Watch(ctx, metav1.ListOptions{
			FieldSelector: fields.OneTermEqualSelector("metadata.name", "deckhouse-registry").String(),
		})
	}

	secretWatcher, err := toolsWatch.NewRetryWatcherWithContext(ctx, "1",
		&cache.ListWatch{WatchFuncWithContext: watchFunc})
	if err != nil {
		w.logger.Error("Watch secrets", log.Err(err))
		return
	}
	defer secretWatcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-secretWatcher.Done():
			return
		case event, ok := <-secretWatcher.ResultChan():
			if !ok {
				return
			}

			err = w.processSecretEvent(event)
			if err != nil {
				w.logger.Error("Process secret event", log.Err(err))
			}
		}
	}
}

func (w *Watcher) processSecretEvent(secretEvent watch.Event) error {
	if err := eventError(secretEvent); err != nil {
		return err
	}

	secret, ok := secretEvent.Object.(*v1.Secret)
	if !ok {
		return fmt.Errorf("unexpected object %T in a %s event", secretEvent.Object, secretEvent.Type)
	}

	var input registrySecretData
	input.FromSecretData(secret.Data)

	registryConfig, err := input.toClientConfig()
	if err != nil {
		return err
	}

	switch secretEvent.Type {
	case watch.Added, watch.Modified:
		w.Lock()
		defer w.Unlock()

		w.logger.Info(
			"the cluster registry secret names a repository",
			slog.String("repo", registryConfig.Repository),
		)
		w.fromRegistrySecret = registryConfig
		w.applyClusterRegistry()

	case watch.Deleted:
		w.Lock()
		defer w.Unlock()

		w.logger.Info(
			"the cluster registry secret is gone",
			slog.String("repo", registryConfig.Repository),
		)
		w.fromRegistrySecret = nil
		w.applyClusterRegistry()
	}

	return nil
}

// watchImageAddress follows the registry module's record that the cluster pulls through the agent.
func (w *Watcher) watchImageAddress(ctx context.Context) {
	watchFunc := func(ctx context.Context, _ metav1.ListOptions) (watch.Interface, error) {
		return w.k8sClient.CoreV1().ConfigMaps("d8-system").Watch(ctx, metav1.ListOptions{
			FieldSelector: fields.OneTermEqualSelector("metadata.name", imageAddressConfigMap).String(),
		})
	}

	addressWatcher, err := toolsWatch.NewRetryWatcherWithContext(ctx, "1",
		&cache.ListWatch{WatchFuncWithContext: watchFunc})
	if err != nil {
		w.logger.Error("Watch the image address", log.Err(err))
		return
	}
	defer addressWatcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-addressWatcher.Done():
			return
		case event, ok := <-addressWatcher.ResultChan():
			if !ok {
				return
			}
			w.processImageAddressEvent(event)
		}
	}
}

func (w *Watcher) processImageAddressEvent(event watch.Event) {
	configMap, ok := event.Object.(*v1.ConfigMap)
	if !ok {
		return
	}

	w.Lock()
	defer w.Unlock()

	switch event.Type {
	case watch.Added, watch.Modified:
		w.fromImageAddress = imageAddressRegistry(configMap.Data[imageAddressKey])
		if w.fromImageAddress != nil {
			w.logger.Info("the cluster pulls through the node agent, so its registry is the in-cluster one",
				slog.String("repo", w.fromImageAddress.Repository))
		}
	case watch.Deleted:
		w.logger.Info("the cluster no longer pulls through the node agent")
		w.fromImageAddress = nil
	}
	w.applyClusterRegistry()
}

// imageAddressRegistry is the cluster's own registry as the image address names it: the in-cluster
// address, and nothing to authenticate with, because Get turns it into the agent and the agent asks
// for no credentials.
func imageAddressRegistry(base string) *registry.ClientConfig {
	base = strings.Trim(base, "/")
	if base == "" {
		return nil
	}
	return &registry.ClientConfig{Repository: base, Scheme: agentScheme}
}

// applyClusterRegistry installs the cluster's own registry under the keys it is asked for.
//
// The image address wins over the secret whenever it is there, and the secret is not read at all
// then. On a cluster that pulls through the agent the secret is at best a copy of the same answer,
// rendered by another module out of values the registry module does not own; at worst it names the
// upstream with the upstream's account — which it did while a second master was joining, and every
// package fetched in that window went to the upstream past the agent on this very node.
//
// Kept as a derivation rather than written straight into the map from the watch, because the keys it
// owns have to be withdrawn when the address changes: on a cluster that moves from one registry to
// another, a key left behind answers for a repository nobody pulls from any more — with credentials
// that may since have been revoked.
//
// What is stored is the registry AS RECORDED. Turning that into something dialable happens on the
// way out, in Get, for the same reason the Deckhouse controller does it at the point of dialling: the
// loopback address is node-local, and belongs in nothing that is written down.
//
// Callers hold the write lock.
func (w *Watcher) applyClusterRegistry() {
	w.rebuildRegistryClientConfigs()
}

// rebuildRegistryClientConfigs derives w.registryClientConfigs from per-object
// ModuleSource / PackageRepository entries and the cluster registry authority.
// Keeping per-object ownership prevents deleting or modifying one object from
// wiping another source's credentials for the same repository or leaving stale
// repositories behind when an object changes its repo.
//
// Precedence (lowest to highest): PackageRepository < ModuleSource < cluster registry.
// Callers hold the write lock.
func (w *Watcher) rebuildRegistryClientConfigs() {
	if w.registryClientConfigs == nil {
		w.registryClientConfigs = make(map[string]*registry.ClientConfig)
	}
	for _, key := range w.clusterRegistryKeys {
		delete(w.registryClientConfigs, key)
	}
	w.clusterRegistryKeys = nil
	for _, key := range w.dynamicSourceKeys {
		delete(w.registryClientConfigs, key)
	}
	w.dynamicSourceKeys = nil

	seenDynamic := make(map[string]struct{})
	setDynamic := func(cfg *registry.ClientConfig) {
		if cfg == nil || cfg.Repository == "" {
			return
		}
		w.registryClientConfigs[cfg.Repository] = cfg
		if _, ok := seenDynamic[cfg.Repository]; !ok {
			seenDynamic[cfg.Repository] = struct{}{}
			w.dynamicSourceKeys = append(w.dynamicSourceKeys, cfg.Repository)
		}
	}

	for _, name := range sortedConfigNames(w.packageRepositoryConfigs) {
		setDynamic(w.packageRepositoryConfigs[name])
	}
	for _, name := range sortedConfigNames(w.moduleSourceConfigs) {
		setDynamic(w.moduleSourceConfigs[name])
	}

	config := w.fromImageAddress
	if config == nil {
		config = w.fromRegistrySecret
	}
	if config == nil {
		return
	}

	w.clusterRegistryKeys = repositoryKeys(config)
	for _, key := range w.clusterRegistryKeys {
		w.registryClientConfigs[key] = config
	}
}

func sortedConfigNames(m map[string]*registry.ClientConfig) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (w *Watcher) watchModuleSources(ctx context.Context) {
	watchFunc := func(ctx context.Context, _ metav1.ListOptions) (watch.Interface, error) {
		// Get the module sources and their registry credentials
		return w.k8sDynamicClient.Resource(ModuleSourceGVR).Watch(ctx, metav1.ListOptions{})
	}

	moduleSourcesWatcher, err := toolsWatch.NewRetryWatcherWithContext(ctx, "1",
		&cache.ListWatch{WatchFuncWithContext: watchFunc})
	if err != nil {
		w.logger.Error("Watch module sources", log.Err(err))
		return
	}
	defer moduleSourcesWatcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-moduleSourcesWatcher.Done():
			return
		case event, ok := <-moduleSourcesWatcher.ResultChan():
			if !ok {
				return
			}

			err = w.processModuleSourceEvent(event)
			if err != nil {
				w.logger.Error("Process module source event", log.Err(err))
			}
		}
	}
}

func (w *Watcher) processModuleSourceEvent(moduleSourceEvent watch.Event) error {
	if err := eventError(moduleSourceEvent); err != nil {
		return err
	}

	object, ok := moduleSourceEvent.Object.(*unstructured.Unstructured)
	if !ok {
		return fmt.Errorf("unexpected object %T in a %s event", moduleSourceEvent.Object, moduleSourceEvent.Type)
	}

	var moduleSource ModuleSource

	err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &moduleSource)
	if err != nil {
		return fmt.Errorf("unmarshal module source event: %v", err)
	}

	w.logger.Info("event from module source received", slog.String("event", string(moduleSourceEvent.Type)), slog.String("module_source", moduleSource.Name))

	switch moduleSourceEvent.Type {
	case watch.Added, watch.Modified:
		var auth string

		if len(moduleSource.Spec.Registry.DockerCFG) > 0 {
			dc, err := base64.StdEncoding.DecodeString(moduleSource.Spec.Registry.DockerCFG)
			if err != nil {
				return err
			}

			auth, err = dockerConfigToAuth(dc, strings.Split(moduleSource.Spec.Registry.Repo, "/")[0])
			if err != nil {
				return err
			}
		}

		clientConfig := &registry.ClientConfig{
			Repository:         moduleSource.Spec.Registry.Repo,
			Scheme:             moduleSource.Spec.Registry.Scheme,
			CA:                 moduleSource.Spec.Registry.CA,
			Auth:               auth,
			SkipSignatureCheck: true,
		}

		w.Lock()
		if w.moduleSourceConfigs == nil {
			w.moduleSourceConfigs = make(map[string]*registry.ClientConfig)
		}
		w.logger.Info("added registry config for repo", slog.String("repo", moduleSource.Spec.Registry.Repo))
		w.moduleSourceConfigs[moduleSource.Name] = clientConfig
		w.rebuildRegistryClientConfigs()
		w.Unlock()
	case watch.Deleted:
		w.Lock()
		w.logger.Info("deleted registry config for repo", slog.String("repo", moduleSource.Spec.Registry.Repo))
		delete(w.moduleSourceConfigs, moduleSource.Name)
		w.rebuildRegistryClientConfigs()
		w.Unlock()
	}

	return nil
}

func (w *Watcher) watchPackageRepositories(ctx context.Context) {
	watchFunc := func(ctx context.Context, _ metav1.ListOptions) (watch.Interface, error) {
		return w.k8sDynamicClient.Resource(PackageRepositoryGVR).Watch(ctx, metav1.ListOptions{})
	}

	prWatcher, err := toolsWatch.NewRetryWatcherWithContext(ctx, "1",
		&cache.ListWatch{WatchFuncWithContext: watchFunc})
	if err != nil {
		w.logger.Error("Watch package repositories", log.Err(err))
		return
	}
	defer prWatcher.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-prWatcher.Done():
			return
		case event, ok := <-prWatcher.ResultChan():
			if !ok {
				return
			}

			if err := w.processPackageRepositoryEvent(event); err != nil {
				w.logger.Error("Process package repository event", log.Err(err))
			}
		}
	}
}

func (w *Watcher) processPackageRepositoryEvent(prEvent watch.Event) error {
	if err := eventError(prEvent); err != nil {
		return err
	}

	object, ok := prEvent.Object.(*unstructured.Unstructured)
	if !ok {
		return fmt.Errorf("unexpected object %T in a %s event", prEvent.Object, prEvent.Type)
	}

	var pr PackageRepository
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &pr); err != nil {
		return fmt.Errorf("unmarshal package repository event: %w", err)
	}

	repo := strings.TrimSpace(pr.Spec.Registry.Repo)

	w.logger.Info("event from package repository received", slog.String("event", string(prEvent.Type)), slog.String("package_repository", pr.Name))

	switch prEvent.Type {
	case watch.Added, watch.Modified:
		if repo == "" {
			w.Lock()
			delete(w.packageRepositoryConfigs, pr.Name)
			w.rebuildRegistryClientConfigs()
			w.Unlock()
			return nil
		}

		auth, err := resolveRegistryAuth(pr.Spec.Registry)
		if err != nil {
			return err
		}

		clientConfig := &registry.ClientConfig{
			Repository:         repo,
			Scheme:             pr.Spec.Registry.Scheme,
			CA:                 pr.Spec.Registry.CA,
			Auth:               auth,
			SkipSignatureCheck: true,
		}

		w.Lock()
		if w.packageRepositoryConfigs == nil {
			w.packageRepositoryConfigs = make(map[string]*registry.ClientConfig)
		}
		w.logger.Info("added registry config for package repository", slog.String("repo", repo))
		w.packageRepositoryConfigs[pr.Name] = clientConfig
		w.rebuildRegistryClientConfigs()
		w.Unlock()
	case watch.Deleted:
		w.Lock()
		w.logger.Info("deleted registry config for package repository", slog.String("repo", repo))
		delete(w.packageRepositoryConfigs, pr.Name)
		w.rebuildRegistryClientConfigs()
		w.Unlock()
	}

	return nil
}
