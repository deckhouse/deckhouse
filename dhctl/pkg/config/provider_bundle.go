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

package config

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	libdhctlyaml "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/yaml"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config/digests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/providerdir"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/registrydata"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/image"
)

// KubeClientGetter lazily provides a kube client for the target cluster: which module build a
// cluster runs is a property of that cluster, not of the bundle lying in the download dir.
type KubeClientGetter func(ctx context.Context) (*client.KubernetesClient, error)

// bundleRegistryGetter reads the registry to download the provider bundle from, and says where that
// registry came from. A function because one caller parses documents for it and another calls the
// target cluster.
type bundleRegistryGetter func(ctx context.Context) (*image.RegistryConfig, bundleRegistrySource, error)

// bundleRegistrySource is where the registry a provider bundle is pulled from came from. A failed pull
// runs before every preflight check, so its message is all the operator gets, and what they can do
// about it depends on this: fix the configuration they wrote, fix the registry the cluster names, or —
// for an air-gapped cluster whose store lacks the image — bring the bundle from somewhere else.
type bundleRegistrySource int

const (
	// bundleRegistryFromConfig is the registry explicitly supplied in the configuration documents.
	bundleRegistryFromConfig bundleRegistrySource = iota
	bundleRegistryFromDefault
	bundleRegistryFromClusterFallback
	// bundleRegistryFromCluster is the registry the target cluster names: the upstream of its registry
	// module, or deckhouse-registry.
	bundleRegistryFromCluster
	// bundleRegistryFromClusterStore is the cluster's own store, reached through the SSH connection to
	// a master because the cluster names no upstream. Nothing else this process can reach holds what
	// the store lacks.
	bundleRegistryFromClusterStore
	// bundleRegistryFromModuleSource is the registry of the ModuleSource the provider module comes from.
	bundleRegistryFromModuleSource
)

var (
	errInstallerProviderBundleNotPinned  = errors.New("installer has no pinned provider bundle")
	errProviderBundleRegistryUnavailable = errors.New("provider bundle registry unavailable")
	errProviderModuleAPILookup           = errors.New("provider module API lookup failed")
	ErrLocalProviderBundleAvailable      = errors.New("local candi is available for an offline destroy retry")
)

var (
	// Prefers the module chain, falls back to this installer's embedded digests. globalOptions
	// travels along because providerIsExternal reads the modules directory, whose path is not
	// fixed: ResolveAndApplyPaths roots it at the working directory, or under DownloadDir.
	resolveProviderBundleRef = func(ctx context.Context, provider string, lookup providerModuleLookup, globalOptions *options.GlobalOptions) (providerBundleRef, error) {
		ref, err := resolveModuleProviderBundle(ctx, provider, lookup, globalOptions)
		if err != nil {
			return providerBundleRef{}, err
		}
		if ref.Digest != "" {
			return ref, nil
		}

		digest, err := digests.GetImage(digests.ProviderImagesSection(provider), digests.TerraformManagerImage)
		if err != nil {
			if errors.Is(err, digests.ErrImageNotFound) {
				err = errors.Join(err, errInstallerProviderBundleNotPinned)
			}

			err = fmt.Errorf("get terraform-manager image digest for provider %s: %w", provider, err)
			// Neither the module nor its bundle ships with this installer, so the module chain is the
			// only way to the bundle, and only an enabled ModuleConfig sends dhctl down it.
			if moduleName := CloudProviderModuleName(provider); !moduleShippedInImage(moduleName, globalOptions) {
				return providerBundleRef{}, fmt.Errorf("%w%s", err, externalProviderHint(provider, moduleName))
			}
			return providerBundleRef{}, err
		}
		return providerBundleRef{Digest: digest}, nil
	}

	// Replaces the registry pull in tests.
	downloadProviderBundle = image.DownloadAndUnpackImage
)

// externalProviderHint tells the operator how to install a provider this installer does not ship.
func externalProviderHint(provider, moduleName string) string {
	return fmt.Sprintf("\nCloud provider %q does not ship with this installer and is installed as an external module: "+
		"add ModuleConfig %q with spec.enabled: true.", provider, moduleName)
}

