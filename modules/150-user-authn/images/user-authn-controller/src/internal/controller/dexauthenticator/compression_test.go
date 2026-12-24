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
	"bytes"
	"compress/gzip"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"user-authn-controller/internal/naming"
)

func TestCompressedTableMigration(t *testing.T) {
	settings := testSettings
	settings.CompressTables = true
	instance := naming.UserAuthenticatorInstance
	env := newTestEnv(t, settings, false, authenticatorObject("shop", "app", 0, "app.example.com"))
	ctx := t.Context()
	create := func(obj client.Object) {
		t.Helper()
		if err := env.client.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	env.buildTables()
	before := env.table(instance)
	if before.compressed {
		t.Fatal("missing deployments permitted conversion")
	}
	for _, name := range []string{"dexclient-controller", instance} {
		labels := map[string]string{"app": name, tableFormatKey: "gzip"}
		d := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: naming.DexNamespace, Generation: 1},
			Spec: appsv1.DeploymentSpec{
				Replicas: ptr.To(int32(1)),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}},
			},
			Status: appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1, Replicas: 1},
		}
		create(d)
		create(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: naming.DexNamespace, Labels: labels},
			Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}})
	}
	for _, name := range []string{"dexclient-controller", instance} {
		old := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: "old", Namespace: naming.DexNamespace, Labels: map[string]string{"app": name},
			Finalizers: []string{"test.deckhouse.io/hold"},
		}}
		create(old)
		if err := env.client.Delete(ctx, old); err != nil {
			t.Fatal(err)
		}
		env.buildTables()
		if env.table(instance).compressed {
			t.Fatalf("converted with terminating %s", name)
		}
		if err := env.client.Get(ctx, client.ObjectKeyFromObject(old), old); err != nil {
			t.Fatal(err)
		}
		old.Finalizers = nil
		if err := env.client.Update(ctx, old); err != nil {
			t.Fatal(err)
		}
	}
	env.buildTables()
	after := env.table(instance)
	if !after.compressed || after.file.Generation <= before.file.Generation ||
		!reflect.DeepEqual(before.file.Clients, after.file.Clients) || !reflect.DeepEqual(before.owners, after.owners) {
		t.Fatal("format transition lost records or did not advance generation")
	}
	if env.table(naming.SystemAuthenticatorInstance).compressed {
		t.Fatal("converted a different instance without its pods")
	}
	env.buildTables()
	if !reflect.DeepEqual(after, env.table(instance)) {
		t.Fatal("unnecessary rewrite")
	}
	var secret corev1.Secret
	key := keyOf(naming.DexNamespace, TableSecretName(instance))
	if err := env.client.Get(ctx, key, &secret); err != nil {
		t.Fatal(err)
	}
	secret.Data[OwnersKey] = secret.Data[OwnersKey][:10]
	if err := env.client.Update(ctx, &secret); err != nil {
		t.Fatal(err)
	}
	if _, err := env.tables.Reconcile(ctx, tablesRequest); err == nil {
		t.Fatal("accepted corrupt owners")
	}
	var unchanged corev1.Secret
	if err := env.client.Get(ctx, key, &unchanged); err != nil || unchanged.ResourceVersion != secret.ResourceVersion {
		t.Fatal("rewrote corrupt table")
	}
}

