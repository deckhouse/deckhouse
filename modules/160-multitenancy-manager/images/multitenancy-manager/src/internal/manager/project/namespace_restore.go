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

package project

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The main cache strips managedFields. Read the UID and ownership from the API
// server before deciding to replay the release into an existing namespace.
func (m *Manager) createdButNeverApplied(ctx context.Context, namespace *corev1.Namespace) (bool, error) {
	var live corev1.Namespace
	if err := m.apiReader.Get(ctx, client.ObjectKeyFromObject(namespace), &live); err != nil {
		return false, err
	}
	if live.UID != namespace.UID || !live.DeletionTimestamp.IsZero() {
		return false, errNamespaceReplaced
	}
	return onlyCreated(live.ManagedFields), nil
}

func onlyCreated(entries []metav1.ManagedFieldsEntry) bool {
	created, applied := false, false
	for _, entry := range entries {
		switch {
		case entry.Subresource != "":
		case entry.Manager == mainNamespaceCreateFieldOwner && entry.Operation == metav1.ManagedFieldsOperationUpdate:
			created = true
		case entry.Manager == mainNamespaceFieldOwner && entry.Operation == metav1.ManagedFieldsOperationApply:
			applied = true
		}
	}
	return created && !applied
}