// IsInternalCloudProviderBundle reports whether the provider schemas ship in the image's candi.
// It is also true for an empty provider (a static cluster).
func IsInternalCloudProviderBundle(provider string, globalOptions *options.GlobalOptions) bool {
	// Is static cluster
	if provider == "" {
		return true
	}

	candiDir := options.DefaultCandiDir
	if globalOptions != nil && globalOptions.CandiDir != "" {
		candiDir = globalOptions.CandiDir
	}

	// Is internal provider
	schemaPath := filepath.Join(candiDir, "cloud-providers", strings.ToLower(provider), "openapi", "cluster_configuration.yaml")
	_, err := os.Stat(schemaPath)
	return err == nil
}

// ensureProviderBundleFromConfig downloads the pinned provider bundle named by the
// ClusterConfiguration in docs and loads its schemas. No-op for static and unpinned providers.
// Docs also supply registry access (default public registry otherwise).
func ensureProviderBundleFromConfig(ctx context.Context, docs []string, globalOptions *options.GlobalOptions, opts ...ValidateOption) (string, error) {
	globalOptions = withDownloadDir(globalOptions)

	provider, err := cloudProviderNameFromDocs(docs)
	if err != nil {
		// Both callers parse the same documents next, and that parse reports this one with the rest.
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Skip provider bundle, a document is unreadable: %v", err))
		return "", nil
	}

	// Is static cluster
	if provider == "" {
		return "", nil
	}

	if _, err = ParseModuleDocs(docs); err != nil {
		return "", err
	}

	dir, _, err := updateProviderBundle(ctx, provider, configModuleDocs(docs), docsBundleRegistry(provider, docs), globalOptions, applyOptions(opts...).allowOfflineBundle)
	if err != nil && IsInternalCloudProviderBundle(provider, globalOptions) && errors.Is(err, errInstallerProviderBundleNotPinned) {
		return "", nil
	}

	return dir, err
}

// EnsureProviderBundleFromCluster downloads and unpacks the pinned provider's OCI bundle using the
// registry read from the target cluster and returns its directory and digest. Commander operations
// receive no registry_config, so the cluster is the only source of truth for the bundle registry.
func EnsureProviderBundleFromCluster(ctx context.Context, kubeClient KubeClientGetter, clusterConfigData string, globalOptions *options.GlobalOptions) (string, string, error) {
	globalOptions = withDownloadDir(globalOptions)

	provider, err := cloudProviderNameFromDocs(libdhctlyaml.SplitYAML(clusterConfigData))
	if err != nil {
		return "", "", err
	}

	// Is static cluster
	if provider == "" {
		return "", "", nil
	}

	lookup := clusterModuleDocs(kubeClient, provider, globalOptions.KubeInCluster)

	dir, digest, err := updateProviderBundle(ctx, provider, lookup, clusterBundleRegistry(kubeClient), globalOptions, false)
	if err != nil && IsInternalCloudProviderBundle(provider, globalOptions) {
		if errors.Is(err, errInstallerProviderBundleNotPinned) {
			return "", "", nil
		}

		if ctx.Err() == nil && errors.Is(err, errProviderModuleAPILookup) {
			return "", "", fmt.Errorf("%w: %w", err, ErrLocalProviderBundleAvailable)
		}
	}

	return dir, digest, err
}

// UseUnpackedProviderBundle makes the bundle of the given digest usable in this process without
// asking anyone which bundle the cluster needs. The digest comes from the state of that cluster.
func UseUnpackedProviderBundle(ctx context.Context, clusterConfigData, digest string, globalOptions *options.GlobalOptions) (string, error) {
	globalOptions = withDownloadDir(globalOptions)

	provider, err := cloudProviderNameFromDocs(libdhctlyaml.SplitYAML(clusterConfigData))
	if err != nil {
		return "", fmt.Errorf("read provider from cluster configuration: %w", err)
	}
	if provider == "" || digest == "" {
		return "", fmt.Errorf("use unpacked provider bundle: provider and digest are required, got %q and %q", provider, digest)
	}

	dir := providerdir.DigestDir(globalOptions.DownloadDir, provider, digest)
	if err := loadBundleSchemas(provider, digest, dir, globalOptions); err != nil {
		return "", err
	}

	return dir, nil
}

