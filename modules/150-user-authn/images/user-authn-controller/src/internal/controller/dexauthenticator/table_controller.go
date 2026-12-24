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

package dexauthenticator

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"user-authn-controller/internal/adoption"
	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/migration"
	"user-authn-controller/internal/naming"
)

// laggingCacheRecheck is when the tables are built again after an object was missing from the
// cache but not from the API.
const laggingCacheRecheck = 2 * time.Second

// tablesRequest is the one request of the table reconciler: it builds the tables of both
// instances in one pass, since the object an instance chooses by a host is one in the whole cluster.
var tablesRequest = reconcile.Request{NamespacedName: types.NamespacedName{Namespace: naming.DexNamespace, Name: "client-tables"}}

// TableReconciler keeps the table of the clients of every shared dex-authenticator instance: a
// record per DexAuthenticator with the secrets of its Dex client and of its cookies, in a Secret
// the pods of the instance mount.
type TableReconciler struct {
	client client.Client
	// reader bypasses the cache: the table Secrets are read through it, since the cache holds the
	// metadata of Secrets only, and an object missing from the cache is looked for through it
	// before its record goes.
	reader client.Reader
	log    logr.Logger

	state   *State
	notify  chan<- event.GenericEvent
	metrics *Metrics
	// legacy reads the secrets of the objects that had a dex-authenticator of their own.
	legacy *migration.DexAuthenticatorLegacy
	// gatewayAPI tells that HTTPRoute objects are watched.
	gatewayAPI bool
	// referenceGrants tells that the cluster has ReferenceGrant objects: the reconciler keeps the
	// grants of the namespaces with a served DexAuthenticator (syncReferenceGrants).
	referenceGrants bool
	// namespaceAccess tells whether the cluster can check requiredAccess; nil in the tests that do
	// not set it, where it can.
	namespaceAccess NamespaceAccessAPI
	// projects read the namespaces and projects requiredAccess names; nil in the tests that do not
	// set it, where no namespace and no project is found.
	projects ProjectReader
	// watchProjects tells that the Projects of multitenancy-manager and the service RoleBindings
	// of their grants are watched.
	watchProjects bool
	// refs are the namespaces and projects the objects referred to at the last build; the watches
	// of namespaces, projects and RoleBindings build the tables again only for them.
	refs refsHolder
	// instances tell the fields of a record the pods of an instance apply; nil: none. supports is
	// the last answer of each instance, for the time its pods do not answer.
	instances InstanceStatus
	supports  map[string][]string
	// scopes tell the cluster-scoped resources; nil in the tests that do not set it: namespaced.
	scopes ResourceScopes

	now func() time.Time
	// limit is how many bytes the two keys of a table Secret may take, and share how many of them
	// the records of one namespace may take.
	limit int
	share int

	// highest is the highest generation of a table read or built since the start.
	highest int64

	// generations are the generations of the records written since the start. Reconcile is the
	// only one to touch them, and the controller runs it one at a time.
	generations map[types.NamespacedName]int64
}

// NewTableReconciler constructs a TableReconciler. Decisions go to state, and the objects they
// change to notify.
func NewTableReconciler(c client.Client, reader client.Reader, log logr.Logger, state *State, notify chan<- event.GenericEvent, metrics *Metrics, legacy *migration.DexAuthenticatorLegacy, gatewayAPI bool) *TableReconciler {
	return &TableReconciler{
		client:      c,
		reader:      reader,
		log:         log,
		state:       state,
		notify:      notify,
		metrics:     metrics,
		legacy:      legacy,
		gatewayAPI:  gatewayAPI,
		now:         time.Now,
		limit:       TableLimit,
		share:       NamespaceShare,
		generations: map[types.NamespacedName]int64{},
		supports:    map[string][]string{},
	}
}