func TestCompressedTableCapacity(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	var apps []Authenticator
	for i := range 900 {
		id := string(uuid.NewUUID())
		a := testAuthenticator("vdi-workspaces", "da-"+id, i, string(uuid.NewUUID())+"-http.apps.cluster.platform.example.com")
		a.UID = uuid.NewUUID()
		apps = append(apps, a)
	}
	apps = append(apps, testAuthenticator("other", "app", 1000, "other.example.com"))
	in := testInput(apps...)
	in.newSecrets = newSecrets
	old := build(t, in)
	if len(old.tables[instance].file.Clients) >= len(apps) {
		t.Fatal("test data must exceed legacy quota")
	}
	in = next(old, apps...)
	in.newSecrets = newSecrets
	in.compress = map[string]bool{instance: true}
	upgraded := build(t, in).tables[instance]
	if len(upgraded.file.Clients) != len(apps) || upgraded.size > TableLimit || upgraded.packed.shares["vdi-workspaces"] > NamespaceShare {
		t.Fatal("expected 900 clients and a second namespace to fit")
	}
	parsed, err := parseTable(upgraded.packed.data)
	if err != nil || !reflect.DeepEqual(parsed, upgraded.table) {
		t.Fatal("compressed table did not round-trip", err)
	}
	for _, r := range old.tables[instance].file.Clients {
		got, ok := parsed.record(r.key())
		if !ok || !reflect.DeepEqual(got, r) {
			t.Fatal("lost migrated client", r.key())
		}
	}
}

func TestCompressedTableFull(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	first := testAuthenticator("shop", "app", 0, "one.example.com")
	other := testAuthenticator("other", "app", 1, "other.example.com")
	in := testInput(first, other)
	in.compress = map[string]bool{instance: true}
	base := build(t, in)
	var apps []Authenticator
	for i := range 20 {
		a := testAuthenticator("shop", fmt.Sprintf("new-%d", i), i+2, fmt.Sprintf("new-%d.example.com", i))
		apps = append(apps, a)
	}
	for _, ns := range []bool{false, true} {
		test := next(base, append(apps, first, other)...)
		test.compress = in.compress
		if ns {
			test.namespaceShare = base.tables[instance].packed.shares["shop"] + 180
		} else {
			test.limit = base.tables[instance].size + 180
		}
		res := build(t, test)
		got := res.tables[instance]
		if got.size > test.limit || got.packed.shares["shop"] > test.namespaceShare {
			t.Fatal("exceeded quota")
		}
		if len(got.file.Clients) <= 2 || len(got.file.Clients) == len(apps)+2 {
			t.Fatal("expected partial admission")
		}
		for _, a := range []Authenticator{first, other} {
			if !reflect.DeepEqual(res.entries[a.Key()].Record, base.entries[a.Key()].Record) {
				t.Fatal("evicted existing record")
			}
		}
		e := res.entries[apps[len(apps)-1].Key()]
		if e.Reason != ReasonTableFull || e.OverNamespaceShare != ns {
			t.Fatalf("wrong refusal %s, namespace %t", e.Reason, e.OverNamespaceShare)
		}
	}
}

func TestCompressedTableDecodeLimit(t *testing.T) {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(strings.Repeat("x", 257))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeMember(b.Bytes(), 256); err == nil {
		t.Fatal("accepted oversized stream")
	}
}

// The decoded budget has room, but an update with many distinct domains
// exceeds the compressed share. The previous record must keep serving.
func TestCompressedTableGrowingRecord(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	app := testAuthenticator("shop", "app", 0, "app.example.com")
	in := testInput(app)
	in.compress = map[string]bool{instance: true}
	base := build(t, in)
	for range 24 {
		app.Applications = append(app.Applications, Application{Domain: string(uuid.NewUUID()) + ".example.com", IngressClassName: "nginx"})
	}
	update := next(base, app)
	update.compress = in.compress
	update.namespaceShare = 600
	expanded := build(t, update)
	e := expanded.entries[app.Key()]
	if !e.OverNamespaceShare || e.Reason != ReasonTableFull || !reflect.DeepEqual(e.Record, base.entries[app.Key()].Record) {
		t.Fatalf("expected old record on overflow: %s", e.Message)
	}
	update.namespaceShare = NamespaceShare
	accepted := build(t, update)
	if got := accepted.entries[app.Key()].Record; got == nil || len(got.Hosts) != len(app.Applications) || recordSize(*got, app.UID) > 600*expansionFactor {
		t.Fatal("expected update to fit the original decoded budget")
	}
}