// RestoreProviderBundle makes the bundle a MetaConfig from the state cache was built with usable
// in this process. False means that MetaConfig cannot be used as is: it names an external
// provider but was saved by a dhctl that recorded no bundle.
func RestoreProviderBundle(ctx context.Context, m *MetaConfig, globalOptions *options.GlobalOptions) (bool, error) {
	if err := loadInfraProviderDescriptor(m, globalOptions); err != nil {
		return false, err
	}
	if m.ProviderBundleDir != "" {
		if err := loadBundleSchemas(m.ProviderName, providerdir.DigestFromDir(m.ProviderBundleDir), m.ProviderBundleDir, globalOptions); err != nil {
			return false, fmt.Errorf("restore provider bundle from the state cache: %w", err)
		}

		if err := ValidateProviderDescriptor(m.ProviderName, m.ProviderBundleDir); err != nil {
			return false, err
		}
		return true, nil
	}

	internalProvider := IsInternalCloudProviderBundle(m.ProviderName, globalOptions)
	if internalProvider {
		if err := ValidateProviderDescriptor(m.ProviderName, providerDescriptorDir(m, globalOptions)); err != nil {
			return false, err
		}
	}

	return internalProvider, nil
}

func loadInfraProviderDescriptor(m *MetaConfig, globalOptions *options.GlobalOptions) error {
	if m == nil || m.ProviderName == "" {
		return nil
	}

	dir := providerDescriptorDir(m, globalOptions)

	provider, found, err := providerdir.LoadProviderYAML(dir)
	if err != nil {
		return fmt.Errorf("load provider.yaml for %s: %w", m.ProviderName, err)
	}

	if found {
		m.InfraProvider = provider
	}

	return nil
}

func providerDescriptorDir(m *MetaConfig, globalOptions *options.GlobalOptions) string {
	if m.ProviderBundleDir != "" {
		return m.ProviderBundleDir
	}

	candiDir := options.DefaultCandiDir
	if globalOptions != nil && globalOptions.CandiDir != "" {
		candiDir = globalOptions.CandiDir
	}

	return filepath.Join(candiDir, "cloud-providers", strings.ToLower(m.ProviderName))
}

// docsBundleRegistry derives the registry from the configuration documents.
func docsBundleRegistry(provider string, docs []string) bundleRegistryGetter {
	return func(context.Context) (*image.RegistryConfig, bundleRegistrySource, error) {
		conf, defaultRegistry, err := buildRegistryConfig(docs)
		if err != nil {
			return nil, bundleRegistryFromConfig, fmt.Errorf("registry data to fetch provider bundle for %q: %w", provider, err)
		}
		if defaultRegistry {
			return conf, bundleRegistryFromDefault, nil
		}

		return conf, bundleRegistryFromConfig, nil
	}
}

// clusterBundleRegistry reads the registry from the target cluster.
func clusterBundleRegistry(kubeClient KubeClientGetter) bundleRegistryGetter {
	return func(ctx context.Context) (*image.RegistryConfig, bundleRegistrySource, error) {
		kubeCl, err := kubeClient(ctx)
		if err != nil {
			return nil, bundleRegistryFromCluster, fmt.Errorf("get kube client for provider bundle: %w", err)
		}

		// deckhouse-registry points at the registry.d8-system.svc mirror on clusters with an
		// in-cluster registry, which an out-of-cluster caller cannot resolve.
		conf, found, err := registrydata.GetUpstreamRegistryData(ctx, kubeCl)
		if err != nil {
			return nil, bundleRegistryFromCluster, fmt.Errorf("get upstream registry data from cluster: %w", err)
		}
		if found {
			return conf, bundleRegistryFromCluster, nil
		}

		conf, _, err = registrydata.GetRegistryData(ctx, kubeCl)
		if err != nil {
			return nil, bundleRegistryFromCluster, fmt.Errorf("get registry data from cluster: %w", err)
		}
		return conf, bundleRegistryFromCluster, nil
	}
}