// hasChecks reports whether the record of the object a in t, made for this very object, carries
// every check a asks for: the pods of the instance applied them when it was written.
func hasChecks(t table, a Authenticator) bool {
	record, found := t.record(a.Key())
	if !found || t.owners[a.Key().String()] != a.UID {
		return false
	}
	return (a.RequiredPermission == nil || record.RequiredPermission != nil) && (a.RequiredAccess == nil || record.RequiredAccess != nil)
}

// readSettings returns the settings of the module, and false when the chart does not render them.
func readSettings(ctx context.Context, c client.Client) (Settings, bool, error) {
	cm := &corev1.ConfigMap{}
	err := c.Get(ctx, types.NamespacedName{Namespace: naming.DexNamespace, Name: SettingsConfigMapName}, cm)
	if apierrors.IsNotFound(err) {
		return Settings{}, false, nil
	}
	if err != nil {
		return Settings{}, false, fmt.Errorf("get ConfigMap %s: %w", SettingsConfigMapName, err)
	}
	settings, err := ParseSettings(cm)
	if err != nil {
		return Settings{}, false, reconcile.TerminalError(err)
	}
	return settings, true, nil
}

// Reconcile builds the tables of the instances from the DexAuthenticator objects and writes the
// ones that changed.
func (r *TableReconciler) Reconcile(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
	settings, ok, err := readSettings(ctx, r.client)
	if err != nil || !ok {
		return reconcile.Result{}, err
	}

	in := buildInput{
		invalid:     map[types.NamespacedName]invalidObject{},
		previous:    map[string]table{},
		retained:    map[types.NamespacedName]bool{},
		generations: r.generations,
		settings:    settings,
		now:         r.now(),
		limit:       r.limit,
		newSecrets:  newSecrets,

		namespaceShare: r.share,
	}

	// The tables as they are: the gate of the checks reads the records the objects have.
	secrets := make(map[string]*corev1.Secret, 2)
	for _, instance := range naming.AuthenticatorInstances() {
		secret, previous, err := r.readTable(ctx, instance)
		if err != nil {
			return reconcile.Result{}, err
		}
		secrets[instance], in.previous[instance] = secret, previous
	}

	// recheckNamespaceAccess tells that an object asks for requiredAccess: whether the cluster can
	// check it changes with nothing the reconciler watches.
	recheckNamespaceAccess := false
	// recheckSupport tells that an object waits for the pods of its instance to apply its checks:
	// they report it when they are replaced, which no object of the cluster tells the reconciler.
	recheckSupport := false
	in.compress = make(map[string]bool)
	for instance, previous := range in.previous {
		in.compress[instance] = previous.compressed
		if !previous.compressed && settings.CompressTables {
			ready, err := r.compressionReady(ctx, instance)
			if err != nil {
				return reconcile.Result{}, err
			}
			in.compress[instance] = ready
			recheckSupport = recheckSupport || !ready
		}
	}
	// recheckScope tells that an object asks for requiredPermission: the scope of its resource comes
	// from discovery, which no object of the cluster tells the reconciler about.
	recheckScope := false
	projects := r.projects
	if projects == nil {
		projects = noProjects{}
	}
	resolver := newAccessResolver(projects)
	list := controller.List(controller.DexAuthenticatorGVK)
	if err := r.client.List(ctx, list); err != nil {
		return reconcile.Result{}, fmt.Errorf("list DexAuthenticators: %w", err)
	}
	live := make(map[types.NamespacedName]struct{}, len(list.Items))
	for i := range list.Items {
		obj := &list.Items[i]
		if obj.GetDeletionTimestamp() != nil {
			// As good as gone: its routes are being removed, and its record goes after them.
			continue
		}
		key := client.ObjectKeyFromObject(obj)
		live[key] = struct{}{}
		a, err := Decode(obj)
		if err != nil {
			in.invalid[key] = invalidObject{uid: obj.GetUID(), generation: obj.GetGeneration(), err: err}
			continue
		}
		if a.RequiredAccess != nil {
			recheckNamespaceAccess = true
			if a.Access, err = resolver.resolve(ctx, a); err != nil {
				return reconcile.Result{}, fmt.Errorf("resolve requiredAccess of DexAuthenticator %s: %w", key, err)
			}
		}
		if a.RequiredPermission != nil && r.scopes != nil {
			recheckScope = true
			cluster, known, unlisted := r.scopes.ClusterScoped(a.RequiredPermission.Group, a.RequiredPermission.Resource)
			if !known {
				// Checked in the namespace, a cluster-scoped resource would be granted by a
				// RoleBinding there: the object stays as it was until the scope is known.
				in.invalid[key] = invalidObject{
					uid: a.UID, generation: a.Generation, reason: ReasonPermissionScopeUnknown,
					message: fmt.Sprintf("The discovery of the API server does not answer for the resource %s of requiredPermission, so it is not known whether the resource is cluster-wide.", permissionResource(a.RequiredPermission)),
				}
				continue
			}
			a.RequiredPermission.ClusterScoped = cluster && !a.RequiredPermission.namesNamespace(a.Namespace)
			a.PermissionUnlisted = unlisted
		}
		if refused, ok := r.refuseRestricted(ctx, a, in.previous); ok {
			in.invalid[key] = refused
			if refused.reason == ReasonRequiredPermissionNotSupported {
				recheckSupport = true
			}
			continue
		}
		in.authenticators = append(in.authenticators, a)
	}

	r.refs.set(resolver.refs)

	var result reconcile.Result
	for _, instance := range naming.AuthenticatorInstances() {
		for _, record := range in.previous[instance].file.Clients {
			key := record.key()
			if _, isLive := live[key]; isLive {
				continue
			}
			keep, lagging, err := r.keepsRecord(ctx, key)
			if err != nil {
				return reconcile.Result{}, err
			}
			if keep {
				in.retained[key] = true
				// A legacy record can outlive its owner while its routes drain.
				// Keep JSON until the record can be removed with the routes.
				if in.previous[instance].owners[key.String()] == "" {
					in.compress[instance] = false
					recheckSupport = true
				}
			}
			if lagging {
				result.RequeueAfter = laggingCacheRecheck
			}
		}
	}

	in.routed = map[types.NamespacedName][]string{}
	for _, a := range in.authenticators {
		previous := in.previous[a.Instance()]
		if _, found := previous.record(a.Key()); found && previous.owners[a.Key().String()] == a.UID {
			continue
		}
		hosts, err := r.routedHosts(ctx, a.Key())
		if err != nil {
			return reconcile.Result{}, err
		}
		if len(hosts) > 0 {
			in.routed[a.Key()] = hosts
		}
	}

	for _, previous := range in.previous {
		r.highest = max(r.highest, previous.file.Generation)
	}
	in.floor = r.highest
	if in.imported, err = r.importSecrets(ctx, in); err != nil {
		return reconcile.Result{}, err
	}

	built, err := buildTables(in)
	if err != nil {
		return reconcile.Result{}, err
	}
	// Remembered before the tables are written, as the generations of the records below are.
	for _, next := range built.tables {
		r.highest = max(r.highest, next.file.Generation)
	}
	// The generations are remembered before the tables are written. A pass that fails after it
	// wrote one of them is followed by one that finds that table as it should be: its records must
	// get the generation they were written with, not the one remembered before the failed pass, or
	// a route would be made for a record no pod has loaded yet. A record that was not written
	// differs from the table on the next pass and gets a newer generation.
	generations := make(map[types.NamespacedName]int64, len(built.entries))
	for key, entry := range built.entries {
		if entry.Record != nil {
			generations[key] = entry.Generation
		}
	}
	r.generations = generations

	for _, instance := range naming.AuthenticatorInstances() {
		next := built.tables[instance]
		if !next.changed && secrets[instance] != nil {
			continue
		}
		if err := r.writeTable(ctx, instance, secrets[instance], next); err != nil {
			return reconcile.Result{}, err
		}
	}

	r.metrics.observe(in.authenticators, built, r.limit)
	r.announce(ctx, r.state.set(maps.Clone(built.entries)))
	if r.referenceGrants {
		if err := r.syncReferenceGrants(ctx, built.entries); err != nil {
			return reconcile.Result{}, err
		}
	}
	if recheckNamespaceAccess && (result.RequeueAfter == 0 || result.RequeueAfter > namespaceAccessRecheck) {
		result.RequeueAfter = namespaceAccessRecheck
	}
	if recheckSupport && (result.RequeueAfter == 0 || result.RequeueAfter > supportRecheck) {
		result.RequeueAfter = supportRecheck
	}
	if recheckScope && (result.RequeueAfter == 0 || result.RequeueAfter > scopeRecheck) {
		result.RequeueAfter = scopeRecheck
	}
	return result, nil
}

