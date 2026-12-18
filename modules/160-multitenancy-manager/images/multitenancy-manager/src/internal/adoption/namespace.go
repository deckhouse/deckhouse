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

// Package adoption hands over to the controller what the Helm release of a project held: the main
// namespace of the project, which the release no longer holds. See README.md.
package adoption

import (
	"context"
	"fmt"
	"slices"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	"controller/internal/naming"
)

// Release is the release of a project as the adoption of its main namespace sees it (helm.Client):
// the namespace as its stored revisions hold it, and the revisions letting go of it.
type Release interface {
	ReleasedNamespace(ctx context.Context, projectName string) (*helm.ReleasedNamespace, error)
	ForgetNamespace(ctx context.Context, projectName string) error
}

// TakeNamespaceOutOfRelease takes the main namespace of a project that stays out of its release out of
// the stored revisions that hold it -- written by an older controller during a rollout, or after a
// rollback to it -- in an order that no upgrade, rollback or uninstall of the release can break:
//
//  1. the namespace gets the helm.sh/resource-policy: keep annotation, under a field manager of its
//     own, and is read past the cache to confirm it: an upgrade that finds the namespace left the
//     release reads it from the cluster and does not delete an object with the annotation;
//  2. the Helm ownership metadata the older controller stamped for this release goes, when all of it is
//     this release's and nobody else's, and the labels and annotations the release applied pass to the
//     field manager the controller applies the namespace with (takeOverReleasedNamespaceFields);
//  3. every stored revision of the release lets go of the namespace.
//
// For a namespace owned by another Helm release, steps 1 and 2 are skipped; only the stored
// revisions of the project release are updated.
// Each step is idempotent, so a restart or a new leader in between only repeats it. A namespace that is
// gone needs no annotation: the revisions let go of it, and the reconcile creates it.
func TakeNamespaceOutOfRelease(ctx context.Context, c client.Client, reader client.Reader, release Release, logger logr.Logger, project *v1alpha3.Project) error {
	projectName := project.Name
	namespace := new(corev1.Namespace)
	switch err := reader.Get(ctx, client.ObjectKey{Name: projectName}, namespace); {
	case apierrors.IsNotFound(err):
		namespace = nil
	case err != nil:
		return fmt.Errorf("get the '%s' namespace: %w", projectName, err)
	}
	if project.ManagedThroughNamespace() && (namespace == nil || !namespace.DeletionTimestamp.IsZero() ||
		string(namespace.UID) != project.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID]) {
		return fmt.Errorf("the original namespace of project %q is gone", projectName)
	}
	if namespace != nil && namespace.DeletionTimestamp.IsZero() && helm.ForeignRelease(namespace, helm.ReleaseName(projectName)) == "" {
		if err := keepNamespace(ctx, c, reader, namespace); err != nil {
			return err
		}
		released, err := release.ReleasedNamespace(ctx, projectName)
		if err != nil {
			return fmt.Errorf("read the '%s' namespace in its release: %w", projectName, err)
		}
		if project.ManagedThroughNamespace() && released != nil {
			// These fields are inputs. Giving them to the namespace Apply would
			// delete them on its next pass, which deliberately omits them.
			owned := *released
			owned.Labels = slices.DeleteFunc(slices.Clone(released.Labels), func(k string) bool {
				return slices.Contains(naming.TemplateParameterLabels, k)
			})
			owned.Annotations = slices.DeleteFunc(slices.Clone(released.Annotations), func(k string) bool {
				return slices.Contains(naming.TemplateParameterAnnotations, k)
			})
			released = &owned
		}
		if err := releaseNamespaceMetadata(ctx, c, reader, logger, namespace, released, project.ManagedThroughNamespace()); err != nil {
			return err
		}
	}
	if project.ManagedThroughNamespace() {
		if err := confirmAdoptedPair(ctx, reader, project, namespace); err != nil {
			return err
		}
	}
	if err := release.ForgetNamespace(ctx, projectName); err != nil {
		return fmt.Errorf("take the '%s' namespace out of its release: %w", projectName, err)
	}
	logger.Info("the project namespace left the release of the project", "project", projectName)
	return nil
}

