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

package agent

import (
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	cnimigrationv1alpha1 "deckhouse.io/cni-migration/api/v1alpha1"
)

func TestReconcileUsesCurrentParentState(t *testing.T) {
	t.Setenv("NODE_NAME", "worker")
	scheme := runtime.NewScheme()
	if err := cnimigrationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	active := &cnimigrationv1alpha1.CNIMigration{
		ObjectMeta: metav1.ObjectMeta{Name: "migration", UID: "migration-uid"},
		Status: cnimigrationv1alpha1.CNIMigrationStatus{
			Phase: cnimigrationv1alpha1.PhaseCleaningNodes,
			// Enter RunCleanup without touching the host.
			CurrentCNI: "unsupported",
			Conditions: []metav1.Condition{{
				Type: cnimigrationv1alpha1.ConditionCurrentCNIDisabled, Status: metav1.ConditionTrue,
			}},
		},
	}
	completed := active.DeepCopy()
	completed.Status.Phase = cnimigrationv1alpha1.PhaseCompleted
	succeeded := active.DeepCopy()
	succeeded.Status.Conditions = append(succeeded.Status.Conditions, metav1.Condition{
		Type: cnimigrationv1alpha1.ConditionSucceeded, Status: metav1.ConditionTrue,
	})
	deleting := active.DeepCopy()
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	deleting.Finalizers = []string{"foregroundDeletion"}

	req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "worker"}}
	for _, parent := range []struct {
		name   string
		object *cnimigrationv1alpha1.CNIMigration
	}{
		{"active", active},
		{"completed", completed},
		{"succeeded", succeeded},
		{"deleting", deleting},
		{"absent", nil},
	} {
		t.Run(parent.name+"/missing child", func(t *testing.T) {
			cache := fake.NewClientBuilder().WithScheme(scheme).WithObjects(active.DeepCopy()).Build()
			api := fake.NewClientBuilder().WithScheme(scheme)
			if parent.object != nil {
				api.WithObjects(parent.object.DeepCopy())
			}
			r := &CNIAgentReconciler{Client: cache, APIReader: api.Build(), Scheme: scheme, MigrationName: active.Name}

			result, err := r.Reconcile(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			node := &cnimigrationv1alpha1.CNINodeMigration{}
			err = cache.Get(t.Context(), req.NamespacedName, node)
			if parent.object == active {
				if err != nil {
					t.Fatal(err)
				}
				owner := metav1.GetControllerOf(node)
				if result.IsZero() || owner == nil || owner.UID != active.UID {
					t.Fatalf("expected child with parent UID %q, got result %v and owner %v", active.UID, result, owner)
				}
			} else if !result.IsZero() || !apierrors.IsNotFound(err) {
				t.Fatalf("expected no child or requeue, got result %v and get error %v", result, err)
			}
		})

		t.Run(parent.name+"/unfinished child", func(t *testing.T) {
			node := &cnimigrationv1alpha1.CNINodeMigration{
				ObjectMeta: metav1.ObjectMeta{Name: req.Name},
				Status:     cnimigrationv1alpha1.CNINodeMigrationStatus{Phase: cnimigrationv1alpha1.NodePhaseCleaning},
			}
			cache := fake.NewClientBuilder().WithScheme(scheme).WithObjects(active.DeepCopy(), node).
				WithStatusSubresource(node).Build()
			api := fake.NewClientBuilder().WithScheme(scheme)
			if parent.object != nil {
				api.WithObjects(parent.object.DeepCopy())
			}
			r := &CNIAgentReconciler{Client: cache, APIReader: api.Build(), Scheme: scheme, MigrationName: active.Name}

			result, err := r.Reconcile(t.Context(), req)
			if parent.object == active {
				if err == nil || err.Error() != "unsupported CNI for cleanup: unsupported" {
					t.Fatalf("expected cleanup of active migration, got error %v", err)
				}
			} else if !result.IsZero() || err != nil {
				t.Fatalf("expected no cleanup or requeue, got result %v and error %v", result, err)
			}
		})
	}
}
