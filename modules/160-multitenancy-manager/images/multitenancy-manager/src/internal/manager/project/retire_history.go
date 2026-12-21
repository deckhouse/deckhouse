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

package project

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	nsmanager "controller/internal/manager/namespace"
)

type history struct {
	records        []v1alpha3.NamespaceModeRevision
	holdsNamespace bool
}

const (
	revisionWindow = 2 * time.Millisecond
	// After a DELETE, waiting to group unrelated reads can make several
	// workers wait for a later watch-cache update. Verify the write promptly.
	postDeleteWindow = 200 * time.Microsecond
)

// Share a fresh read only with callers queued before its snapshot or watch barrier.
type revisionInventory struct {
	index    *RevisionIndex
	mu       sync.Mutex
	retiring atomic.Int32
	// A verification after DELETE must not join a longer discovery window.
	pending map[time.Duration]*revisionRead
}

type revisionRead struct {
	done     chan struct{}
	releases revisionNames
	err      error
}

func (r *revisionInventory) list(ctx context.Context, reader client.Reader, name string, window time.Duration) (map[string]struct{}, error) {
	releases := revisionNames{name: nil}
	if window == 0 {
		err := readDirect(ctx, reader, releases)
		return releases[name], err
	}
	if r.retiring.Load() < 2 {
		err := r.read(ctx, reader, releases)
		return releases[name], err
	}
	r.mu.Lock()
	if request := r.pending[window]; request != nil {
		request.releases[name] = nil
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-request.done:
			return request.releases[name], request.err
		}
	}
	request := &revisionRead{done: make(chan struct{}), releases: releases, err: fmt.Errorf("revision inventory interrupted")}
	if r.pending == nil {
		r.pending = make(map[time.Duration]*revisionRead)
	}
	r.pending[window] = request
	r.mu.Unlock()
	defer close(request.done)
	select {
	case <-ctx.Done():
	case <-time.After(window):
	}
	r.mu.Lock()
	delete(r.pending, window)
	r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		request.err = err
		return nil, err
	}
	request.err = r.read(ctx, reader, releases)
	return releases[name], request.err
}

func (r *revisionInventory) read(ctx context.Context, reader client.Reader, releases revisionNames) error {
	if r.index != nil {
		return r.index.lookup(ctx, releases)
	}
	return readDirect(ctx, reader, releases)
}

// Admission has no side effects and never depends on the elected leader.
func readDirect(ctx context.Context, reader client.Reader, releases revisionNames) error {
	list, err := readRevisionMetadata(ctx, reader)
	if err != nil {
		return err
	}
	for j := range list.Items {
		for _, key := range revisionKeys(&list.Items[j]) {
			if _, needed := releases[key]; needed {
				releases.add(key, list.Items[j].Name)
			}
		}
	}
	return nil
}

func secretMetadataList() *metav1.PartialObjectMetadataList {
	return &metav1.PartialObjectMetadataList{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "SecretList"}}
}

func readRevisionMetadata(ctx context.Context, reader client.Reader) (*metav1.PartialObjectMetadataList, error) {
	list := secretMetadataList()
	if err := reader.List(ctx, list, client.InNamespace(helm.ReleaseStorageNamespace)); err != nil {
		return nil, err
	}
	return list, nil
}

func (m *Manager) inspectHistory(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) (history, error) {
	return m.inspectRevisions(ctx, p, ns, revisionWindow, helm.CheckRevision)
}