// supportRecheck is when the tables are built again while an object waits for the pods of its
// instance to apply its checks: about the time a pod of a rollout takes to start.
const supportRecheck = 10 * time.Second

// refuseRestricted returns the decision about an object that asks for a check of the user beyond
// its lists, requiredPermission or requiredAccess, which its instance cannot apply, and
// whether there is one. Such a record would let in the users the object keeps out.
//
// A field goes into the record only when every pod of the instance reports it applies it: a pod
// that does not know a field refuses the whole table, and a pod that kept an older table would
// serve the object without the check. Until then an object that has a record keeps it as it was,
// so that nobody gets more than before the fields were set, and the condition tells that the
// restriction does not apply yet; a new object gets none. An API that cannot tell is no reason to
// refuse: the instance answers a check it cannot make with an error, never with an allow.
//
// An object that asks for requiredAccess in a cluster without the API to check it lets nobody in
// until the field goes or the API comes. It keeps its record, with its secrets, and the record gets
// requiredAccess, which the instance cannot check and so answers with an
// error to everybody: a single answer of the discovery that the API is not there, as from an API
// server that has not registered it yet, ends no session. Only when the instance does not apply
// the field yet the object loses its record instead.
//
// Pods that do not answer tell nothing: the last answer of the instance stands, and with none an
// object whose record already has its checks keeps going, so that a pod that is slow for a moment
// does not close the objects it serves.
func (r *TableReconciler) refuseRestricted(ctx context.Context, a Authenticator, previous map[string]table) (invalidObject, bool) {
	if !a.restricted() {
		return invalidObject{}, false
	}
	refused := invalidObject{uid: a.UID, generation: a.Generation}
	applies, answered := r.instanceApplies(ctx, a.Instance(), a.checkFields()...)
	if a.RequiredAccess != nil && r.namespaceAccess != nil {
		if available, known := r.namespaceAccess.Available(); known && !available {
			refused.reason = ReasonNamespaceAccessUnavailable
			refused.message = fmt.Sprintf("requiredAccess is checked with the NamespaceAccessReview API of %s. The cluster does not serve it. The API needs the enableMultiTenancy setting of the user-authz module.",
				NamespaceAccessGroupVersion)
			if appliesAccess, _ := r.instanceApplies(ctx, a.Instance(), fieldRequiredAccess); appliesAccess {
				flag, _ := r.instanceApplies(ctx, a.Instance(), fieldRequiredAccessUnavailable)
				refused.denyAll = unavailableAccess(a, flag)
			} else {
				refused.dropRecord = true
			}
			return refused, true
		}
	}
	switch {
	case applies:
		return invalidObject{}, false
	case !answered && hasChecks(previous[a.Instance()], a):
		return invalidObject{}, false
	}
	refused.reason = ReasonRequiredPermissionNotSupported
	refused.message = fmt.Sprintf("Not every pod of the %s instance applies requiredPermission and requiredAccess yet.", a.Instance())
	if !answered {
		refused.message = fmt.Sprintf("The pods of the %s instance do not answer, so it is not known whether they apply requiredPermission and requiredAccess.", a.Instance())
	}
	return refused, true
}

