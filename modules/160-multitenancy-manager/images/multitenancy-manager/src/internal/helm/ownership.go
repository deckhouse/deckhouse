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

package helm

import (
	"errors"

	corev1 "k8s.io/api/core/v1"
)

// ManagedByHelm is the value Helm writes on objects it created (or was told it created).
const ManagedByHelm = "Helm"

// ReleaseStorageNamespace is where project Helm release Secrets live. The
// client does not set install.Namespace, so Helm usually stamps
// release-namespace as empty; this constant is still treated as ours in case
// a later apply fills it from the action config.
const ReleaseStorageNamespace = "d8-multitenancy-manager"

// ErrForeignRelease is returned when a namespace already names a Helm release
// that is not this project's. Adoption must not overwrite that metadata.
var ErrForeignRelease = errors.New("namespace is owned by a different Helm release")

// ForeignRelease is the Helm release already on ns when it is not this
// project's. Helm identity is the (release-name, release-namespace) pair.
// Empty means the namespace is free to stamp (no release, or ours).
//
// Ours: release-name is ReleaseName(project) (or the raw 61-char name we used
// to stamp) and release-namespace is empty or the module storage namespace.
// helm install foo -n foo is foreign even when the names match: its
// release-namespace is the user namespace, not ours.
func ForeignRelease(ns *corev1.Namespace, releaseName string) string {
	if ns == nil {
		return ""
	}
	name := ns.Annotations[ResourceAnnotationReleaseName]
	if name == "" {
		return ""
	}
	relNS := ns.Annotations[ResourceAnnotationReleaseNamespace]
	if oursReleaseName(ns, name, releaseName) && oursReleaseNamespace(relNS) {
		return ""
	}
	if relNS != "" {
		return name + "/" + relNS
	}
	return name
}

func oursReleaseName(ns *corev1.Namespace, current, releaseName string) bool {
	if current == releaseName {
		return true
	}
	// A 61-character project used to be stamped with the raw name. Helm itself
	// cannot store a 61-character release, so this cannot be a user chart.
	return current == ns.Name && releaseName == ReleaseName(ns.Name) && current != releaseName
}

func oursReleaseNamespace(relNS string) bool {
	return relNS == "" || relNS == ReleaseStorageNamespace
}

// HasOwnReleaseStamp reports whether ns carries exactly the Helm ownership metadata the controller stamps
// for the release: app.kubernetes.io/managed-by: Helm, the release name and an empty release namespace.
// Metadata that differs in any of the three is someone else's.
func HasOwnReleaseStamp(ns *corev1.Namespace, releaseName string) bool {
	if ns == nil {
		return false
	}
	releaseNamespace, hasReleaseNamespace := ns.Annotations[ResourceAnnotationReleaseNamespace]
	return ns.Labels[ResourceLabelManagedBy] == ManagedByHelm &&
		ns.Annotations[ResourceAnnotationReleaseName] == releaseName &&
		hasReleaseNamespace && releaseNamespace == ""
}

// RemoveReleaseStamp takes the Helm ownership metadata off ns in memory.
func RemoveReleaseStamp(ns *corev1.Namespace) {
	delete(ns.Labels, ResourceLabelManagedBy)
	delete(ns.Annotations, ResourceAnnotationReleaseName)
	delete(ns.Annotations, ResourceAnnotationReleaseNamespace)
}