// updateProviderBundle resolves which bundle the provider needs, unpacks it unless that digest is
// already on disk, loads its schemas and returns its directory and digest.
func updateProviderBundle(
	ctx context.Context,
	provider string,
	lookup providerModuleLookup,
	registry bundleRegistryGetter,
	globalOptions *options.GlobalOptions,
	allowOffline bool,
) (string, string, error) {
	ref, err := resolveProviderBundleRef(ctx, provider, lookup, globalOptions)
	if err != nil {
		return "", "", err
	}

	allowOffline = allowOffline && ref.Image == "" && ref.Registry == nil && IsInternalCloudProviderBundle(provider, globalOptions)

	dir, err := unpackProviderBundle(ctx, provider, ref, registry, globalOptions, allowOffline)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, errProviderBundleRegistryUnavailable) {
			dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Could not fetch the provider bundle for %q; using local candi", provider))
			return "", "", nil
		}

		return "", "", err
	}

	return dir, ref.Digest, nil
}

func unpackProviderBundle(ctx context.Context, provider string, ref providerBundleRef, registry bundleRegistryGetter, globalOptions *options.GlobalOptions, allowOffline bool) (string, error) {
	// Set by the registry getter and read by the download that follows it: EnsureUnpacked asks for the
	// registry and then pulls, in that order and on this goroutine.
	source := bundleRegistryFromConfig

	dir, err := image.EnsureUnpacked(ctx, image.UnpackRequest{
		Root:   globalOptions.DownloadDir,
		Name:   provider,
		Digest: ref.Digest,
		Registry: func(ctx context.Context) (*image.RegistryConfig, error) {
			// The bundle lives in the module's registry, not the one resolved for deckhouse.
			if ref.Registry != nil {
				source = ref.RegistrySource
				return ref.Registry, nil
			}
			conf, from, err := registry(ctx)
			source = from
			if allowOffline && source == bundleRegistryFromClusterFallback &&
				(apierrors.IsNotFound(err) || (err == nil && (conf == nil || conf.GetRegistry() == ""))) {
				if _, parseErr := name.NewDigest("example.com/repo@" + ref.Digest); parseErr != nil {
					return nil, fmt.Errorf("invalid provider bundle digest %q: %w", ref.Digest, parseErr)
				}
				return nil, errors.Join(errProviderBundleRegistryUnavailable, err)
			}

			return conf, err
		},
	}, image.EnsureUnpackedOptions{
		// The module chain knows the repository. The in-tree path pins the flat images repo.
		Image:        ref.Image,
		ShowProgress: globalOptions.ShowProgress,
		Download: func(ctx context.Context, imageRef, destDir string, registryConfig image.RegistryConfig, showProgress bool) error {
			if err := downloadProviderBundle(ctx, imageRef, destDir, registryConfig, showProgress); err != nil {
				// Runs before every preflight check, so this message is all the operator gets.
				if allowOffline && source.allowsOfflineFallback() && isProviderRegistryUnavailable(err) {
					err = errors.Join(errProviderBundleRegistryUnavailable, err)
				}

				return fmt.Errorf("%w%s", err, failedBundlePullHint(err, source, imageRef, ref.Digest,
					providerdir.DigestDir(globalOptions.DownloadDir, provider, ref.Digest)))
			}
			return nil
		},
		Prepare: func(_ context.Context, stagingDir, finalDir string) error {
			// Named by the final dir too: the staging dir is removed before anyone reads this.
			if err := checkBundleSchema(stagingDir); err != nil {
				return fmt.Errorf("check provider bundle %s: %w", finalDir, err)
			}
			return nil
		},
	})
	if err != nil {
		return "", fmt.Errorf("unpack provider bundle for %q: %w", provider, err)
	}

	if err := loadBundleSchemas(provider, ref.Digest, dir, globalOptions); err != nil {
		return "", err
	}

	return dir, nil
}