// instanceApplies tells whether every pod of instance applies fields, by the answer of the pods now
// or, when they do not answer, by their last one, and whether there is an answer at all.
func (r *TableReconciler) instanceApplies(ctx context.Context, instance string, fields ...string) (bool, bool) {
	if r.instances == nil {
		return false, false
	}
	status, err := r.instances.Loaded(ctx, instance, 0)
	if err == nil {
		r.supports[instance] = status.Supports
		return status.supports(fields...), true
	}
	if last, known := r.supports[instance]; known {
		return LoadStatus{Supports: last}.supports(fields...), true
	}
	return false, false
}

// importSecrets reads the secrets of the objects that have no record yet from the Secret of the
// dex-authenticator the module chart used to render for them, where there is one.
func (r *TableReconciler) importSecrets(ctx context.Context, in buildInput) (map[types.NamespacedName]migration.DexAuthenticatorSecrets, error) {
	imported := map[types.NamespacedName]migration.DexAuthenticatorSecrets{}
	for _, a := range in.authenticators {
		previous := in.previous[a.Instance()]
		if _, found := previous.record(a.Key()); found && previous.owners[a.Key().String()] == a.UID {
			continue
		}
		secrets, ok, err := r.legacy.Secrets(ctx, a.Key())
		if err != nil {
			return nil, err
		}
		if ok {
			imported[a.Key()] = secrets
		}
	}
	return imported, nil
}