// Both the original project and its namespace must still be active before
// changing a release addressed by name, even with foreign Helm ownership.
func confirmAdoptedPair(ctx context.Context, reader client.Reader, project *v1alpha3.Project, ns *corev1.Namespace) error {
	key := client.ObjectKeyFromObject(project)
	current := new(v1alpha3.Project)
	if err := reader.Get(ctx, key, current); err != nil {
		return fmt.Errorf("confirm project %q during handover: %w", key.Name, err)
	}
	if current.UID != project.UID || !current.DeletionTimestamp.IsZero() || !current.ManagedThroughNamespace() ||
		current.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] != string(ns.UID) {
		return fmt.Errorf("project %q changed during release handover", key.Name)
	}
	live := new(corev1.Namespace)
	if err := reader.Get(ctx, key, live); err != nil {
		return fmt.Errorf("confirm namespace %q during handover: %w", key.Name, err)
	}
	if live.UID != ns.UID || !live.DeletionTimestamp.IsZero() {
		return fmt.Errorf("namespace %q changed during release handover", key.Name)
	}
	return nil
}

// keepNamespace puts the helm.sh/resource-policy: keep annotation on the namespace and confirms it with a
// read past the cache. The apply carries the UID of the namespace, so it never creates a namespace that
// is gone.
func keepNamespace(ctx context.Context, c client.Client, reader client.Reader, namespace *corev1.Namespace) error {
	keep := new(unstructured.Unstructured)
	keep.SetAPIVersion("v1")
	keep.SetKind("Namespace")
	keep.SetName(namespace.Name)
	keep.SetUID(namespace.UID)
	keep.SetResourceVersion(namespace.ResourceVersion)
	keep.SetAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
	if err := c.Apply(ctx, client.ApplyConfigurationFromUnstructured(keep), client.FieldOwner(naming.KeepFieldOwner), client.ForceOwnership); err != nil {
		return fmt.Errorf("put the keep annotation on the '%s' namespace: %w", namespace.Name, err)
	}

	confirmed := new(corev1.Namespace)
	if err := reader.Get(ctx, client.ObjectKey{Name: namespace.Name}, confirmed); err != nil {
		return fmt.Errorf("confirm the keep annotation of the '%s' namespace: %w", namespace.Name, err)
	}
	if confirmed.UID != namespace.UID || !confirmed.DeletionTimestamp.IsZero() || confirmed.Annotations[helm.ResourcePolicy] != helm.ResourcePolicyKeep {
		return fmt.Errorf("the '%s' namespace does not carry the keep annotation yet", namespace.Name)
	}
	return nil
}

// releaseNamespaceMetadata lets go of what the release of the project holds on its namespace. The Helm
// ownership metadata the release stamped -- app.kubernetes.io/managed-by: Helm and the meta.helm.sh
// annotations naming this release -- goes when all three keys are this release's; anything else on
// those keys belongs to someone else and stays. The labels and annotations the release applied pass to
// the field manager of the namespace apply, so that the apply removes those the template stops
// rendering, as an upgrade of the release did. A managedFields entry that does not decode leaves the
// ownership as it is: the namespace still leaves the release, and only such a removal is lost. The
// namespace is read past the cache, with its managedFields, and written on its resourceVersion.
func releaseNamespaceMetadata(ctx context.Context, c client.Client, reader client.Reader, logger logr.Logger, expected *corev1.Namespace, released *helm.ReleasedNamespace, inMode bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		namespace := new(corev1.Namespace)
		if err := reader.Get(ctx, client.ObjectKey{Name: expected.Name}, namespace); err != nil {
			if inMode {
				return err
			}
			return client.IgnoreNotFound(err)
		}
		if namespace.UID != expected.UID || (inMode && !namespace.DeletionTimestamp.IsZero()) || helm.ForeignRelease(namespace, helm.ReleaseName(expected.Name)) != "" {
			return fmt.Errorf("namespace %s changed during release handover", expected.Name)
		}
		changed := false
		if helm.HasOwnReleaseStamp(namespace, helm.ReleaseName(expected.Name)) {
			helm.RemoveReleaseStamp(namespace)
			changed = true
		}
		switch fields, moved, err := takeOverReleasedNamespaceFields(namespace.ManagedFields, released, metav1.Now()); {
		case err != nil:
			logger.Error(err, "failed to take over the fields of the release on the project namespace", "project", expected.Name)
		case moved:
			namespace.ManagedFields = fields
			changed = true
		}
		if !changed {
			return nil
		}
		return c.Update(ctx, namespace)
	})
}
