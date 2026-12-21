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

package rolebinding

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
)

var errBindingReplaced = errors.New("the service role binding changed during reconciliation")

// FanoutGuard keeps the identities that authorized a single fan-out.
type FanoutGuard struct {
	reader     client.Reader
	source     client.Object
	project    client.ObjectKey
	projectUID types.UID
	namespace  string
}

// VerifyFanout takes a snapshot of the source before any write.
func VerifyFanout(reader client.Reader, source client.Object, expected *v1alpha3.Project, ns string) *FanoutGuard {
	if reader == nil {
		return nil
	}
	return &FanoutGuard{
		reader:     reader,
		source:     source.DeepCopyObject().(client.Object),
		project:    client.ObjectKeyFromObject(expected),
		projectUID: expected.UID,
		namespace:  ns,
	}
}

func (g *FanoutGuard) check(ctx context.Context, child *rbacv1.RoleBinding) error {
	if child.ResourceVersion != "" {
		stored := new(rbacv1.RoleBinding)
		if err := g.reader.Get(ctx, client.ObjectKeyFromObject(child), stored); err != nil {
			return fmt.Errorf("check service binding: %w", err)
		}
		if stored.UID != child.UID || stored.ResourceVersion != child.ResourceVersion {
			return errBindingReplaced
		}
	}
	// Even a terminating namespace requires a current source before revocations.
	targetErr := g.checkTarget(ctx)
	if _, err := g.checkSource(ctx, child.RoleRef.Name, nil); err != nil {
		return err
	}
	return targetErr
}

// On a concurrent edit of this source, only subjects still named for the
// same role may survive. Never copy subjects from a replacement source.
func (g *FanoutGuard) checkSource(ctx context.Context, role string, previous []rbacv1.Subject) ([]rbacv1.Subject, error) {
	live := g.source.DeepCopyObject().(client.Object)
	if err := g.reader.Get(ctx, client.ObjectKeyFromObject(g.source), live); err != nil {
		// An unavailable reader cannot confirm new grants or prove that
		// previously granted subjects were revoked.
		if k8serrors.IsNotFound(err) {
			previous = nil
		}
		return previous, fmt.Errorf("check binding source: %w", err)
	}
	if live.GetUID() != g.source.GetUID() {
		return previous, errors.New("binding source replaced during reconciliation")
	}
	if !live.GetDeletionTimestamp().IsZero() {
		return nil, errors.New("binding source changed during reconciliation")
	}
	if live.GetResourceVersion() == g.source.GetResourceVersion() {
		return nil, nil
	}
	var allowed []rbacv1.Subject
	switch b := live.(type) {
	case *v1alpha3.ProjectRoleBinding:
		if b.Spec.RoleRef.Name == role {
			allowed = b.Spec.Subjects
		}
	case *v1alpha3.ClusterProjectRoleBinding:
		if b.Spec.RoleRef.Name == role {
			allowed = b.Spec.Subjects
		}
	}
	return allowed, errors.New("binding source changed during reconciliation")
}

func (g *FanoutGuard) checkTarget(ctx context.Context) error {
	ns := g.namespace
	project := new(v1alpha3.Project)
	if err := g.reader.Get(ctx, g.project, project); err != nil {
		return fmt.Errorf("check binding project: %w", err)
	}
	if project.UID != g.projectUID || !project.DeletionTimestamp.IsZero() || project.IsVirtual() || !slices.Contains(ProjectNamespaceNames(project), ns) {
		return fmt.Errorf("project membership changed during reconciliation")
	}
	namespace := new(corev1.Namespace)
	if err := g.reader.Get(ctx, client.ObjectKey{Name: ns}, namespace); err != nil {
		return fmt.Errorf("check target namespace: %w", err)
	}
	if namespace.Labels[v1alpha3.ResourceLabelProject] != project.Name {
		return fmt.Errorf("namespace is no longer available to this project")
	}
	if ns == project.Name {
		if _, additional := namespace.Labels[v1alpha3.ResourceLabelProjectNamespace]; additional {
			return fmt.Errorf("the namespace is no longer the main namespace")
		}
		if uid := project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]; (uid != "" || project.NamespaceManaged()) && uid != string(namespace.UID) {
			return fmt.Errorf("main namespace UID changed during reconciliation")
		}
	}
	if !namespace.DeletionTimestamp.IsZero() {
		err := k8serrors.NewForbidden(corev1.Resource("namespaces"), ns, errors.New("namespace is terminating"))
		err.ErrStatus.Details.Causes = []metav1.StatusCause{{Type: corev1.NamespaceTerminatingCause}}
		return err
	}
	return nil
}

// A RoleBinding UPDATE cannot test its source's resourceVersion. Finish
// checking the result even if leadership was lost while the write was in
// flight. Never restore the previous subject list or retry a conflicting
// correction: another worker may already have reconciled the new source.
func (g *FanoutGuard) confirm(parent context.Context, c client.Client, before, written *rbacv1.RoleBinding, uncertain bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	if uncertain {
		live, err := g.recoverWrite(ctx, before, written)
		if err != nil {
			return err
		}
		written = live
	}
	targetErr := g.checkTarget(ctx)
	allowed, sourceErr := g.checkSource(ctx, written.RoleRef.Name, before.Subjects)
	if targetErr == nil && sourceErr == nil {
		return nil
	}
	kept := written.Subjects
	if targetErr != nil {
		kept = intersectSubjects(kept, before.Subjects)
	}
	if sourceErr != nil {
		kept = intersectSubjects(kept, allowed)
	}
	if len(kept) == len(written.Subjects) {
		return errors.Join(sourceErr, targetErr)
	}
	corrected := written.DeepCopy()
	corrected.Subjects = kept
	if err := c.Update(ctx, corrected); err != nil {
		return fmt.Errorf("narrow stale service binding: %w", err)
	}
	return errors.Join(sourceErr, targetErr)
}

// A lost reply may hide a successful write. Only touch the same child
// if its live grant and ownership still match the attempted write.
func (g *FanoutGuard) recoverWrite(ctx context.Context, before, written *rbacv1.RoleBinding) (*rbacv1.RoleBinding, error) {
	live := new(rbacv1.RoleBinding)
	if err := g.reader.Get(ctx, client.ObjectKeyFromObject(written), live); err != nil {
		return nil, fmt.Errorf("check service binding after update: %w", err)
	}
	if live.UID != before.UID || live.ResourceVersion == before.ResourceVersion || !live.DeletionTimestamp.IsZero() ||
		live.RoleRef != written.RoleRef || !equality.Semantic.DeepEqual(live.Subjects, written.Subjects) ||
		!equality.Semantic.DeepEqual(live.OwnerReferences, written.OwnerReferences) ||
		!equality.Semantic.DeepEqual(live.Labels, written.Labels) || !equality.Semantic.DeepEqual(live.Annotations, written.Annotations) {
		return nil, errBindingReplaced
	}
	return live, nil
}