func TestCompressedTableSkipsOversizedClient(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	current := testAuthenticator("shop", "existing", 0, "existing.example.com")
	in := testInput(current)
	in.compress = map[string]bool{instance: true}
	base := build(t, in)
	big := testAuthenticator("shop", "big", 1, "big.example.com")
	for range 68 {
		big.Applications = append(big.Applications, Application{Domain: string(uuid.NewUUID()) + ".example.com", IngressClassName: "nginx"})
	}
	for _, ns := range []string{"other", "shop"} {
		t.Run(ns, func(t *testing.T) {
			small := testAuthenticator(ns, "small", 2, "small.example.com")
			attempt := next(base, current, big, small)
			attempt.compress = in.compress
			const limit = 1600
			if build(t, attempt).tables[instance].decodedSize > limit*expansionFactor {
				t.Fatal("test data must fit the decoded budget")
			}
			if ns == "shop" {
				attempt.namespaceShare = limit
			} else {
				attempt.limit = limit
			}
			result := build(t, attempt)
			got := result.tables[instance]
			if e := result.entries[big.Key()]; e.Reason != ReasonTableFull || e.OverNamespaceShare != (ns == "shop") {
				t.Fatalf("unexpected large client status: %s", e.Message)
			}
			if result.entries[small.Key()].Record == nil || !reflect.DeepEqual(result.entries[current.Key()].Record, base.entries[current.Key()].Record) {
				t.Fatal("oversized client blocked a smaller client or displaced a served one")
			}
			if got.size > attempt.limit || got.packed.shares["shop"] > attempt.namespaceShare {
				t.Fatal("exceeded the compressed limit")
			}
		})
	}
}

