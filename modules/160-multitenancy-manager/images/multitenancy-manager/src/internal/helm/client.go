/*
Copyright 2024 Flant JSC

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

package helm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fatih/structs"
	"github.com/go-logr/logr"
	"github.com/go-openapi/spec"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/rest"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/validate"
)

const (
	helmDriver = "secret"

	ResourceAnnotationReleaseName      = "meta.helm.sh/release-name"
	ResourceAnnotationReleaseNamespace = "meta.helm.sh/release-namespace"

	ResourceLabelManagedBy = "app.kubernetes.io/managed-by"
)

// structs.DefaultTagName is a process-wide global in fatih/structs. Set it once at package load so
// buildValues stays read-only and free of data races under concurrent reconciles.
func init() {
	structs.DefaultTagName = "yaml"
}

type Client struct {
	// conf is the configuration the client reads and edits the stored revisions with and reads discovery
	// through; the actions run with the configurations of actions.
	conf *action.Configuration
	// actions holds a configuration per worker of the project controller (see configPool); nil runs the
	// actions with conf.
	actions configPool
	// locks keeps two releases or deletes off one release (see releaseLocks).
	locks     releaseLocks
	templates map[string][]byte
	opts      *options
	logger    logr.Logger
	// dropped returns the namespaces the project dropped (namespaces.Dropped); nil reads none.
	dropped DroppedNamespaces
	// catalog keeps the api versions of the cluster between releases; nil reads discovery on every one.
	catalog *apiCatalog
}

// DroppedNamespaces returns the namespaces that carry the label of the project but are not namespaces
// of it, as namespaces.Dropped does.
type DroppedNamespaces func(ctx context.Context, project string) (map[string]struct{}, error)

// SetDroppedNamespaces makes an upgrade leave the objects of the namespaces dropped returns as they
// are (see frozenManifests).
func (c *Client) SetDroppedNamespaces(dropped DroppedNamespaces) {
	c.dropped = dropped
}

type options struct {
	HistoryMax int32
	Timeout    time.Duration
}

// Limits are how many releases the client runs at once and how many requests a second it sends.
type Limits struct {
	// Workers is the number of releases the client runs at once: the workers of the project controller.
	Workers int
	// QPS and Burst are the ceiling of the requests of the client, shared by all of its releases; the
	// client backs off below QPS when the API server throttles it or slows down (see adaptiveLimiter).
	QPS   float64
	Burst int
}

// New initializes helm client with secret backend storage in `namespace` arg namespace.
func New(namespace, templatesPath string, logger logr.Logger, limits Limits) (*Client, error) {
	cli := &Client{
		opts: &options{
			HistoryMax: 3,
			Timeout:    15 * time.Second,
		},
		logger:    logger.WithName("helm"),
		templates: make(map[string][]byte),
	}

	// create the rest config instance with ServiceAccount values loaded in them
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("initialize cluster rest config: %w", err)
	}
	limiter := newAdaptiveLimiter(limits.QPS, limits.Burst)

	cli.logger.Info("initializing action config", "workers", limits.Workers, "qps", limits.QPS, "burst", limits.Burst)
	if cli.conf, err = cli.newActionConfig(config, namespace, limiter); err != nil {
		return nil, fmt.Errorf("initialize action config: %w", err)
	}
	confs := make([]*action.Configuration, 0, max(limits.Workers, 1))
	for range max(limits.Workers, 1) {
		conf, err := cli.newActionConfig(config, namespace, limiter)
		if err != nil {
			return nil, fmt.Errorf("initialize action config: %w", err)
		}
		confs = append(confs, conf)
	}
	cli.actions = newConfigPool(confs)

	cli.templates, err = parseHelmTemplates(templatesPath)
	if err != nil {
		return nil, fmt.Errorf("parse helm templates: %w", err)
	}
	cli.catalog = newAPICatalog(cli.discoverAPI)

	cli.logger.Info("client initialized")
	return cli, nil
}

// errRenderOnly is what a client made by NewRenderOnly answers a release or a delete with.
var errRenderOnly = errors.New("the helm client renders only and has no cluster to release to")

// NewRenderOnly returns a client that renders project templates without a cluster behind it:
// ValidateRender, AnalyzeRendered and AnalyzeManifests work, a release or a delete fails with
// errRenderOnly. The Project webhook tests use it, so that they run the render the webhook runs.
func NewRenderOnly(templatesPath string, logger logr.Logger) (*Client, error) {
	templates, err := parseHelmTemplates(templatesPath)
	if err != nil {
		return nil, fmt.Errorf("parse helm templates: %w", err)
	}
	return &Client{templates: templates, logger: logger.WithName("helm")}, nil
}

func parseHelmTemplates(templatesPath string) (map[string][]byte, error) {
	helmTemplates := make(map[string][]byte)
	dir, err := os.ReadDir(templatesPath)
	if err != nil {
		return nil, err
	}
	for _, file := range dir {
		if file.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(templatesPath, file.Name()))
		if err != nil {
			return nil, err
		}
		helmTemplates[file.Name()] = data
	}
	return helmTemplates, nil
}

// newActionConfig makes a configuration of its own: its kube client and its storage client. Every
// request it sends waits for the limiter shared by the configurations of the client, and reports its
// answer to it.
func (c *Client) newActionConfig(config *rest.Config, namespace string, limiter *adaptiveLimiter) (*action.Configuration, error) {
	conf := &action.Configuration{Capabilities: chartutil.DefaultCapabilities}
	if err := conf.Init(limitedConfigFlags(config, namespace, limiter), namespace, helmDriver, c.DebugLog); err != nil {
		return nil, err
	}
	return conf, nil
}

// limitedConfigFlags are the flags of a configuration: the server and the credentials of the config, and
// every REST config made from them waits for the limiter and reports its answers to it.
func limitedConfigFlags(config *rest.Config, namespace string, limiter *adaptiveLimiter) *genericclioptions.ConfigFlags {
	// create the ConfigFlags struct instance with initialized values from ServiceAccount
	kubeConfig := genericclioptions.NewConfigFlags(false)
	kubeConfig.APIServer = &config.Host
	kubeConfig.BearerToken = &config.BearerToken
	kubeConfig.CAFile = &config.CAFile
	kubeConfig.Namespace = &namespace
	kubeConfig.WrapConfigFn = func(restConfig *rest.Config) *rest.Config {
		restConfig.RateLimiter = limiter
		restConfig.Wrap(limiter.wrap)
		return restConfig
	}
	return kubeConfig
}

// DebugLog passes the log of Helm to the controller log. Helm writes there its debug output and also the
// errors and warnings it does not return, such as a release it failed to store or to delete. A line that
// says something failed to happen ("failed to") is an error, a line with a warning stays at info, and the
// rest goes to the debug level, the progress of hook Jobs ("jobs failed: 0") among it.
func (c *Client) DebugLog(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "failed to"):
		c.logger.Error(nil, msg)
	case strings.Contains(lower, "warning"):
		c.logger.Info(msg)
	default:
		c.logger.V(1).Info(msg)
	}
}

// ReleaseOutcome reports the result of a release attempt (or a standalone manifest analysis). RoleRefs
// is a pure function of the rendered manifests: the roleRefs of every rendered binding. Applied is true
// when the release was (re)installed/upgraded this call and the post-renderer therefore populated
// RoleRefs; it is false when the release was already up to date (no post-render ran), in which case the
// caller must analyze the manifests separately to obtain RoleRefs.
type ReleaseOutcome struct {
	RoleRefs []BindingRoleRef
	// Namespace is the main namespace of a project whose namespace stays out of the release
	// (v1alpha3.Project.NamespaceOutsideRelease), as the render makes it, for the project manager to
	// apply; nil for any other project. Like RoleRefs, it is set only where the post-renderer ran.
	Namespace *unstructured.Unstructured
	// NamespaceOnce is the main namespace of such a project that the template renders as unmanaged, as
	// the template makes it, set where the render creates the unmanaged objects (a first install, or the
	// restore of a main namespace that is gone): the project manager applies it once, before Namespace.
	NamespaceOnce *unstructured.Unstructured
	Applied       bool
}

// ApplyNamespace applies the main namespace of a project whose namespace stays out of its release as
// the template makes it (ReleaseOutcome.NamespaceOnce). Given to Upgrade or UpgradeManifests, it runs from
// the post-renderer, before Helm writes a revision: the namespace that only a first install or a restore
// of the namespace applies is then applied before the release is recorded, and a process cut off after
// the record cannot leave it out. An error stops the release before anything is recorded, so the next
// reconcile installs it again and applies the namespace again. The outcome then carries no NamespaceOnce.
// It must not call the client: it runs under the lock of the release.
type ApplyNamespace func(ctx context.Context, namespace *unstructured.Unstructured) error

// Upgrade renders a legacy resourcesTemplate (helm-string) template and installs/upgrades the project
// release from it. beforeUpgrade, if given, runs where the upgrade is about to replace a deployed
// revision (see release). reapply upgrades a release that is up to date as well (see release).
// applyOnce, if given, applies the namespace as the template makes it (see ApplyNamespace).
func (c *Client) Upgrade(ctx context.Context, project *v1alpha3.Project, template *v1alpha1.ProjectTemplate, beforeUpgrade BeforeUpgrade, reapply bool, applyOnce ApplyNamespace) (ReleaseOutcome, error) {
	values := buildValues(project, template, templateParameters(project, template))

	// Repeated here rather than left to admission: the release is applied with cluster-admin, and a
	// project can reach this point without a passing admission check -- the webhook may be bypassed,
	// and an object admitted before this check existed is reconciled just the same. Handed to
	// release as a callback so it runs where a release is about to be applied and not on a reconcile
	// that has nothing to do (see release).
	beforeApply := func() error {
		return c.ensureParametersStayValues(project, template)
	}

	return c.release(ctx, project, releaseSource{
		chart:         buildChart(c.templates, project.Name),
		values:        values,
		hash:          helmTextHash(c.templates, values),
		beforeApply:   beforeApply,
		beforeUpgrade: beforeUpgrade,
		reapply:       reapply,
		applyOnce:     applyOnce,
	})
}

// UpgradeManifests installs/upgrades the project release from manifests rendered natively from a
// schema-based (v1alpha2) ProjectTemplate. The Helm chart is a no-op (empty) template: the concrete
// objects are supplied to the post-renderer, so no user data passes through the Helm template engine
// while Helm still drives the release lifecycle (install/upgrade/prune/history). The hash is taken
// over the rendered manifests so a structural or parameter change re-applies the release.
// beforeUpgrade, if given, runs where the upgrade is about to replace a deployed revision (see
// release). reapply upgrades a release that is up to date as well (see release). applyOnce, if given,
// applies the namespace as the template makes it (see ApplyNamespace).
func (c *Client) UpgradeManifests(ctx context.Context, project *v1alpha3.Project, manifests string, beforeUpgrade BeforeUpgrade, reapply bool, applyOnce ApplyNamespace) (ReleaseOutcome, error) {
	// No injection check on this path: the parameters never reach a template engine here -- the
	// objects are built from the schema and handed to the post-renderer as they are.
	return c.release(ctx, project, releaseSource{
		chart:         buildEmptyChart(project.Name),
		values:        map[string]any{},
		hash:          hashString(manifests),
		manifests:     manifests,
		beforeUpgrade: beforeUpgrade,
		reapply:       reapply,
		applyOnce:     applyOnce,
	})
}

// releaseSource is what a release is rendered from and what runs before it is applied.
type releaseSource struct {
	chart  *chart.Chart
	values map[string]any
	hash   string
	// manifests is empty for the legacy helm-string path and set to the natively rendered objects
	// for the schema-based path.
	manifests string
	// beforeApply, if given, runs only where a release is about to be applied -- not on a reconcile
	// that finds nothing to do. A check that refuses a project belongs there: an unchanged release
	// applies nothing, so running it anyway could only break a project that already reconciled.
	beforeApply func() error
	// beforeUpgrade, if given, runs after beforeApply where an upgrade is about to replace a
	// deployed revision, with what the upgrade does to it.
	beforeUpgrade BeforeUpgrade
	// reapply skips the up-to-date short circuit. The release hash covers only what is rendered, not
	// what is in the cluster, so a release whose objects were deleted -- the project namespace and
	// everything in it -- still looks up to date. An upgrade creates every object of the release that
	// is missing. The unmanaged objects of the template, which otherwise only a first install creates,
	// are rendered too, but only those in the main namespace (see postRenderer.restoreMainNamespace).
	reapply bool
	// applyOnce, if given, applies the namespace as the template makes it from the post-renderer (see
	// ApplyNamespace).
	applyOnce ApplyNamespace
}

// release runs the shared install/upgrade machinery: discovery, history lookup, up-to-date short
// circuit, pending-release rollback and the post-renderer. On an up-to-date release it short-circuits
// WITHOUT post-rendering and returns Applied=false, so the caller must analyze the manifests to
// recover RoleRefs.
func (c *Client) release(ctx context.Context, project *v1alpha3.Project, source releaseSource) (ReleaseOutcome, error) {
	if c.conf == nil {
		return ReleaseOutcome{}, errRenderOnly
	}

	// The Helm release name is derived from the project name: it equals the project name when it fits
	// Helm's 53-char limit and is deterministically shortened otherwise (see ReleaseName). The project
	// namespace stays the raw project name.
	rel := ReleaseName(project.Name)
	defer c.locks.lock(rel)()

	versions, clusterScoped, err := c.apiVersions()
	if err != nil {
		return ReleaseOutcome{}, fmt.Errorf("discover api: %w", err)
	}

	// The storage exposes no context or timeout; the lookup is a single, bounded API read.
	releases, err := c.conf.Releases.History(rel)
	switch {
	case errors.Is(err, driver.ErrReleaseNotFound) && !project.NamespaceOutsideRelease():
		// A project without a release gets its main namespace out of the release before the first
		// install: the project manager marks the project and renders it again.
		return ReleaseOutcome{}, fmt.Errorf("%w: %s", ErrNoRelease, rel)
	case err == nil && !project.NamespaceOutsideRelease():
		// A project an earlier version installed holds its main namespace in its release. The project
		// manager takes the namespace out of every revision once it carries the keep annotation, marks the
		// project, and renders it again; nothing is rendered with the namespace in the release.
		return ReleaseOutcome{}, fmt.Errorf("%w: %s", ErrNamespaceInRelease, rel)
	case err == nil && revisionsHoldNamespace(releases):
		// The main namespace of the project stays out of the release. A stored revision that holds it --
		// written by an older controller during a rollout, or after a rollback to it -- would make the
		// upgrade below delete the namespace as an object that left the release, and the rollback of a
		// pending revision would apply it again first. The project manager takes it out of every revision
		// once the namespace carries the keep annotation (see ForgetNamespace); until then nothing is
		// rendered.
		return ReleaseOutcome{}, fmt.Errorf("%w: %s", ErrNamespaceInRelease, rel)
	}
	isFirstInstall := false
	if err != nil {
		if errors.Is(err, driver.ErrReleaseNotFound) {
			isFirstInstall = true
			c.logger.Info("the release not found, install it", "release", rel, "namespace", project.Name)

			if source.beforeApply != nil {
				if err = source.beforeApply(); err != nil {
					return ReleaseOutcome{}, err
				}
			}

			post := newPostRenderer(project, versions, c.logger, isFirstInstall)
			post.known = c.knows
			post.manifests = source.manifests
			post.applyOnce, post.ctx = source.applyOnce, ctx
			err = c.withAction(ctx, func(conf *action.Configuration) error {
				install := action.NewInstall(conf)
				install.DisableOpenAPIValidation = true
				install.ReleaseName = rel
				install.Timeout = c.opts.Timeout
				install.UseReleaseName = true
				install.Labels = map[string]string{
					v1alpha3.ReleaseLabelHashsum: source.hash,
				}
				install.PostRenderer = post
				installed, err := install.RunWithContext(ctx, source.chart, source.values)
				if err != nil {
					return err
				}
				return confirmInstalled(conf, installed)
			})
			if post.onceErr != nil {
				return ReleaseOutcome{}, fmt.Errorf("install the release: %w", post.onceErr)
			}
			if err != nil {
				return ReleaseOutcome{}, fmt.Errorf("install the release: %w", err)
			}
			c.logger.Info("the release installed", "release", rel, "namespace", project.Name)
			return ReleaseOutcome{RoleRefs: post.referencedRoles, Namespace: post.namespace, NamespaceOnce: post.outcomeNamespaceOnce(), Applied: true}, nil
		}
		return ReleaseOutcome{}, fmt.Errorf("retrieve history for the release: %w", err)
	}

	releaseutil.Reverse(releases, releaseutil.SortByRevision)
	if releaseHash, ok := releases[0].Labels[v1alpha3.ReleaseLabelHashsum]; ok {
		if releaseHash == source.hash && releases[0].Info.Status == release.StatusDeployed {
			if !source.reapply {
				c.logger.V(1).Info("the release is up to date", "release", rel, "namespace", project.Name)
				return ReleaseOutcome{Applied: false}, nil
			}
			c.logger.Info("the release is up to date, reapply it to restore the missing objects", "release", rel, "namespace", project.Name)
		}
	}

	if source.beforeApply != nil {
		if err = source.beforeApply(); err != nil {
			return ReleaseOutcome{}, err
		}
	}

	// A pending revision is ended before beforeUpgrade runs (see rollbackLatestRelease), and the history
	// is read again, so beforeUpgrade sees the revision the upgrade replaces: a cut-off first install is
	// marked failed and the upgrade replaces it, and a rollback deploys the latest revision that is not
	// pending, which may be a failed one newer than the deployed one, and re-adds what that revision
	// holds. Helm adopts a live object only on an upgrade, so the rollback of a pending switch fails
	// while the cluster holds an object the switch kept or left: the failed rollback is recorded as a
	// failed revision, and the next reconcile upgrades from the deployed one.
	//
	// The upgrade of a release none of whose revisions was ever deployed is its first install, and it
	// renders as one: the unmanaged objects of the template, which only a first install creates, and the
	// main namespace as the template makes it. Such a release has only first installs that failed -- the
	// API server refused an object, or the process was cut off and recorded the revision as failed or
	// left it pending -- and they may have stopped before they created anything; no later upgrade renders
	// those objects.
	isFirstInstall = neverDeployed(releases)
	if releases[0].Info.Status.IsPending() {
		if project.ManagedThroughNamespace() && project.Annotations[v1alpha3.ProjectAnnotationPromotionReceipt] != "" && releases[0].Info.Status != release.StatusPendingInstall {
			return ReleaseOutcome{}, fmt.Errorf("pending management transfer: inspect the partial release before retrying")
		}
		if err = c.rollbackLatestRelease(ctx, releases); err != nil {
			return ReleaseOutcome{}, fmt.Errorf("rollback latest release: %w", err)
		}
		if releases, err = c.history(rel); err != nil {
			return ReleaseOutcome{}, err
		}
	}

	deployed := deployedRevision(releases)
	frozen, err := c.frozenObjects(ctx, project.Name, deployed)
	if err != nil {
		return ReleaseOutcome{}, err
	}

	if source.beforeUpgrade != nil && deployed != nil {
		change, err := c.releaseChange(project, deployed, source.chart, source.values, source.manifests, frozen, versions, isFirstInstall)
		if err != nil {
			return ReleaseOutcome{}, fmt.Errorf("read what the upgrade changes: %w", err)
		}
		// Helm stores the upgrade as one more than the newest revision, failed ones included. The
		// history here is newest first, after a pending revision was rolled back.
		change.NextRevision = releases[0].Version + 1
		if err = source.beforeUpgrade(ctx, change); err != nil {
			return ReleaseOutcome{}, err
		}
	}

	post := newPostRenderer(project, versions, c.logger, isFirstInstall)
	post.known = c.knows
	post.manifests = source.manifests
	post.frozen = frozen
	post.restoreMainNamespace = source.reapply
	post.clusterScoped = clusterScoped
	post.applyOnce, post.ctx = source.applyOnce, ctx
	err = c.withAction(ctx, func(conf *action.Configuration) error {
		upgrade := action.NewUpgrade(conf)
		upgrade.DisableOpenAPIValidation = true
		upgrade.Install = true
		upgrade.MaxHistory = int(c.opts.HistoryMax)
		upgrade.Timeout = c.opts.Timeout
		upgrade.Labels = map[string]string{
			v1alpha3.ReleaseLabelHashsum: source.hash,
		}
		upgrade.PostRenderer = post
		_, err := upgrade.RunWithContext(ctx, rel, source.chart, source.values)
		return err
	})
	if post.onceErr != nil {
		return ReleaseOutcome{}, fmt.Errorf("upgrade the release: %w", post.onceErr)
	}
	if err != nil {
		return ReleaseOutcome{}, fmt.Errorf("upgrade the release: %w", err)
	}

	c.logger.Info("the release upgraded", "release", rel, "namespace", project.Name)
	return ReleaseOutcome{RoleRefs: post.referencedRoles, Namespace: post.namespace, NamespaceOnce: post.outcomeNamespaceOnce(), Applied: true}, nil
}

// neverDeployed reports whether no revision of the release was ever deployed: every revision is a first
// install that failed or was left pending. A revision that was deployed is deployed or superseded, and
// Helm never prunes the latest deployed one from the history (storage.removeLeastRecent); a pending
// upgrade or rollback, or a revision without a status, is taken as deployed before.
func neverDeployed(releases []*release.Release) bool {
	for _, revision := range releases {
		if revision.Info == nil {
			return false
		}
		switch revision.Info.Status {
		case release.StatusFailed, release.StatusPendingInstall:
		default:
			return false
		}
	}
	return len(releases) > 0
}

// confirmInstalled reads back the revision an install recorded and records it again when it is not
// deployed. Helm swallows a failure of the last write of an install, the one that turns the
// pending-install revision into deployed (pkg/action/install.go, performInstall): the install reports
// success while the revision stays pending, the project is Deployed, and the next reconcile takes the
// release for a cut-off install. The storage reads the API server, not a cache. The release the install
// returns is the deployed one; a write that fails again fails the install, and the reconcile retries it.
func confirmInstalled(conf *action.Configuration, installed *release.Release) error {
	if installed == nil {
		return nil
	}
	stored, err := conf.Releases.Get(installed.Name, installed.Version)
	if err != nil {
		return fmt.Errorf("read revision %d of the installed release: %w", installed.Version, err)
	}
	if stored.Info != nil && stored.Info.Status == release.StatusDeployed {
		return nil
	}
	if err := conf.Releases.Update(installed); err != nil {
		return fmt.Errorf("record revision %d of the installed release as deployed: %w", installed.Version, err)
	}
	return nil
}

// CurrentRelease reads the deployed revision of the release of the project, the one the next
// upgrade replaces (see deployedRevision), or nil when there is none. The Helm history API accepts no
// context, so ctx is honoured by not starting a read that is already cancelled; the read itself is a
// single, bounded API call.
func (c *Client) CurrentRelease(ctx context.Context, projectName string) (*ProjectRelease, error) {
	if c.conf == nil {
		return nil, errRenderOnly
	}

	rel := ReleaseName(projectName)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("retrieve history for the '%s' release: %w", rel, err)
	}
	releases, err := c.history(rel)
	if err != nil {
		return nil, err
	}
	deployed := deployedRevision(releases)
	if deployed == nil {
		return nil, nil
	}
	return newProjectRelease(deployed)
}

// history reads the revisions of the release newest first, none when there is no release. Like
// action.History, it accepts no context; the read is a single, bounded API call. It reads the storage
// itself, as action.History does after it checks that the cluster is reachable, which would make the
// kube client of the configuration and is not safe for concurrent use.
func (c *Client) history(rel string) ([]*release.Release, error) {
	releases, err := c.conf.Releases.History(rel)
	if err != nil {
		if errors.Is(err, driver.ErrReleaseNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("retrieve history for the '%s' release: %w", rel, err)
	}
	releaseutil.Reverse(releases, releaseutil.SortByRevision)
	return releases, nil
}

// apiVersions returns the api versions served by the cluster and, of them, the cluster-scoped ones, from
// the catalog of the client, or from discovery when it has none.
func (c *Client) apiVersions() (map[string]struct{}, map[string]struct{}, error) {
	if c.catalog == nil {
		return c.discoverAPI()
	}
	return c.catalog.get()
}

// knows reports whether the cluster serves the api version, reading discovery again for a version the
// catalog of the client does not know (see apiCatalog.has).
func (c *Client) knows(version string) bool {
	return c.catalog != nil && c.catalog.has(version)
}

// discoverAPI returns the api versions served by the cluster and, of them, the cluster-scoped ones,
// both keyed by "<group/version>/<kind>"; the post renderer uses them. The discovery client API
// (ServerGroupsAndResources) accepts neither a context nor a deadline, so this call cannot be bound
// by ctx; it is limited only by the REST client's own transport timeout.
func (c *Client) discoverAPI() (map[string]struct{}, map[string]struct{}, error) {
	dc, err := c.conf.RESTClientGetter.ToDiscoveryClient()
	if err != nil {
		return nil, nil, fmt.Errorf("get discovery client: %w", err)
	}

	dc.Invalidate()

	_, resources, err := dc.ServerGroupsAndResources()
	if err != nil {
		return nil, nil, fmt.Errorf("discover api: %w", err)
	}

	versions := make(map[string]struct{})
	clusterScoped := make(map[string]struct{})
	for _, resourcesList := range resources {
		for _, resource := range resourcesList.APIResources {
			version := filepath.Join(resourcesList.GroupVersion, resource.Kind)
			versions[version] = struct{}{}
			if !resource.Namespaced {
				clusterScoped[version] = struct{}{}
			}
		}
	}

	return versions, clusterScoped, nil
}

// helmReleaseNameMaxLen is Helm's hard limit on release names (helm.sh/helm/v3/pkg/action rejects
// longer names). The project CRD allows names up to 61 chars (a project name is also a namespace,
// capped at 63), so a project name may exceed this limit and must be mapped to a valid release name.
const helmReleaseNameMaxLen = 53

// ReleaseName maps a project name to its Helm release name. A name within Helm's limit is used
// verbatim so existing releases keep their names (no migration); a longer name is deterministically
// shortened to a collision-resistant form (a truncated prefix plus an 8-hex md5 suffix of the full
// name) that stays a valid, unique release name. The project namespace remains the raw project name.
func ReleaseName(project string) string {
	if len(project) <= helmReleaseNameMaxLen {
		return project
	}
	const suffixLen = 9 // '-' + 8 hex characters
	prefix := strings.TrimRight(project[:helmReleaseNameMaxLen-suffixLen], "-")
	return prefix + "-" + hashString(project)[:8]
}

func buildChart(templates map[string][]byte, releaseName string) *chart.Chart {
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:    releaseName,
			Version: "0.0.1",
		},
	}

	for name, template := range templates {
		if !strings.HasPrefix(name, "templates/") {
			name = "templates/" + name
		}
		chartFile := chart.File{
			Name: name,
			Data: template,
		}
		ch.Templates = append(ch.Templates, &chartFile)
	}

	return ch
}

// buildEmptyChart builds a chart whose only template renders to nothing. It is used by the
// schema-based render path: the real objects are supplied to the post-renderer, so the chart exists
// only to drive Helm's release machinery and must not template any user data.
func buildEmptyChart(releaseName string) *chart.Chart {
	return &chart.Chart{
		Metadata: &chart.Metadata{
			Name:    releaseName,
			Version: "0.0.1",
		},
		Templates: []*chart.File{
			{
				Name: nativeChartTemplate,
				Data: []byte("# rendered natively by the controller; see internal/render\n"),
			},
		},
	}
}

// templateParameters returns the parameters a Helm text renders a project from, before the defaults
// of its schema: the project parameters as a v1alpha2 reader of the project sees them. A text written
// for the v1alpha2 Project layout reads the administrators and the quota from .parameters, and gets
// them there whenever its schema declares them, as it did in that layout (see
// validate.V1alpha2Parameters). The render and the injection check both start from these parameters.
func templateParameters(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) map[string]any {
	// skip error, invalid template cannot be here due to validation
	schema, _ := validate.LoadSchema(template.Spec.ParametersSchema.OpenAPIV3Schema)
	return validate.V1alpha2Parameters(project, schema)
}

// buildValues returns the values a Helm text renders a project with. parameters are what
// templateParameters returns, or the copy of them the injection check rewrote; the defaults of the
// schema complete them here.
func buildValues(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate, parameters map[string]any) map[string]any {
	// Work on a copy of the spec so the empty-template placeholder below does not mutate the
	// caller's template (a cache-shared object reused across reconciles).
	templateSpec := template.Spec
	if len(templateSpec.ResourcesTemplate) == 0 {
		templateSpec.ResourcesTemplate = " "
	}

	// skip error, invalid template cannot be here due to validation
	schema, _ := validate.LoadSchema(templateSpec.ParametersSchema.OpenAPIV3Schema)

	preparedProject := struct {
		Name         string         `json:"projectName" yaml:"projectName"`
		TemplateName string         `json:"projectTemplateName" yaml:"projectTemplateName"`
		Parameters   map[string]any `json:"parameters" yaml:"parameters"`
	}{
		Name:         project.Name,
		TemplateName: project.Spec.ProjectTemplateName,
		Parameters:   mergeWithDefaults(schema, parameters),
	}

	return map[string]any{
		"projectTemplate": structs.Map(templateSpec),
		"project":         structs.Map(preparedProject),
	}
}

// mergeWithDefaults overlays the schema's property defaults onto the project values. It delegates to
// validate.MergeDefaults, the single implementation shared with the structured render path; it is kept
// as a thin wrapper so the helm package tests (TestMergeWithDefaults_*) keep their entry point.
func mergeWithDefaults(schema *spec.Schema, projectValues map[string]any) map[string]any {
	return validate.MergeDefaults(schema, projectValues)
}

// rollbackLatestRelease ends the pending revision a cut-off operation left, the latest of releases, so
// that the upgrade can run: Helm refuses to upgrade over a pending revision.
//
// A first install that was cut off -- the process killed, or the last write of the install lost --
// leaves revision 1 pending-install. It is marked failed, and the upgrade that follows takes it for the
// current revision, as Helm upgrades from the latest failed revision when none is deployed: the objects
// the install made stay, the missing ones are created, and the reconcile goes on. An uninstall would
// delete the objects of the revision first, and the upgrade after it would fail for want of a deployed
// revision. The caller holds the lock of the release, and only the leader writes releases.
//
// A cut-off upgrade or rollback is rolled back to the latest revision that is not pending; a pending
// revision with none before it is uninstalled.
func (c *Client) rollbackLatestRelease(ctx context.Context, releases []*release.Release) error {
	latestRelease := releases[0]

	if latestRelease.Info.Status == release.StatusPendingInstall {
		latestRelease.SetStatus(release.StatusFailed, "the install was cut off before it was recorded as deployed")
		if err := c.conf.Releases.Update(latestRelease); err != nil {
			return fmt.Errorf("record the cut-off install of the release as failed: %w", err)
		}
		return nil
	}

	if latestRelease.Version == 1 || c.opts.HistoryMax == 1 || len(releases) == 1 {
		// The uninstall deletes the objects of the revision by kind and name, and the namespace a cut-off
		// first install took over may hold a workload. Drop every Namespace from the revision before
		// uninstalling it so Helm keeps the main and additional namespaces.
		if err := c.forgetNamespaces(latestRelease.Name); err != nil {
			return err
		}
		return c.withAction(ctx, func(conf *action.Configuration) error {
			uninstall := action.NewUninstall(conf)
			uninstall.KeepHistory = false
			_, err := uninstall.Run(latestRelease.Name)
			return err
		})
	}

	previousVersion := latestRelease.Version - 1
	for i := 1; i < len(releases); i++ {
		if !releases[i].Info.Status.IsPending() {
			previousVersion = releases[i].Version
			break
		}
	}

	return c.withAction(ctx, func(conf *action.Configuration) error {
		rollback := action.NewRollback(conf)
		rollback.Version = previousVersion
		rollback.CleanupOnFail = true
		return rollback.Run(latestRelease.Name)
	})
}

// Delete deletes resources. The Helm uninstall API does not accept a context, so ctx is honoured by
// bailing out before starting a teardown that is already cancelled, and an explicit Timeout bounds
// the uninstall wait (mirroring the install/upgrade timeout) so a slow API server cannot stall it.
func (c *Client) Delete(ctx context.Context, projectName string) error {
	if c.conf == nil {
		return errRenderOnly
	}

	rel := ReleaseName(projectName)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("uninstall the '%s' release: %w", rel, err)
	}
	defer c.locks.lock(rel)()

	if err := c.forgetNamespaces(rel); err != nil {
		return err
	}

	err := c.withAction(ctx, func(conf *action.Configuration) error {
		uninstall := action.NewUninstall(conf)
		uninstall.KeepHistory = false
		uninstall.IgnoreNotFound = true
		uninstall.Timeout = c.opts.Timeout
		_, err := uninstall.Run(rel)
		return err
	})
	if err != nil {
		return fmt.Errorf("uninstall the '%s' release: %w", rel, err)
	}

	c.logger.Info("the release deleted", "release", rel)
	return nil
}

// forgetNamespaces drops the Namespace objects from the latest revision of the release, the one the
// uninstall deletes the objects of, so that the uninstall leaves the namespace alone. Helm deletes the
// objects of a release by kind and name: a namespace created under the name of the project while the
// project was being deleted would be deleted in place of the one the release made. The project
// manager deletes the namespace of the project itself, by its UID.
func (c *Client) forgetNamespaces(rel string) error {
	return c.dropFromRevisions(rel, false, isNamespace)
}

// ForgetMainNamespaceObjects drops from the latest revision of the release of the project, the one an
// uninstall deletes the objects of, the main namespace and every object in it, so that the uninstall
// leaves them alone. The project manager calls it when the namespace named like the project is no
// longer the project's -- created again by somebody else -- or is gone: Helm deletes the objects of a
// release by kind, namespace and name, so it would delete the objects of the same names that the new
// namespace holds. The objects of the old namespace went with it. Cluster-scoped objects and the
// objects of the other namespaces of the project are still deleted by the uninstall.
func (c *Client) ForgetMainNamespaceObjects(_ context.Context, projectName string) error {
	if c.conf == nil {
		return errRenderOnly
	}
	return c.dropFromRevisions(ReleaseName(projectName), false, func(kind, namespace string) bool {
		return kind == "Namespace" || namespace == projectName
	})
}

// ErrNoRelease is returned for a project that has no release yet and whose main namespace is not yet
// marked to stay out of the release (v1alpha3.Project.NamespaceOutsideRelease): the project manager marks
// it before the first install.
var ErrNoRelease = errors.New("the project has no release yet")

// ErrNamespaceInRelease is returned for a project whose main namespace stays out of its release while a
// stored revision of the release still holds it: nothing is rendered until ForgetNamespace takes the
// namespace out of the revisions.
var ErrNamespaceInRelease = errors.New("the namespace of the project is still in its release")

// ForgetNamespace takes the Namespace objects out of every stored revision of the release of the
// project, so that no upgrade, rollback or uninstall of it deletes or applies the namespace. The project
// manager calls it once the namespace carries the keep annotation, which stops an upgrade from deleting
// it should a revision ever hold it again.
func (c *Client) ForgetNamespace(_ context.Context, projectName string) error {
	if c.conf == nil {
		return errRenderOnly
	}
	return c.dropNamespacesFromRevisions(ReleaseName(projectName), true)
}

// ReleasedNamespace returns the main namespace as the stored revisions of the release of the project
// hold it, or nil when none does (see releasedNamespace).
func (c *Client) ReleasedNamespace(_ context.Context, projectName string) (*ReleasedNamespace, error) {
	if c.conf == nil {
		return nil, errRenderOnly
	}
	rel := ReleaseName(projectName)
	history, err := c.conf.Releases.History(rel)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get the history of the '%s' release: %w", rel, err)
	}
	released, err := releasedNamespace(history)
	if err != nil {
		return nil, fmt.Errorf("read the history of the '%s' release: %w", rel, err)
	}
	return released, nil
}

// revisionsHoldNamespace reports whether a manifest of the revisions has a Namespace object. A manifest
// that does not parse may hold one, and counts as if it did.
func revisionsHoldNamespace(revisions []*release.Release) bool {
	for _, revision := range revisions {
		// Most revisions name no Namespace at all, and these need no parsing.
		if revision == nil || !strings.Contains(revision.Manifest, "Namespace") {
			continue
		}
		if _, held, err := withoutObjects(revision.Manifest, isNamespace); err != nil || held {
			return true
		}
	}
	return false
}

// dropNamespacesFromRevisions drops the Namespace objects from the latest revision of the release, or
// from every revision when every is set, and reports nothing for a release that does not exist.
func (c *Client) dropNamespacesFromRevisions(rel string, every bool) error {
	return c.dropFromRevisions(rel, every, isNamespace)
}

// isNamespace picks the Namespace objects of a manifest.
func isNamespace(kind, _ string) bool { return kind == "Namespace" }

// dropFromRevisions drops the objects drop picks from the latest revision of the release, or from every
// revision when every is set, and stores the revisions it changed; a release that does not exist has
// nothing to drop.
func (c *Client) dropFromRevisions(rel string, every bool, drop func(kind, namespace string) bool) error {
	return c.editReleaseManifests(rel, every, func(manifest string) (string, bool, error) { return withoutObjects(manifest, drop) })
}

func (c *Client) editReleaseManifests(rel string, every bool, edit func(string) (string, bool, error)) error {
	history, err := c.conf.Releases.History(rel)
	if errors.Is(err, driver.ErrReleaseNotFound) || err == nil && len(history) == 0 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get the history of the '%s' release: %w", rel, err)
	}
	releaseutil.SortByRevision(history)
	if !every {
		history = history[len(history)-1:]
	}

	for _, revision := range history {
		manifest, dropped, err := edit(revision.Manifest)
		if err != nil {
			return fmt.Errorf("read the manifest of revision %d of the '%s' release: %w", revision.Version, rel, err)
		}
		if !dropped {
			continue
		}
		revision.Manifest = manifest
		if err := c.conf.Releases.Update(revision); err != nil {
			return fmt.Errorf("drop objects from revision %d of the '%s' release: %w", revision.Version, rel, err)
		}
	}
	return nil
}

// AnalyzeRendered renders the legacy project template and returns the roleRefs of every binding object
// it declares (RoleBinding, ClusterRoleBinding, ProjectRoleBinding, ClusterProjectRoleBinding). They
// are a pure function of the rendered manifests, so this is used on the up-to-date path where the
// release apply short-circuits without post-rendering. It runs on a copy of the project so it does not
// mutate the caller's status.
func (c *Client) AnalyzeRendered(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) (ReleaseOutcome, error) {
	manifests, err := c.renderTemplate(project, template, templateParameters(project, template))
	if err != nil {
		return ReleaseOutcome{}, err
	}

	renderer := newPostRenderer(project.DeepCopy(), nil, c.logger, false)
	if _, err = renderer.Run(bytes.NewBufferString(manifests)); err != nil {
		return ReleaseOutcome{}, fmt.Errorf("post render: %w", err)
	}

	return ReleaseOutcome{RoleRefs: renderer.referencedRoles, Namespace: renderer.namespace}, nil
}

// AnalyzeManifests returns the binding roleRefs of natively rendered manifests (the
// schema-based equivalent of AnalyzeRendered). It runs the post-renderer on a copy of the project so
// it does not mutate the caller's status.
func (c *Client) AnalyzeManifests(project *v1alpha3.Project, manifests string) (ReleaseOutcome, error) {
	renderer := newPostRenderer(project.DeepCopy(), nil, c.logger, false)
	renderer.manifests = manifests
	if _, err := renderer.Run(bytes.NewBuffer(nil)); err != nil {
		return ReleaseOutcome{}, fmt.Errorf("post render: %w", err)
	}
	return ReleaseOutcome{RoleRefs: renderer.referencedRoles, Namespace: renderer.namespace}, nil
}

// ValidateManifests checks natively rendered manifests for the namespace-override warning (the
// schema-based equivalent of ValidateRender).
func (c *Client) ValidateManifests(project *v1alpha3.Project, manifests string) error {
	renderer := newPostRenderer(project, nil, c.logger, false)
	renderer.manifests = manifests
	if _, err := renderer.Run(bytes.NewBuffer(nil)); err != nil {
		return fmt.Errorf("post render: %w", err)
	}
	return renderer.warning
}

// ValidateRender tests project render
func (c *Client) ValidateRender(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) error {
	parameters := templateParameters(project, template)
	manifests, err := c.renderTemplate(project, template, parameters)
	if err != nil {
		return err
	}

	// Before post-rendering: injected manifests tend to fail there too, and "post render: yaml: line
	// 6: ..." says nothing about the parameter that caused it. Reuses the render above rather than
	// asking for its own.
	if err = c.ensureRenderedParametersStayValues(project, template, parameters, manifests); err != nil {
		return err
	}

	renderer := newPostRenderer(project, nil, c.logger, false)
	if _, err = renderer.Run(bytes.NewBufferString(manifests)); err != nil {
		return fmt.Errorf("post render: %w", err)
	}

	return renderer.warning
}

// RenderTemplate renders the Helm text of a legacy project template for the project as it is, before
// the post-renderer: what the template itself says about the objects of the project.
func (c *Client) RenderTemplate(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate) (string, error) {
	return c.renderTemplate(project, template, templateParameters(project, template))
}

// renderTemplate renders a legacy resourcesTemplate template from parameters (see buildValues) without
// touching the cluster.
func (c *Client) renderTemplate(project *v1alpha3.Project, template *v1alpha1.ProjectTemplate, parameters map[string]any) (string, error) {
	return renderChart(buildChart(c.templates, project.Name), buildValues(project, template, parameters), project.Name)
}

// renderChart renders the chart of a project release with the values, the way the upgrade renders it
// before the post-renderer.
func renderChart(ch *chart.Chart, chartValues map[string]any, projectName string) (string, error) {
	values, err := chartutil.ToRenderValues(ch, chartValues, chartutil.ReleaseOptions{
		Name:      ReleaseName(projectName),
		Namespace: projectName,
	}, nil)
	if err != nil {
		return "", fmt.Errorf("render values: %w", err)
	}

	rendered, err := engine.Render(ch, values)
	if err != nil {
		return "", fmt.Errorf("render chart: %w", err)
	}

	buf := new(strings.Builder)
	for _, file := range rendered {
		buf.WriteString(file)
	}

	return buf.String(), nil
}
