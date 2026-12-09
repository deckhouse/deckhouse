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

package namespace

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"controller/apis/deckhouse.io/v1alpha3"
	namespacemanager "controller/internal/manager/namespace"
)

// orphansEvery is how often the controller looks for the namespaces of projects that are gone.
const orphansEvery = time.Minute

var orphaned = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "d8_multitenancy_manager_orphaned_namespace",
	Help: "1 for a namespace that carries the label of a project that does not exist, with the projects.deckhouse.io/orphaned label of the namespace as state: " +
		"kept when the deletion of the project left the namespace in place, lost otherwise. " +
		"Every replica exports it, the one that does not lead too.",
}, []string{"target_namespace", "project", "state"})

func init() {
	metrics.Registry.MustRegister(orphaned)
}

// orphanSeries is the label set of one series of the orphaned metric.
type orphanSeries struct{ namespace, project, state string }

// orphanReport exports the namespaces that carry the orphaned label. It runs inside the report of the
// namespaces not adopted, on every replica, over the same list.
type orphanReport struct {
	reported map[orphanSeries]struct{}
}

// update brings the series to the namespaces of the list, as notAdoptedReporter.report does: a series is
// removed only when its namespace leaves the set.
func (o *orphanReport) update(list *corev1.NamespaceList) {
	current := map[orphanSeries]struct{}{}
	for i := range list.Items {
		ns := &list.Items[i]
		state := ns.Labels[v1alpha3.NamespaceLabelOrphaned]
		if state == "" || !ns.DeletionTimestamp.IsZero() {
			continue
		}
		current[orphanSeries{namespace: ns.Name, project: ns.Labels[v1alpha3.ResourceLabelProject], state: state}] = struct{}{}
	}
	for series := range o.reported {
		if _, stays := current[series]; !stays {
			orphaned.DeleteLabelValues(series.namespace, series.project, series.state)
			delete(o.reported, series)
		}
	}
	for series := range current {
		orphaned.WithLabelValues(series.namespace, series.project, series.state).Set(1)
		o.reported[series] = struct{}{}
	}
}

// orphanKeeper labels the namespaces of projects that are gone. A namespace keeps the
// projects.deckhouse.io/project label when the deletion of its project leaves it in place -- the
// template keeps it, or cannot say whether it does -- or when the project went some other way, past the
// controller. The admission policies hold such a namespace for a project that is not there, so nobody but
// a superadmin could delete it or take the label off. The projects.deckhouse.io/orphaned label opens that
// door to whoever may update or delete the namespace: kept, which the deletion of the project puts on the
// main namespace itself, and lost, which this keeper puts on any other. An additional namespace of a project
// whose main namespace is kept is kept as well. The label goes once a Project of the name is there again,
// which takes the namespace back.
//
// A project that is not in the cache is read past it before its namespace is labelled, so a project
// created a moment ago is not taken for gone.
type orphanKeeper struct {
	client client.Client
	reader client.Reader
	logger logr.Logger
}

func newOrphanKeeper(c client.Client, reader client.Reader, logger logr.Logger) *orphanKeeper {
	return &orphanKeeper{client: c, reader: reader, logger: logger}
}

// NeedLeaderElection is true: only the leader writes the label.
func (k *orphanKeeper) NeedLeaderElection() bool { return true }

func (k *orphanKeeper) Start(ctx context.Context) error {
	ticker := time.NewTicker(orphansEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		if err := k.sweep(ctx); err != nil {
			k.logger.Error(err, "label the namespaces of the projects that are gone")
		}
	}
}