func TestCompressedTableRequiresOwners(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	app := testAuthenticator("shop", "app", 0, "app.example.com")
	in := testInput(app)
	in.compress = map[string]bool{instance: true}
	data := build(t, in).tables[instance].packed.data
	for _, raw := range []string{"", "{}", "null", `{"shop/app":""}`, `{"other/app":"uid"}`} {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		if _, err := w.Write([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		data[OwnersKey] = buf.Bytes()
		if _, err := parseTable(data); err == nil {
			t.Errorf("accepted invalid owners %q", raw)
		}
	}
	// A table without clients still has a valid empty owner map.
	empty := testInput()
	empty.compress = in.compress
	if _, err := parseTable(build(t, empty).tables[instance].packed.data); err != nil {
		t.Fatal(err)
	}
}

func TestTableUsageRatio(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	registry := prometheus.NewRegistry()
	metrics, err := NewMetrics(registry)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		compressed      bool
		stored, decoded int
		want            float64
	}{
		{false, 90, 90, 0.9},
		{true, 90, 200, 0.9},
		{true, 70, 380, 0.95},
	} {
		result := buildResult{tables: map[string]builtTable{
			instance: {table: table{compressed: tc.compressed}, size: tc.stored, decodedSize: tc.decoded},
		}}
		metrics.observe(nil, result, 100)
		families, err := registry.Gather()
		if err != nil {
			t.Fatal(err)
		}
		values := map[string]float64{}
		for _, family := range families {
			if family.GetName() == tableUsageMetric || family.GetName() == tableBytesMetric {
				values[family.GetName()] = family.Metric[0].GetGauge().GetValue()
			}
		}
		if values[tableUsageMetric] != tc.want || values[tableBytesMetric] != float64(tc.stored) {
			t.Errorf("stored %d, decoded %d: metrics %v, want ratio %v", tc.stored, tc.decoded, values, tc.want)
		}
	}
}

func TestCompressedTableUnavailableAccess(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	var apps []Authenticator
	for i := range 160 {
		a := testAuthenticator("shop", fmt.Sprintf("client-%d", i), i, fmt.Sprintf("app-%d.example.com", i))
		a.RequiredAccess = accessOf(AccessScopeProject)
		a.Access = &resolvedAccess{groups: [][]string{{"shop"}}}
		apps = append(apps, a)
	}
	in := testInput(apps...)
	in.compress = map[string]bool{instance: true}
	base := build(t, in)
	var group []string
	for i := range 600 {
		group = append(group, fmt.Sprintf("project-%040d", i))
	}
	down := next(base)
	down.compress = in.compress
	down.invalid = map[types.NamespacedName]invalidObject{}
	for _, a := range apps {
		down.invalid[a.Key()] = invalidObject{
			uid: a.UID, reason: ReasonNamespaceAccessUnavailable, message: "unavailable",
			denyAll: &recordAccess{Unavailable: true, AnyOf: [][]string{group}},
		}
	}
	closed := build(t, down)
	got := closed.tables[instance]
	parsed, err := parseTable(got.packed.data)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := parsed.data()
	if err != nil {
		t.Fatal(err)
	}
	if got.packed.decodedBytes != len(raw[TableKey])+len(raw[OwnersKey]) {
		t.Fatal("decoded budget does not match the two JSON keys")
	}
	if got.decodedSize > NamespaceShare*expansionFactor || got.packed.shares["shop"] > NamespaceShare || len(parsed.file.Clients) != len(apps) {
		t.Fatal("denied records exceeded the budget or were lost")
	}
	for _, r := range parsed.file.Clients {
		if r.RequiredAccess == nil || !r.RequiredAccess.Unavailable || r.RequiredAccess.AnyOf == nil || len(r.RequiredAccess.AnyOf) != 0 {
			t.Fatal("expected a compact access denial")
		}
	}
	// A second pass while the API is still unavailable must not rewrite the Secret.
	down.previous[instance] = parsed
	if build(t, down).tables[instance].changed {
		t.Fatal("rewrote unchanged denial")
	}
	up := next(closed, apps...)
	up.previous[instance] = parsed
	up.compress = in.compress
	restored := build(t, up)
	if !reflect.DeepEqual(restored.tables[instance].file.Clients, base.tables[instance].file.Clients) {
		t.Fatal("recovery changed client records")
	}
}

func TestCompressedTableReconsidersDecodedRefusals(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	big := testAuthenticator("shop", "big", 0, "big.example.com")
	for range 48 {
		big.Applications = append(big.Applications, Application{Domain: string(uuid.NewUUID()) + ".example.com", IngressClassName: "nginx"})
	}
	small := testAuthenticator("shop", "small", 1, "small.example.com")
	setup := testInput(big)
	setup.compress = map[string]bool{instance: true}
	alone := build(t, setup).tables[instance]
	limit := alone.decodedSize/expansionFactor + 1
	if alone.packed.shares["shop"] <= limit {
		t.Fatal("large record must exceed the compressed budget")
	}
	for _, ns := range []bool{false, true} {
		in := testInput(big, small)
		in.compress = setup.compress
		if ns {
			in.namespaceShare = limit
		} else {
			in.limit = limit
		}
		got := build(t, in)
		if e := got.entries[big.Key()]; e.Reason != ReasonTableFull || e.OverNamespaceShare != ns {
			t.Errorf("large client: %s", e.Message)
		}
		if e := got.entries[small.Key()]; e.Record == nil || e.Reason != "" {
			t.Errorf("small client: %s", e.Message)
		}
	}
}

func TestCompressedTableStableNamespaceShare(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	shop := testAuthenticator("shop", "app", 0, "app.example.com")
	earlier := testAuthenticator("a", "b", 1, "b.example.com")
	in := testInput(shop)
	in.compress = map[string]bool{instance: true}
	base := build(t, in)
	share := base.tables[instance].packed.shares["shop"]
	for _, apps := range [][]Authenticator{{shop, earlier}, {shop}} {
		test := next(base, apps...)
		test.compress = in.compress
		test.namespaceShare = share
		base = build(t, test)
		got := base.tables[instance]
		if got.packed.shares["shop"] != share || len(got.file.Clients) != len(apps) {
			t.Fatalf("share %d, want %d with %d records, got %d", got.packed.shares["shop"], share, len(apps), len(got.file.Clients))
		}
		if _, err := parseTable(got.packed.data); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompressedTableRetainedLimits(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	app := testAuthenticator("shop", "app", 0, "app.example.com")
	for _, large := range []bool{false, true} {
		if large {
			for i := range 160 {
				app.Applications = append(app.Applications, Application{Domain: fmt.Sprintf("app-%03d.long-repeated-domain.example.com", i), IngressClassName: "nginx"})
			}
		}
		in := testInput(app)
		in.compress = map[string]bool{instance: true}
		base := build(t, in)
		packed := base.tables[instance].packed
		test := next(base)
		test.compress = in.compress
		test.retained = map[types.NamespacedName]bool{app.Key(): true}
		test.limit = packed.size - 1
		if large {
			test.limit = (packed.decodedBytes - 1) / expansionFactor
			if test.limit < packed.size {
				t.Fatal("expected only the decoded limit to bind")
			}
		}
		if _, err := buildTables(test); err == nil || !strings.Contains(err.Error(), "client table exceeds limits") {
			t.Fatalf("expected refusal, got %v", err)
		}
	}
}

func TestCompressedDenialPreservesUnchangedClients(t *testing.T) {
	const instance = naming.UserAuthenticatorInstance
	restricted := testAuthenticator("shop", "restricted", 0, "restricted.example.com")
	restricted.RequiredAccess = accessOf(AccessScopeProject)
	restricted.Access = &resolvedAccess{groups: [][]string{{"shop"}}}
	other := testAuthenticator("shop", "other", 1, "other.example.com")
	for i := range 80 {
		other.Applications = append(other.Applications, Application{Domain: fmt.Sprintf("app-%03d.long-repeated-domain.example.com", i), IngressClassName: "nginx"})
	}
	in := testInput(restricted, other)
	in.compress = map[string]bool{instance: true}
	base := build(t, in)
	original := base.tables[instance]
	for _, scope := range []string{"table", "namespace"} {
		t.Run(scope, func(t *testing.T) {
			down := next(base, other)
			down.compress = in.compress
			down.invalid = map[types.NamespacedName]invalidObject{
				restricted.Key(): {
					uid: restricted.UID, reason: ReasonNamespaceAccessUnavailable, message: "unavailable",
					denyAll: &recordAccess{Unavailable: true, AnyOf: [][]string{{"shop"}}},
				},
			}
			// Leave fewer than four decoded bytes free, so adding unavailable
			// to the short access check cannot fit alongside the other record.
			if scope == "table" {
				down.limit = (original.decodedSize + expansionFactor - 1) / expansionFactor
			} else {
				down.namespaceShare = (original.decodedSize - emptyTableSize + expansionFactor - 1) / expansionFactor
			}
			closed := build(t, down)
			if e := closed.entries[other.Key()]; e.Reason != "" || !reflect.DeepEqual(e.Record, base.entries[other.Key()].Record) {
				t.Errorf("unchanged client displaced: %s", e.Message)
			}
			if e := closed.entries[restricted.Key()]; e.Record != nil || e.Reason != ReasonNamespaceAccessUnavailable {
				t.Error("the denial that cannot fit must leave no usable record")
			}
			parsed, err := parseTable(closed.tables[instance].packed.data)
			if err != nil {
				t.Fatal(err)
			}
			if record, found := parsed.record(other.Key()); !found || !reflect.DeepEqual(record, *base.entries[other.Key()].Record) {
				t.Error("unchanged record missing or changed in Secret")
			}
			if _, found := parsed.record(restricted.Key()); found {
				t.Error("restricted client left in Secret")
			}
			up := next(closed, restricted, other)
			up.compress = in.compress
			up.limit, up.namespaceShare = down.limit, down.namespaceShare
			up.previous[instance] = parsed
			recovered := build(t, up)
			if !reflect.DeepEqual(recovered.entries[other.Key()].Record, base.entries[other.Key()].Record) {
				t.Error("unaffected credentials changed after recovery")
			}
			if r := recovered.entries[restricted.Key()].Record; r == nil || !equalRecordAccess(r.RequiredAccess, restricted.Access.record()) {
				t.Error("access check not restored")
			}
		})
	}
}