func (m *Manager) inspectRevisions(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace, window time.Duration, check func(string, *corev1.Secret) (int, bool, error)) (history, error) {
	name := helm.ReleaseName(p.Name)
	names, err := m.revisions.list(ctx, m.apiReader, name, window)
	if err != nil {
		return history{}, fmt.Errorf("inventory project release records: %w", err)
	}
	var h history
	deployed := 0
	for key := range names {
		sec := new(corev1.Secret)
		if err := m.apiReader.Get(ctx, client.ObjectKey{Name: key, Namespace: helm.ReleaseStorageNamespace}, sec); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return history{}, fmt.Errorf("read release record %q: %w", key, err)
		}
		n, holds, err := check(p.Name, sec)
		if err != nil {
			return history{}, fmt.Errorf("check release record %q: %w", key, err)
		}
		// Adoption always predates the Project. Once its original namespace
		// has disappeared, the terminating Project bounds both ends of history.
		if p.CreationTimestamp.IsZero() || sec.CreationTimestamp.Before(&p.CreationTimestamp) ||
			(ns != nil && (ns.CreationTimestamp.IsZero() || sec.CreationTimestamp.Before(&ns.CreationTimestamp))) ||
			(ns == nil && (p.DeletionTimestamp.IsZero() || sec.CreationTimestamp.After(p.DeletionTimestamp.Time))) {
			return history{}, fmt.Errorf("release record %q does not establish ownership by this pair", key)
		}
		if sec.Labels["status"] == "deployed" {
			if deployed != 0 {
				return history{}, fmt.Errorf("multiple deployed revisions")
			}
			deployed = n
		}
		h.holdsNamespace = h.holdsNamespace || holds
		h.records = append(h.records, v1alpha3.NamespaceModeRevision{Name: key, UID: string(sec.UID), Version: n, ResourceVersion: sec.ResourceVersion, Digest: fmt.Sprintf("%x", sha256.Sum256(sec.Data["release"]))})
	}
	slices.SortFunc(h.records, func(a, b v1alpha3.NamespaceModeRevision) int { return a.Version - b.Version })
	if len(h.records) > 0 && h.records[len(h.records)-1].Version != deployed {
		return history{}, fmt.Errorf("latest revision is not deployed")
	}
	for i, r := range h.records {
		if r.Version != deployed-(len(h.records)-1-i) {
			return history{}, fmt.Errorf("missing revision before %s", strconv.Itoa(r.Version))
		}
	}
	return h, nil
}

// A nil namespace is only for finalizing a legacy pair during adoption.
// Never run Helm or touch a successor namespace in that path.
func (m *Manager) retireHistory(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) error {
	work := func() error { return m.retireLocked(ctx, p, ns) }
	if locker, ok := m.helmClient.(interface {
		WithReleaseLock(string, func() error) error
	}); ok {
		return locker.WithReleaseLock(p.Name, work)
	}
	return work()
}

func (m *Manager) retireLocked(ctx context.Context, p *v1alpha3.Project, ns *corev1.Namespace) error {
	m.revisions.retiring.Add(1)
	defer m.revisions.retiring.Add(-1)
	h, err := m.inspectHistory(ctx, p, ns)
	if err != nil {
		return err
	}
	generation := p.Generation
	uid := p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	if ns == nil {
		generation-- // DELETE advances the Project generation.
		if h.holdsNamespace {
			return helm.ErrReleaseResourcesPresent
		}
		if len(h.records) > 0 {
			if err := m.verifyEndingPair(ctx, p); err != nil {
				return err
			}
		}
	} else if string(ns.UID) != uid {
		return errProjectEnded
	}
	migration := p.Status.NamespaceModeMigration
	if migration != nil && (migration.ProjectUID != string(p.UID) || migration.NamespaceUID != uid || migration.Generation != generation) {
		return fmt.Errorf("the recorded migration belongs to another project or namespace")
	}
	if len(h.records) == 0 {
		return nil
	}
	if h.holdsNamespace {
		if helm.ForeignRelease(ns, helm.ReleaseName(p.Name)) != "" {
			return fmt.Errorf("ownership changed while a revision still references the namespace")
		}
		if ns.Annotations[helm.ResourcePolicy] != helm.ResourcePolicyKeep {
			if err := m.applyKeep(ctx, ns.Name, ns.UID, false); err != nil {
				return fmt.Errorf("protect the retained namespace: %w", err)
			}
		}
	}
	if migration == nil {
		migration = &v1alpha3.NamespaceModeMigration{ProjectUID: string(p.UID), NamespaceUID: uid, Generation: generation, Revisions: h.records}
		p.Status.NamespaceModeMigration = migration
		if err := m.client.Status().Update(ctx, p); err != nil {
			return fmt.Errorf("record the release revisions: %w", err)
		}
	}
	// A different writer may have appended a revision while we were recording
	// the journal. Recheck the complete history before retiring even one entry.
	h, err = m.inspectHistory(ctx, p, ns)
	if err != nil {
		return err
	}
	// Only the suffix of the original list may remain after a lost reply.
	// Removing a Secret by UID/RV does not run Helm hooks or delete resources.
	for len(h.records) > 0 {
		i := len(migration.Revisions) - len(h.records)
		if i < 0 || !slices.Equal(migration.Revisions[i:], h.records) {
			return fmt.Errorf("release history changed during migration")
		}
		current, err := readReconciledProject(ctx, m.apiReader, p)
		if err != nil {
			return err
		}
		if current.ResourceVersion != p.ResourceVersion {
			return fmt.Errorf("project changed during history verification")
		}
		if ns == nil {
			if h.holdsNamespace {
				return helm.ErrReleaseResourcesPresent
			}
			if err := m.verifyEndingPair(ctx, current); err != nil {
				return err
			}
		} else {
			live, err := nsmanager.ReadManagedNamespace(ctx, m.client, m.apiReader, p)
			if err != nil {
				return err
			}
			if live == nil {
				return errProjectEnded
			}
			if live.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" || h.holdsNamespace && (live.Annotations[helm.ResourcePolicy] != helm.ResourcePolicyKeep || helm.ForeignRelease(live, helm.ReleaseName(p.Name)) != "") {
				return fmt.Errorf("namespace ownership changed during migration")
			}
		}
		rev := h.records[0]
		uid := types.UID(rev.UID)
		obj := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: rev.Name, Namespace: helm.ReleaseStorageNamespace}}
		if err := m.client.Delete(ctx, obj, client.Preconditions{UID: &uid, ResourceVersion: &rev.ResourceVersion}); err != nil {
			return fmt.Errorf("retire release record %q: %w", rev.Name, err)
		}
		left := len(h.records)
		h, err = m.inspectRevisions(ctx, p, ns, postDeleteWindow, helm.CheckRevision)
		if err != nil {
			return err
		}
		if len(h.records) >= left {
			return fmt.Errorf("release retirement not confirmed")
		}
		if m.revisions.index != nil && len(h.records) == left-1 && slices.Equal(h.records, migration.Revisions[i+1:]) {
			m.revisions.index.retired.Add(1)
		}
	}
	return nil
}

