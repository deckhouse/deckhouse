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

package api

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestDeleteLoadBalancerWithMissingHealthchecksAPI(t *testing.T) {
	for _, missingOn := range []string{"get", "delete"} {
		t.Run(missingOn, func(t *testing.T) {
			ctx := context.Background()
			scheme := newTestScheme(t)
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			svc := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{Name: "plain-lb", Namespace: testNamespace},
				Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer},
			}
			swhc := newServiceWithHealthchecksUnstructured(testNamespace, svc.Name)
			noMatch := &meta.NoKindMatchError{GroupKind: swhc.GroupVersionKind().GroupKind()}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(svc).WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c ctrlclient.WithWatch, key ctrlclient.ObjectKey, obj ctrlclient.Object, opts ...ctrlclient.GetOption) error {
					if u, ok := obj.(*unstructured.Unstructured); ok {
						if missingOn == "get" {
							return noMatch
						}
						*u = *swhc.DeepCopy()
						return nil
					}
					return c.Get(ctx, key, obj, opts...)
				},
				Delete: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.DeleteOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok {
						return noMatch
					}
					return c.Delete(ctx, obj, opts...)
				},
			}).Build()

			lb := NewLoadBalancerService(NewService(c, nil, testNamespace))
			if err := lb.DeleteLoadBalancerByName(ctx, svc.Name); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, ctrlclient.ObjectKeyFromObject(svc), &corev1.Service{}); !k8serrors.IsNotFound(err) {
				t.Fatalf("plain LoadBalancer Service still exists or lookup failed: %v", err)
			}
		})
	}
}
