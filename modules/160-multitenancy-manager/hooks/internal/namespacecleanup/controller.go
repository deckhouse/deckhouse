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

// Package namespacecleanup releases project namespaces once the module stops.
package namespacecleanup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"k8s.io/apimachinery/pkg/util/wait"
	typedv1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/workqueue"
)

const (
	owner           = "multitenancy-manager"
	workers         = 8
	pageSize        = 250
	progressTimeout = 30 * time.Second
)

// Result counts completed attempts, including namespaces that disappeared.
type Result struct {
	Processed int
	Failed    int
}

// Run drains one namespace snapshot after the controller stops. A healthy
// cluster can take longer than progressTimeout at the client's rate limit.
// Reset the deadline only when at least one namespace on the page was released.
func Run(ctx context.Context, client typedv1.CoreV1Interface, onFailure func(string, error)) (Result, error) {
	if err := waitForController(ctx, client); err != nil {
		return Result{}, fmt.Errorf("wait for multitenancy-manager pods to stop: %w", err)
	}

	deadline := time.Now().Add(progressTimeout)
	var result Result
	namespaces := client.Namespaces()
	opts := metav1.ListOptions{LabelSelector: "heritage=" + owner, Limit: pageSize}
	for {
		pageCtx, cancel := context.WithDeadline(ctx, deadline)
		page, err := retry(pageCtx, func() (*corev1.NamespaceList, error) {
			return namespaces.List(pageCtx, opts)
		})
		if err != nil {
			cancel()
			return result, fmt.Errorf("list project namespaces: %w", err)
		}
		// Workers only write their own slot. Count and report after they all
		// stop, distinguishing unstarted patches from successful ones.
		type outcome struct {
			started bool
			err     error
		}
		outcomes := make([]outcome, len(page.Items))
		workqueue.ParallelizeUntil(pageCtx, workers, len(page.Items), func(i int) {
			outcomes[i] = outcome{started: true, err: release(pageCtx, namespaces, &page.Items[i])}
		})
		pageErr := pageCtx.Err()
		cancel()
		progress := false
		for i, out := range outcomes {
			if !out.started {
				continue
			}
			result.Processed++
			if out.err != nil {
				result.Failed++
				onFailure(page.Items[i].Name, out.err)
			} else {
				progress = true
			}
		}
		if pageErr != nil || page.Continue == "" {
			return result, pageErr
		}
		if page.Continue == opts.Continue {
			return result, errors.New("namespace list returned the same continuation token")
		}
		if progress {
			deadline = time.Now().Add(progressTimeout)
		}
		opts.Continue = page.Continue
	}
}

func waitForController(ctx context.Context, client typedv1.CoreV1Interface) error {
	// Match the controller's terminationGracePeriodSeconds. Helm may have
	// returned while the controller can still put the label back.
	return wait.PollUntilContextTimeout(ctx, time.Second, time.Minute, true, func(ctx context.Context) (bool, error) {
		pods, err := retry(ctx, func() (*corev1.PodList, error) {
			return client.Pods("d8-"+owner).List(ctx, metav1.ListOptions{LabelSelector: "app=" + owner})
		})
		if err != nil {
			return false, err
		}
		for i := range pods.Items {
			phase := pods.Items[i].Status.Phase
			if phase != corev1.PodSucceeded && phase != corev1.PodFailed {
				return false, nil
			}
		}
		return true, nil
	})
}

var errLabelRetained = errors.New("admission retained the heritage label")

// Retry only transient failures, within the caller's deadline. In particular,
// never repeat a forbidden patch or a failed UID/owner precondition.
func retry[T any](ctx context.Context, request func() (T, error)) (T, error) {
	var zero T
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		value, err := request()
		if err == nil || attempt == 3 || !transient(err) {
			return value, err
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
		}
	}
}

func transient(err error) bool {
	if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) || apierrors.IsNotFound(err) {
		return false
	}
	return errors.Is(err, errLabelRetained) || apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) ||
		apierrors.IsTooManyRequests(err) || apierrors.IsServiceUnavailable(err) || apierrors.IsInternalError(err) ||
		apierrors.IsConflict(err) || utilnet.IsTimeout(err) || utilnet.IsProbableEOF(err) ||
		utilnet.IsConnectionReset(err) || utilnet.IsConnectionRefused(err)
}

func release(ctx context.Context, namespaces typedv1.NamespaceInterface, ns *corev1.Namespace) error {
	// Check both fields atomically. An unrelated write is harmless, but the name
	// may now belong to another namespace or another owner.
	patch, err := json.Marshal([]map[string]string{
		{"op": "test", "path": "/metadata/uid", "value": string(ns.UID)},
		{"op": "test", "path": "/metadata/labels/heritage", "value": owner},
		{"op": "remove", "path": "/metadata/labels/heritage"},
	})
	if err != nil {
		return err
	}
	_, err = retry(ctx, func() (*corev1.Namespace, error) {
		updated, err := namespaces.Patch(ctx, ns.Name, types.JSONPatchType, patch, metav1.PatchOptions{})
		// Admission may still serve the old mutator from the API server's cache.
		if err == nil && updated.Labels["heritage"] == owner {
			return nil, errLabelRetained
		}
		return updated, err
	})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
