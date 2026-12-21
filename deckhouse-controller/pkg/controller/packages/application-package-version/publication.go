// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package applicationpackageversion

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"reflect"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	consoleNamespace  = "d8-console"
	consoleConfigType = "console.deckhouse.io/config-type"
	additionalSchema  = "additional-schema"
	versionAnnotation = "console.deckhouse.io/application-package-version"
)

func publicationName(name string) string {
	const prefix = "console-schema-"
	if len(prefix)+len(name) > validation.DNS1123SubdomainMaxLength {
		return fmt.Sprintf("%s%x", prefix, sha256.Sum256([]byte(name)))
	}
	return prefix + name
}

// Read directly on APV reconciliation. Changes to the ConfigMap must not
// enqueue the APV or require a Console namespace informer.
func (r *reconciler) syncTranslations(ctx context.Context, apv *v1alpha1.ApplicationPackageVersion) error {
	tree, err := settingsTranslations(apv.Status.PackageSchemas)
	if err != nil {
		r.logger.Warn("skipping invalid settings translations", log.Err(err), slog.String("name", apv.Name))
	}
	key := client.ObjectKey{Namespace: consoleNamespace, Name: publicationName(apv.Name)}
	cm := &corev1.ConfigMap{}
	err = r.apiReader.Get(ctx, key, cm)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	create := apierrors.IsNotFound(err)
	if !create && !slices.ContainsFunc(cm.OwnerReferences, func(ref metav1.OwnerReference) bool {
		return ref.UID == apv.UID
	}) {
		// Never take over a manual publication.
		return nil
	}
	if tree == nil {
		if create {
			return nil
		}
		return client.IgnoreNotFound(r.client.Delete(ctx, cm, client.Preconditions{UID: &cm.UID}))
	}

	data, err := yaml.Marshal(tree)
	if err != nil {
		return err
	}
	if create {
		cm.Namespace, cm.Name = key.Namespace, key.Name
		// A non-controller reference lets Kubernetes garbage-collect the file with the APV.
		if err := controllerutil.SetOwnerReference(apv, cm, r.client.Scheme()); err != nil {
			return err
		}
		setPublication(cm, apv.Name, string(data))
		err = r.client.Create(ctx, cm)
		if apierrors.IsNotFound(err) {
			// The namespace disappeared after the last poll. Let the shared
			// poller enqueue all translated versions when it returns.
			r.consoleReady.Store(false)
			return nil
		}
		return err
	}
	original := cm.DeepCopy()
	setPublication(cm, apv.Name, string(data))
	if reflect.DeepEqual(original, cm) {
		return nil
	}
	return r.client.Update(ctx, cm)
}

func setPublication(cm *corev1.ConfigMap, name, data string) {
	if cm.Labels == nil {
		cm.Labels = make(map[string]string)
	}
	if cm.Annotations == nil {
		cm.Annotations = make(map[string]string)
	}
	cm.Labels[consoleConfigType] = additionalSchema
	delete(cm.Annotations, "console.deckhouse.io/gvk")
	cm.Annotations[versionAnnotation] = name
	cm.Data = map[string]string{"schema.yaml": data}
	cm.BinaryData = nil
}