// readTable reads the table Secret of an instance; nil and an empty table when there is none. A
// corrupt legacy table is rebuilt as before. Never rotate credentials on a gzip decode error.
func (r *TableReconciler) readTable(ctx context.Context, instance string) (*corev1.Secret, table, error) {
	secret := &corev1.Secret{}
	key := types.NamespacedName{Namespace: naming.DexNamespace, Name: TableSecretName(instance)}
	err := r.reader.Get(ctx, key, secret)
	if apierrors.IsNotFound(err) {
		return nil, table{owners: map[string]types.UID{}}, nil
	}
	if err != nil {
		return nil, table{}, fmt.Errorf("get Secret %s: %w", key, err)
	}
	if secret.Annotations[tableFormatKey] == "gzip" && !isGzip(secret.Data[TableKey]) {
		return nil, table{}, fmt.Errorf("missing gzip data for table %s", key)
	}
	previous, err := parseTable(secret.Data)
	if err != nil {
		if isGzip(secret.Data[TableKey]) || isGzip(secret.Data[OwnersKey]) {
			return nil, table{}, fmt.Errorf("read compressed table %s: %w", key, err)
		}
		r.log.Error(err, "the table cannot be read, writing it anew: the sessions of its clients are lost", "secret", key.Name)
		return secret, table{owners: map[string]types.UID{}}, nil
	}
	return secret, previous, nil
}

// keepsRecord reports whether the record of key, which is not among the objects of the cache,
// stays in the table, and whether it stays only because the cache lags behind the API. An object that is missing from the cache only keeps it: taking the record
// of a living object away and giving it back would change its secrets and sign its users out. A
// deleted object keeps it while it has a route: the route goes first, so that no request for its
// host reaches an instance that no longer knows the host.
func (r *TableReconciler) keepsRecord(ctx context.Context, key types.NamespacedName) (bool, bool, error) {
	live := controller.Object(controller.DexAuthenticatorGVK)
	switch err := r.reader.Get(ctx, key, live); {
	case err == nil:
		if live.GetDeletionTimestamp() == nil {
			return true, true, nil
		}
	case !apierrors.IsNotFound(err):
		return false, false, fmt.Errorf("get DexAuthenticator %s: %w", key, err)
	}

	routes, err := r.hasRoutes(ctx, key)
	if err != nil {
		return false, false, err
	}
	return routes, false, nil
}