func (s bundleRegistrySource) allowsOfflineFallback() bool {
	return s == bundleRegistryFromDefault || s == bundleRegistryFromClusterFallback || s == bundleRegistryFromClusterStore
}

func isProviderRegistryUnavailable(err error) bool {
	var dnsErr *net.DNSError
	var opErr *net.OpError
	if errors.As(err, &dnsErr) || errors.As(err, &opErr) || isImageMissing(err) {
		return true
	}

	var response *transport.Error
	if !errors.As(err, &response) {
		return false
	}

	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	default:
		return response.StatusCode >= http.StatusInternalServerError
	}
}

// failedBundlePullHint is what a failed bundle pull tells the operator to do, by where the registry
// came from. dir is where dhctl looks for the bundle before it pulls, so a bundle unpacked there by
// hand is used as it lies.
func failedBundlePullHint(err error, source bundleRegistrySource, imageRef, digest, dir string) string {
	const carries = "\nIt carries the provider schemas and the validator, so the configuration cannot be checked without it. "

	switch source {
	case bundleRegistryFromClusterStore:
		if !isImageMissing(err) {
			return carries + "It was pulled from the cluster's own registry through the SSH connection to a master, " +
				"because the cluster names no upstream registry. " +
				"Check that the store is up and serves the cluster's images (`d8 k get registrystorage registry`), " +
				"or unpack the bundle into " + dir + " yourself before dhctl starts."
		}

		// The air-gapped cluster whose store lost its images, or never got this one. The address in the
		// error is the local end of the tunnel and names no registry an operator would recognise, and no
		// credentials of any configuration would help: nothing this process can reach holds the image.
		//
		// The repository in that address is no help elsewhere either: `system/deckhouse` is the store's
		// name for the platform's image repository, whatever that repository is called upstream, so the
		// way out names the digest on its own and the repository by what it is. Only the in-tree bundle
		// is pulled through the tunnel — a module's bundle comes with a registry of its own — so that
		// repository is the platform's, the flat one its images are pulled from by digest.
		//
		// The digest is this installer's own: only the in-tree bundle comes through here, and that one is
		// pinned by the digests this dhctl was built with. The store holds the images of the release the
		// cluster runs, so a dhctl of another release asks it for a bundle it never had, and the store is
		// not to blame. Telling the two apart would take the cluster's release, which nothing on this path
		// reads, so the message names both and puts the cheaper way out first.
		//
		// The next way out is the one that always exists: dhctl in a container that already has this
		// bundle and its schemas downloaded, such as the one a previous operation on this cluster ran
		// in. No new flag is added for an image bundle: an operator who can bring the bundle can bring
		// such a container. After a platform update the bootstrap's bundle is not this one, hence the
		// digest in the condition.
		//
		// The bundle unpacked by hand goes through a staging dir, as dhctl's own download does: dhctl takes
		// any dir at the digest's path for an unpacked bundle, and an export that fails halfway must not
		// leave one there.
		staging := dir + ".unpacking"
		return carries + "The cluster's own registry does not hold " + imageRef + ": " +
			"the cluster names no upstream registry, so dhctl pulled it from the cluster's store " +
			"through the SSH connection to a master. The digest is the bundle of the release this dhctl was built for, " +
			"and the store holds the images of the release the cluster runs, so either this dhctl is of another release, " +
			"or the store is empty or lacks this image (see `d8 k get registrystorage registry`). Ways out, in this order:\n" +
			"  - if this dhctl is not of the release the cluster runs (compare `dhctl version` with the version in the ConfigMap `d8-system/d8-deckhouse-version-info`), " +
			"run the installer of that release instead;\n" +
			"  - run dhctl in a container that already has this bundle downloaded, such as the one a previous " +
			"operation on this cluster ran in, or with --download-dir pointing at a download dir that holds " +
			filepath.Base(dir) + ";\n" +
			"  - make the store serve it again: restore the store, or set an upstream registry;\n" +
			"  - on a machine with access to the upstream or the public registry, pull " + digest +
			" from the platform's image repository there, the one the cluster was installed from " +
			"(for example, registry.deckhouse.io/deckhouse/<edition>; `system/deckhouse` in the address above " +
			"is the store's name for it, not a path to look for), or take it from a `d8 mirror` bundle of this dhctl's release, " +
			"and unpack it into " + dir + " through a staging dir, so that a failed export leaves nothing dhctl would take for the bundle, " +
			"for example with `crane export <repository>@" + digest + " bundle.tar && mkdir -p " + staging +
			" && tar -x -f bundle.tar -C " + staging + " && mv " + staging + " " + dir + "`."

	case bundleRegistryFromCluster, bundleRegistryFromClusterFallback:
		return carries + "Make that reference reachable with the registry the cluster names " +
			"(the upstream of its registry module, or deckhouse-registry), " +
			"or unpack the bundle into " + dir + " yourself before dhctl starts."

	case bundleRegistryFromModuleSource:
		return carries + "Make that reference reachable with the registry and credentials of the ModuleSource " +
			"the provider module comes from, or unpack the bundle into " + dir + " yourself before dhctl starts."

	default:
		return carries + "Make that reference reachable with the registry credentials from the configuration, " +
			"or unpack the bundle into " + dir + " yourself before dhctl starts."
	}
}