// sweep puts the orphaned label on the namespaces of projects that are gone and takes it off the ones
// whose project is there again. Each namespace is written on its UID; a failure on one is logged and the
// sweep goes on.
func (k *orphanKeeper) sweep(ctx context.Context) error {
	namespaces := new(corev1.NamespaceList)
	if err := k.client.List(ctx, namespaces); err != nil {
		return fmt.Errorf("list namespaces: %w", err)
	}
	projects := new(v1alpha3.ProjectList)
	if err := k.client.List(ctx, projects); err != nil {
		return fmt.Errorf("list projects: %w", err)
	}
	// present tells, for every project in the cache, whether it is being deleted.
	present := make(map[string]bool, len(projects.Items))
	for i := range projects.Items {
		present[projects.Items[i].Name] = !projects.Items[i].DeletionTimestamp.IsZero()
	}

	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		project := ns.Labels[v1alpha3.ResourceLabelProject]
		if project == "" || !ns.DeletionTimestamp.IsZero() || v1alpha3.IsVirtualProjectName(project) {
			continue
		}
		current := ns.Labels[v1alpha3.NamespaceLabelOrphaned]
		if deleting, ok := present[project]; ok {
			// The deletion of a project labels its kept main namespace just before the project goes, so a
			// project being deleted is not there again: taking the label off would make the next sweep
			// label the namespace lost. The label goes only once the project is back, read past the cache.
			if current != "" && !deleting {
				back, err := k.projectBack(ctx, project)
				if err != nil {
					k.logger.Error(err, "check the project of the namespace", "namespace", ns.Name, "project", project)
				} else if back {
					k.write(ctx, ns, nil)
				}
			}
			continue
		}
		if current != "" {
			continue
		}
		gone, err := k.projectGone(ctx, project)
		if err != nil {
			k.logger.Error(err, "check the project of the namespace", "namespace", ns.Name, "project", project)
			continue
		}
		if !gone {
			continue
		}
		// A Project may already be gone while the cache still lacks the kept label
		// written just before its finalizer was removed. Use the live main namespace
		// to classify both it and its additional namespaces.
		var main corev1.Namespace
		err = k.reader.Get(ctx, client.ObjectKey{Name: project}, &main)
		if err != nil && !apierrors.IsNotFound(err) {
			k.logger.Error(err, "read the main namespace before marking an orphan", "project", project)
			continue
		}
		state := v1alpha3.OrphanedLost
		if err == nil && main.Labels[v1alpha3.ResourceLabelProject] == project && main.Labels[v1alpha3.NamespaceLabelOrphaned] == v1alpha3.OrphanedKept {
			if ns.Name == project {
				continue
			}
			state = v1alpha3.OrphanedKept
		}

		k.write(ctx, ns, &state)
	}
	return nil
}

// projectBack reports whether the Project of the name is there and not being deleted, read past the cache.
func (k *orphanKeeper) projectBack(ctx context.Context, name string) (bool, error) {
	project := new(v1alpha3.Project)
	switch err := k.reader.Get(ctx, client.ObjectKey{Name: name}, project); {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("get the '%s' project: %w", name, err)
	}
	return project.DeletionTimestamp.IsZero(), nil
}

// projectGone reports whether the Project of the name is gone, read past the cache.
func (k *orphanKeeper) projectGone(ctx context.Context, name string) (bool, error) {
	switch err := k.reader.Get(ctx, client.ObjectKey{Name: name}, new(v1alpha3.Project)); {
	case apierrors.IsNotFound(err):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("get the '%s' project: %w", name, err)
	}
	return false, nil
}

// write puts the orphaned label with the state on the namespace, or takes it off when state is nil.
func (k *orphanKeeper) write(ctx context.Context, ns *corev1.Namespace, state *string) {
	if err := namespacemanager.LabelOrphaned(ctx, k.client, ns, state); err != nil {
		k.logger.Error(err, "write the orphaned label of the namespace", "namespace", ns.Name)
		return
	}
	if state == nil {
		k.logger.Info("the project of the namespace is there again, the namespace is no longer orphaned", "namespace", ns.Name)
		return
	}
	k.logger.Info("the project of the namespace is gone, the namespace is labelled as orphaned", "namespace", ns.Name, "state", *state)
}