// hasRoutes reports whether an Ingress or an HTTPRoute of the object key is left.
func (r *TableReconciler) hasRoutes(ctx context.Context, key types.NamespacedName) (bool, error) {
	ingresses, httpRoutes, err := listRoutes(ctx, r.client, key, r.gatewayAPI)
	return len(ingresses)+len(httpRoutes) > 0, err
}

// routedHosts are the hosts the routes of the object key lead to it by the host: those of its
// HTTPRoute objects and of its Ingress objects that do not send the name of its Service. Only the
// routes with the heritage label count: the label-objects.deckhouse.io policy lets no user create
// or change an object with it, so a user of a namespace cannot make a route claim a host for an
// object of the namespace.
func (r *TableReconciler) routedHosts(ctx context.Context, key types.NamespacedName) ([]string, error) {
	ingresses, httpRoutes, err := listRoutes(ctx, r.client, key, r.gatewayAPI)
	if err != nil {
		return nil, err
	}
	var hosts []string
	add := func(host string) {
		if host = strings.ToLower(host); host != "" && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	for i := range ingresses {
		ingress := &ingresses[i]
		if ingress.Labels[labelHeritage] != heritageValue {
			continue
		}
		if _, viaService := ingress.Annotations[upstreamVhostAnnotation]; viaService {
			continue
		}
		for _, rule := range ingress.Spec.Rules {
			add(rule.Host)
		}
	}
	for i := range httpRoutes {
		route := &httpRoutes[i]
		if route.GetLabels()[labelHeritage] != heritageValue {
			continue
		}
		names, _, err := unstructured.NestedStringSlice(route.Object, "spec", "hostnames")
		if err != nil {
			continue
		}
		for _, name := range names {
			add(name)
		}
	}
	return hosts, nil
}

// tableLabels are the labels of a table Secret: the controller finds its Secrets by the last one.
func tableLabels(instance string) map[string]string {
	return map[string]string{
		labelHeritage:           heritageValue,
		labelModule:             moduleValue,
		InstanceAppLabel:        InstanceAppValue,
		InstanceLabel:           instance,
		adoption.ManagedByLabel: adoption.ManagedByValue,
	}
}

func (r *TableReconciler) writeTable(ctx context.Context, instance string, current *corev1.Secret, next builtTable) error {
	data := next.packed.data
	if !next.compressed {
		var err error
		data, err = next.data()
		if err != nil {
			return err
		}
	}
	name := TableSecretName(instance)

	if current == nil {
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: naming.DexNamespace, Labels: tableLabels(instance)},
			Type:       corev1.SecretTypeOpaque,
			Data:       data,
		}
		if next.compressed {
			secret.Annotations = map[string]string{tableFormatKey: "gzip"}
		}
		if err := r.client.Create(ctx, secret); err != nil {
			return fmt.Errorf("create Secret %s: %w", name, err)
		}
		r.log.Info("wrote the table", "instance", instance, "generation", next.file.Generation, "clients", len(next.file.Clients))
		return nil
	}

	updated := current.DeepCopy()
	if updated.Labels == nil {
		updated.Labels = make(map[string]string, 5)
	}
	maps.Copy(updated.Labels, tableLabels(instance))
	updated.Data = data
	if next.compressed {
		if updated.Annotations == nil {
			updated.Annotations = map[string]string{}
		}
		updated.Annotations[tableFormatKey] = "gzip"
	}
	// The resourceVersion of the Secret that was read makes a write over a newer table fail.
	if err := r.client.Update(ctx, updated); err != nil {
		return fmt.Errorf("update Secret %s: %w", name, err)
	}
	r.log.Info("wrote the table", "instance", instance, "generation", next.file.Generation, "clients", len(next.file.Clients))
	return nil
}

