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
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/internal/helm"
)

// A Secret belongs to both lookups even when the Helm name label is
// missing or contradicts its storage key. Keep only the two names.
func revisionKeys(m *metav1.PartialObjectMetadata) [2]string {
	keys := [2]string{m.Labels["name"]}
	if suffix, ok := strings.CutPrefix(m.Name, "sh.helm.release.v1."); ok {
		if i := strings.LastIndex(suffix, ".v"); i > 0 {
			keys[1] = suffix[:i]
		}
	}
	return keys
}

type revisionNames map[string]map[string]struct{}

func (names revisionNames) add(key, name string) {
	if names[key] == nil {
		names[key] = make(map[string]struct{})
	}
	names[key][name] = struct{}{}
}

type revisionLookup struct {
	ctx      context.Context
	releases revisionNames
	done     chan error
}

// RevisionIndex runs only on the elected controller. A single goroutine
// owns the watch and both sides of the index. No data payloads are cached.
// An initial consistent LIST is followed by a watch of the same collection.
// Each subsequent lookup waits for its own write on that stream, never for
// a timer, an informer sync flag or a comparison of opaque resource versions.
type RevisionIndex struct {
	client     client.WithWatch
	pod        string
	logger     logr.Logger
	jobs       chan revisionLookup
	stopped    chan struct{}
	idle       time.Duration
	timeout    time.Duration
	retryAfter time.Time
	retired    atomic.Uint64
	deniedAt   uint64
	failures   int
	earlyProbe time.Time
	backoff    time.Duration

	rv          string
	stream      watch.Interface
	cancelWatch context.CancelFunc
	marker      *corev1.Secret
	byRelease   revisionNames
	bySecret    map[string][2]string
}

func NewRevisionIndex(c client.WithWatch, pod string, logger logr.Logger) *RevisionIndex {
	return &RevisionIndex{
		client: c, pod: pod, logger: logger,
		jobs: make(chan revisionLookup), stopped: make(chan struct{}),
		idle: 5 * time.Second, timeout: 5 * time.Second, backoff: 30 * time.Second,
	}
}

func WithRevisionIndex(index *RevisionIndex) Option {
	return func(m *Manager) { m.revisions.index = index }
}

func (i *RevisionIndex) lookup(ctx context.Context, releases revisionNames) error {
	job := revisionLookup{ctx: ctx, releases: releases, done: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-i.stopped:
		return context.Canceled
	case i.jobs <- job:
	}
	// The caller reads the results only after the worker relinquishes them.
	return <-job.done
}

func (i *RevisionIndex) Start(ctx context.Context) error {
	defer close(i.stopped)
	defer i.reset(ctx)
	var idle <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-idle:
			i.reset(ctx)
			idle = nil
		case job := <-i.jobs:
			err := i.read(ctx, job)
			if err != nil {
				i.reset(ctx)
			}
			job.done <- err
			idle = time.After(i.idle)
		}
	}
}