// verifyEndingPair is deliberately narrower than ordinary migration. There is
// no longer a live namespace whose ownership we could change or protect.
func (m *Manager) verifyEndingPair(ctx context.Context, p *v1alpha3.Project) error {
	uid := p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]
	if p.DeletionTimestamp.IsZero() || p.UID == "" || p.ResourceVersion == "" || p.Generation < 2 ||
		p.HasReleaseMarker() || p.Spec.ManagementMode != "" || !p.ManagedThroughNamespace() || !p.NamespaceOutsideRelease() ||
		uid == "" || p.Status.NamespaceUID != "" && p.Status.NamespaceUID != uid ||
		p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration] != strconv.FormatInt(p.Generation-1, 10) || !safeLegacyStatus(p) {
		return fmt.Errorf("cannot confirm the deleting Project's original namespace and generation")
	}
	var extra v1alpha3.ProjectNamespaceList
	if err := m.apiReader.List(ctx, &extra, client.InNamespace(p.Name), client.Limit(1)); err != nil {
		return fmt.Errorf("verify additional namespaces: %w", err)
	}
	if len(extra.Items) > 0 {
		return fmt.Errorf("the deleting project still has an additional namespace")
	}
	ns := new(corev1.Namespace)
	if err := m.apiReader.Get(ctx, client.ObjectKey{Name: p.Name}, ns); err != nil {
		return client.IgnoreNotFound(err)
	}
	if ns.UID == "" {
		return fmt.Errorf("cannot verify the live namespace UID")
	}
	if string(ns.UID) != uid {
		// A new namespace of this name must never be used as proof of
		// ownership. Its Project cannot start before this one is gone.
		return nil
	}
	_, extraLabel := ns.Labels[v1alpha3.ResourceLabelProjectNamespace]
	if ns.DeletionTimestamp.IsZero() || extraLabel || ns.Labels[v1alpha3.ResourceLabelProject] != p.Name ||
		ns.Labels[v1alpha3.LabelManagedThroughNamespace] != "true" || ns.Labels[v1alpha3.NamespaceLabelAdopted] != "true" ||
		ns.Labels[v1alpha3.NamespaceLabelOutsideRelease] != "true" {
		return fmt.Errorf("the original namespace is still live or its protected labels have changed")
	}
	return nil
}