// announce sends the objects whose decision changed to the reconciler of their objects.
func (r *TableReconciler) announce(ctx context.Context, keys []types.NamespacedName) {
	for _, key := range keys {
		obj := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}
		select {
		case r.notify <- event.GenericEvent{Object: obj}:
		case <-ctx.Done():
			return
		}
	}
}

// unavailableAccess is requiredAccess the record of the object gets while the cluster cannot check
// it: exactly the groups it resolved to, none included, never a group the object does not ask for,
// so that the record lets nobody in beyond the object once the API comes back before the record
// changes. With flag, which every pod of the instance applies, the record says so: the instance
// answers with an error, not a deny, whatever the groups. Without it a pod asks the API for the
// groups it has, which fails while the API is not there, and denies an access with no group.
func unavailableAccess(a Authenticator, flag bool) *recordAccess {
	access := a.Access.record()
	if access == nil {
		access = &recordAccess{AnyOf: [][]string{}}
	}
	access.Unavailable = flag
	return access
}

// refsHolder keeps the namespaces and projects referred to by requiredAccess for the event handlers,
// which run apart from Reconcile.
type refsHolder struct {
	mu   sync.RWMutex
	refs accessRefs
}

func (h *refsHolder) set(refs accessRefs) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refs = refs
}

// namespace reports whether the namespace is referred to, by itself or as one of a referred project.
func (h *refsHolder) namespace(name string, projects ...string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, ok := h.refs.namespaces[name]; ok {
		return true
	}
	for _, project := range projects {
		if _, ok := h.refs.projects[project]; ok && project != "" {
			return true
		}
	}
	return false
}

// project reports whether the project is referred to.
func (h *refsHolder) project(name string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.refs.projects[name]
	return ok
}

// noProjects finds no namespace and no project.
type noProjects struct{}

func (noProjects) Namespace(context.Context, string) (*metav1.PartialObjectMetadata, error) {
	return nil, nil
}

func (noProjects) Project(context.Context, string) (*unstructured.Unstructured, error) {
	return nil, nil
}

func (noProjects) GrantBindings(context.Context, string, string) ([]metav1.PartialObjectMetadata, error) {
	return nil, nil
}

func (noProjects) Enabled() bool { return false }

const tableFormatKey = "user-authn.deckhouse.io/client-table-format"

// compressionReady checks both sides of the format change. A previous leader
// can still write JSON and would replace a gzip table with fresh secrets.
// Read directly from the API: the pod informer only sees the proxies.
func (r *TableReconciler) compressionReady(ctx context.Context, instance string) (bool, error) {
	for _, name := range []string{"dexclient-controller", instance} {
		var deployment appsv1.Deployment
		key := types.NamespacedName{Namespace: naming.DexNamespace, Name: name}
		if err := r.reader.Get(ctx, key, &deployment); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("check table format on %s: %w", key, err)
		}
		desired := deployment.Spec.Replicas
		status := deployment.Status
		if deployment.Spec.Selector == nil || len(deployment.Spec.Selector.MatchLabels) == 0 ||
			deployment.DeletionTimestamp != nil || deployment.Spec.Template.Labels[tableFormatKey] != "gzip" ||
			desired == nil || *desired == 0 || status.ObservedGeneration < deployment.Generation ||
			status.UpdatedReplicas != *desired || status.AvailableReplicas != *desired || status.Replicas != *desired {
			return false, nil
		}
		var pods corev1.PodList
		if err := r.reader.List(ctx, &pods, client.InNamespace(naming.DexNamespace), client.MatchingLabels(deployment.Spec.Selector.MatchLabels)); err != nil {
			return false, fmt.Errorf("list pods of %s: %w", key, err)
		}
		if len(pods.Items) != int(*desired) {
			return false, nil
		}
		for i := range pods.Items {
			pod := &pods.Items[i]
			if pod.DeletionTimestamp != nil || pod.Labels[tableFormatKey] != "gzip" || !isReady(pod) {
				return false, nil
			}
		}
	}
	return true, nil
}