func (i *RevisionIndex) read(leader context.Context, job revisionLookup) error {
	ctx, cancel := context.WithCancel(job.ctx)
	defer cancel()
	stop := context.AfterFunc(leader, cancel)
	defer stop()
	if err := leader.Err(); err != nil {
		return err
	}
	// A confirmed retirement can free a quota slot asynchronously. Two
	// foreground probes per outage, never one per deletion or while idle.
	if time.Now().Before(i.retryAfter) && (i.earlyProbe.IsZero() || i.retired.Load() == i.deniedAt || time.Now().Before(i.earlyProbe)) {
		return readDirect(ctx, i.client, job.releases)
	}
	if i.rv == "" {
		list, err := readRevisionMetadata(ctx, i.client)
		if err != nil {
			return err
		}
		if list.ResourceVersion == "" || list.ResourceVersion == "0" {
			return fmt.Errorf("missing release inventory resource version")
		}
		i.rv = list.ResourceVersion
		i.byRelease = make(revisionNames)
		i.bySecret = make(map[string][2]string)
		for j := range list.Items {
			i.record(&list.Items[j], false)
		}
	} else {
		barrierCtx, stopBarrier := context.WithTimeout(ctx, i.timeout)
		before := i.retired.Load()
		err := i.sync(barrierCtx, leader)
		stopBarrier()
		if err != nil {
			// A full quota, lost watch or unsupported operation cannot make an
			// older snapshot authoritative. Keep the original live-read path
			// available and probe the optimization only on a later request.
			createDenied := i.marker == nil && apierrors.IsForbidden(err)
			i.reset(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			i.logger.Error(err, "Using direct release inventories until the watch can be re-established")
			i.retryAfter = time.Now().Add(i.backoff)
			i.earlyProbe = time.Time{}
			if createDenied {
				i.failures++
				switch i.failures {
				case 1:
					i.deniedAt = before
					i.earlyProbe = time.Now().Add(time.Second)
				case 2:
					i.earlyProbe = time.Now().Add(5 * time.Second)
				}
			}
			return readDirect(ctx, i.client, job.releases)
		}
		i.failures = 0
		i.earlyProbe = time.Time{}
		i.retryAfter = time.Time{}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for key := range job.releases {
		for name := range i.byRelease[key] {
			job.releases.add(key, name)
		}
	}
	return nil
}

func (i *RevisionIndex) record(obj *metav1.PartialObjectMetadata, deleted bool) {
	for _, key := range i.bySecret[obj.Name] {
		delete(i.byRelease[key], obj.Name)
		if len(i.byRelease[key]) == 0 {
			delete(i.byRelease, key)
		}
	}
	delete(i.bySecret, obj.Name)
	if deleted {
		return
	}
	keys := revisionKeys(obj)
	for _, key := range keys {
		if key != "" {
			i.byRelease.add(key, obj.Name)
			i.bySecret[obj.Name] = keys
		}
	}
}

// A watch can be arbitrarily far behind, even after a successful deletion.
// The marker is an empty, immutable, pod-owned Secret outside Helm's key
// space. Its UID and exact write RV identify a point after this batch began.
func (i *RevisionIndex) sync(ctx, leader context.Context) error {
	if i.stream == nil {
		list := secretMetadataList()
		watchCtx, cancel := context.WithCancel(leader)
		stop := context.AfterFunc(ctx, cancel)
		stream, err := i.client.Watch(watchCtx, list, client.InNamespace(helm.ReleaseStorageNamespace), &client.ListOptions{Raw: &metav1.ListOptions{ResourceVersion: i.rv}})
		stop()
		if err != nil {
			cancel()
			return fmt.Errorf("watch release inventory: %w", err)
		}
		i.cancelWatch = cancel
		i.stream = stream
	}
	if err := i.mark(ctx); err != nil {
		return err
	}
	obj, kind, err := i.observeMarker(ctx, i.marker.Name)
	if err != nil {
		return err
	}
	if obj.UID != i.marker.UID || kind == watch.Deleted || obj.ResourceVersion != i.marker.ResourceVersion {
		return fmt.Errorf("release inventory marker changed")
	}
	return nil
}

// Stop at the first event for this name. Never skip a replacement or a
// deletion while looking for a particular version of the marker.
func (i *RevisionIndex) observeMarker(ctx context.Context, name string) (*metav1.PartialObjectMetadata, watch.EventType, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case e, ok := <-i.stream.ResultChan():
			if !ok {
				return nil, "", fmt.Errorf("release inventory stream closed")
			}
			switch e.Type {
			case watch.Error:
				return nil, "", apierrors.FromObject(e.Object)
			case watch.Bookmark:
				continue
			case watch.Added, watch.Modified, watch.Deleted:
			default:
				return nil, "", fmt.Errorf("unexpected release inventory event %q", e.Type)
			}
			obj, ok := e.Object.(*metav1.PartialObjectMetadata)
			if !ok || obj.Namespace != helm.ReleaseStorageNamespace || obj.Name == "" {
				return nil, "", fmt.Errorf("invalid release inventory event")
			}
			if obj.Name == name {
				return obj, e.Type, nil
			}
			i.record(obj, e.Type == watch.Deleted)
		}
	}
}

const markerAnnotation = "projects.deckhouse.io/inventory-check"