// isImageMissing reports whether the registry answered that it does not hold the image, as opposed to
// refusing access or not answering at all.
func isImageMissing(err error) bool {
	var transportErr *transport.Error
	if !errors.As(err, &transportErr) {
		return false
	}
	for _, diagnostic := range transportErr.Errors {
		switch diagnostic.Code {
		case transport.ManifestUnknownErrorCode, transport.NameUnknownErrorCode, transport.BlobUnknownErrorCode:
			return true
		}
	}
	return transportErr.StatusCode == http.StatusNotFound
}

// loadBundleSchemas loads the schemas of an unpacked bundle into this process.
func loadBundleSchemas(provider, digest, dir string, globalOptions *options.GlobalOptions) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("provider bundle %s is missing: %w", dir, err)
	}
	if err := checkBundleSchema(dir); err != nil {
		return err
	}

	if err := NewSchemaStore(globalOptions).LoadProviderBundleDir(provider, digest, dir); err != nil {
		return fmt.Errorf("load schemas of provider bundle %s: %w", dir, err)
	}
	return nil
}

// errBundleWithoutSchema marks a bundle that was pulled but has nothing to validate against, so no
// registry access would help.
var errBundleWithoutSchema = errors.New("provider bundle has no cluster configuration schema")

func checkBundleSchema(dir string) error {
	if _, err := os.Stat(providerdir.SchemaPath(dir)); err != nil {
		return fmt.Errorf("check cluster configuration schema in %s: %w: %w", dir, errBundleWithoutSchema, err)
	}
	return nil
}

func cloudProviderNameFromDocs(docs []string) (string, error) {
	provider, err := originalCloudProviderNameFromDocs(docs)
	return strings.ToLower(provider), err
}

func originalCloudProviderNameFromDocs(docs []string) (string, error) {
	for _, doc := range docs {
		if err := detectMergedDocuments(doc); err != nil {
			return "", fmt.Errorf("config validation failed: %w\ndata:\n%s\n", err, numerateManifestLines([]byte(doc)))
		}

		var config struct {
			Kind  string `yaml:"kind"`
			Cloud struct {
				Provider string `yaml:"provider"`
			} `yaml:"cloud"`
		}
		if err := yaml.Unmarshal([]byte(doc), &config); err != nil {
			return "", err
		}
		if config.Kind == "ClusterConfiguration" {
			return config.Cloud.Provider, nil
		}
	}
	return "", nil
}
