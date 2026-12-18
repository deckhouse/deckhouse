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

package main

import (
	"context"
	"time"

	"github.com/go-logr/logr"
	admission "k8s.io/api/admissionregistration/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const grantRole = "d8:multitenancy-manager:grant-admission"

// The old chart prunes obsolete resources before updating the webhook configurations.
// The metrics binding is pruned normally. Keep the serving chain until both webhook
// configurations have moved away and apiserver caches have had time to catch up.
func watchGrantRetirement(ctx context.Context, c client.Client, uid types.UID, log logr.Logger) {
	if uid == "" {
		return
	}
	var since time.Time
	wait.UntilWithContext(ctx, func(ctx context.Context) {
		ready, err := canRetireGrants(ctx, c)
		if err != nil || !ready {
			since = time.Time{}
			if err != nil && !apierrors.IsForbidden(err) {
				log.Error(err, "Check grant admission retirement")
			}
			return
		}
		if since.IsZero() {
			since = time.Now()
			return
		}
		if time.Since(since) < 30*time.Second {
			return
		}
		if err := retireGrantRole(ctx, c, uid); err != nil && !apierrors.IsNotFound(err) {
			log.Error(err, "Retire grant admission")
		}
	}, 10*time.Second)
}

func canRetireGrants(ctx context.Context, c client.Reader) (bool, error) {
	err := c.Get(ctx, client.ObjectKey{Name: grantRole + "-proxy"}, &rbac.ClusterRoleBinding{})
	if !apierrors.IsNotFound(err) {
		return false, err
	}
	mut := &admission.MutatingWebhookConfiguration{}
	if err := c.Get(ctx, client.ObjectKey{Name: "cluster-objects-grants-defaulting"}, mut); err != nil {
		return false, err
	}
	val := &admission.ValidatingWebhookConfiguration{}
	if err := c.Get(ctx, client.ObjectKey{Name: "cluster-objects-grants-validator"}, val); err != nil {
		return false, err
	}
	onController := func(cfg admission.WebhookClientConfig) bool {
		return cfg.Service != nil && cfg.Service.Name == controllerName && cfg.Service.Namespace == "d8-multitenancy-manager" && len(cfg.CABundle) > 0
	}
	return len(mut.Webhooks) == 1 && len(val.Webhooks) == 1 && onController(mut.Webhooks[0].ClientConfig) && onController(val.Webhooks[0].ClientConfig), nil
}

func retireGrantRole(ctx context.Context, c client.Client, uid types.UID) error {
	role := &rbac.ClusterRole{}
	if err := c.Get(ctx, client.ObjectKey{Name: grantRole}, role); err != nil {
		return err
	}
	if role.UID != uid || role.Annotations["helm.sh/resource-policy"] != "keep" {
		return nil
	}
	ready, err := canRetireGrants(ctx, c)
	if err != nil || !ready {
		return err
	}
	return c.Delete(ctx, role, client.Preconditions{UID: &uid, ResourceVersion: &role.ResourceVersion})
}