func (i *RevisionIndex) mark(ctx context.Context) error {
	var attempt *corev1.Secret
	if i.marker == nil {
		pod := new(corev1.Pod)
		if err := i.client.Get(ctx, client.ObjectKey{Namespace: helm.ReleaseStorageNamespace, Name: i.pod}, pod); err != nil {
			return fmt.Errorf("get inventory owner: %w", err)
		}
		if pod.UID == "" || !pod.DeletionTimestamp.IsZero() {
			return fmt.Errorf("inventory owner unavailable")
		}
		// A lost CREATE response and a broken watch can leave at most one
		// marker per Pod, even across restarts of the same container.
		id := sha256.Sum256([]byte(pod.UID))
		attempt = &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            fmt.Sprintf("mtm-inventory-%x", id[:16]),
				Namespace:       helm.ReleaseStorageNamespace,
				OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Pod", Name: pod.Name, UID: pod.UID}},
				Annotations:     make(map[string]string),
			},
			Immutable: ptr.To(true), Type: corev1.SecretTypeOpaque,
		}
	} else {
		attempt = i.marker.DeepCopy()
	}
	// The nonce identifies this one request even when its response is lost.
	attempt.Annotations[markerAnnotation] = rand.Text()
	written := attempt.DeepCopy()
	var err error
	if i.marker == nil {
		err = i.client.Create(ctx, written)
	} else {
		err = i.client.Update(ctx, written)
	}
	if err != nil {
		var status apierrors.APIStatus
		if !errors.As(err, &status) || status.Status().Code >= 500 {
			i.observeLostWrite(ctx, attempt)
		}
		return fmt.Errorf("write release inventory marker: %w", err)
	}
	if !validMarker(written, attempt) {
		return fmt.Errorf("invalid release inventory marker")
	}
	i.marker = written
	return nil
}

func validMarker(s, attempt *corev1.Secret) bool {
	return s.UID != "" && (attempt.UID == "" || s.UID == attempt.UID) &&
		s.ResourceVersion != "" && s.ResourceVersion != attempt.ResourceVersion &&
		s.Name == attempt.Name && s.Namespace == attempt.Namespace &&
		s.Annotations[markerAnnotation] == attempt.Annotations[markerAnnotation] &&
		slices.Equal(s.OwnerReferences, attempt.OwnerReferences) &&
		s.DeletionTimestamp.IsZero() && len(s.Finalizers) == 0 &&
		s.Type == corev1.SecretTypeOpaque && ptr.Deref(s.Immutable, false) &&
		len(s.Data) == 0 && s.Labels["name"] == "" && s.Labels["owner"] != "helm"
}

// Recover only for cleanup. A matching event identifies the exact write.
// A subsequent GET may confirm that event, never advance its preconditions.
// The failed operation still requires a fresh LIST.
func (i *RevisionIndex) observeLostWrite(ctx context.Context, attempt *corev1.Secret) {
	expected := watch.Added
	if attempt.UID != "" {
		expected = watch.Modified
	}
	obj, kind, err := i.observeMarker(ctx, attempt.Name)
	if err != nil || kind != expected || obj.Annotations[markerAnnotation] != attempt.Annotations[markerAnnotation] ||
		!slices.Equal(obj.OwnerReferences, attempt.OwnerReferences) {
		return
	}
	live := new(corev1.Secret)
	if err := i.client.Get(ctx, client.ObjectKeyFromObject(attempt), live); err != nil ||
		live.UID != obj.UID || live.ResourceVersion != obj.ResourceVersion || !validMarker(live, attempt) {
		return
	}
	i.marker = live
}

func (i *RevisionIndex) reset(parent context.Context) {
	if i.stream != nil {
		i.cancelWatch()
		i.cancelWatch = nil
		i.stream.Stop()
		i.stream = nil
	}
	i.rv = ""
	i.byRelease = nil
	i.bySecret = nil
	marker := i.marker
	i.marker = nil
	if marker == nil || marker.UID == "" || marker.ResourceVersion == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), i.timeout)
	defer cancel()
	err := i.client.Delete(ctx, marker, client.Preconditions{UID: &marker.UID, ResourceVersion: &marker.ResourceVersion})
	if client.IgnoreNotFound(err) != nil {
		i.logger.Error(err, "Could not remove release inventory marker", "name", marker.Name)
	}
}
