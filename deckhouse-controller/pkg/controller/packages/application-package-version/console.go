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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const consolePollInterval = 5 * time.Minute

// consoleSource polls once at startup and then once per interval for the entire controller.
func (r *reconciler) consoleSource() source.Func {
	return func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[ctrl.Request]) error {
		go wait.UntilWithContext(ctx, func(ctx context.Context) {
			r.pollConsole(ctx, queue.Add)
		}, consolePollInterval)
		return nil
	}
}

func (r *reconciler) pollConsole(ctx context.Context, enqueue func(ctrl.Request)) {
	if !r.modules.IsModuleEnabled("console") {
		r.consoleReady.Store(false)
		return
	}
	if r.consoleReady.Load() {
		return
	}

	// The engine can enable Console before Helm creates its namespace.
	ns := new(corev1.Namespace)
	if err := r.apiReader.Get(ctx, client.ObjectKey{Name: consoleNamespace}, ns); err != nil {
		if !apierrors.IsNotFound(err) {
			r.logger.Warn("failed to check Console namespace", log.Err(err))
		}
		return
	}
	if !ns.DeletionTimestamp.IsZero() || ns.Status.Phase == corev1.NamespaceTerminating {
		return
	}

	// Enable publication before listing so a concurrent promotion cannot fall
	// between the snapshot and the first reconcile that publishes translations.
	r.consoleReady.Store(true)
	versions := new(v1alpha1.ApplicationPackageVersionList)
	if err := r.client.List(ctx, versions, client.MatchingLabels{v1alpha1.PackageLabelTranslated: "true"}); err != nil {
		r.consoleReady.Store(false)
		r.logger.Warn("failed to list translated application package versions", log.Err(err))
		return
	}
	for i := range versions.Items {
		apv := &versions.Items[i]
		if apv.DeletionTimestamp.IsZero() && !apv.IsDraft() {
			enqueue(ctrl.Request{NamespacedName: client.ObjectKeyFromObject(apv)})
		}
	}
}
