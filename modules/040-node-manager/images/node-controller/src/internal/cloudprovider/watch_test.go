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

package cloudprovider

import (
	"context"
	"sort"
	"testing"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
)

func TestInfraProviderChanged(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*infrav1alpha1.InfraProvider)
		exp    bool
	}{
		{name: "resourceVersion only", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.ResourceVersion = "2"
		}},
		{name: "unrelated annotation", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Annotations["example.com/other"] = "changed"
		}},
		{name: "spec generation", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Generation = 2
		}, exp: true},
		{name: "release revision", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Annotations[infrav1alpha1.AnnotationReleaseRevision] = "release-b"
		}, exp: true},
		{name: "parameters resourceVersion", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Status.ObservedParametersRV = "parameters-2"
		}, exp: true},
		{name: "dependencies digest", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Status.ObservedDependenciesDigest = "digest-2"
		}, exp: true},
		{name: "observed generation", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Status.ObservedGeneration = 1
		}, exp: true},
		{name: "ready condition transition", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Status.Conditions = []metav1.Condition{{
				Type:   infrav1alpha1.ConditionReady,
				Status: metav1.ConditionTrue,
				Reason: "Available",
			}}
		}, exp: true},
		{name: "capi accepted condition transition", mutate: func(provider *infrav1alpha1.InfraProvider) {
			provider.Status.Conditions = []metav1.Condition{{
				Type:   infrav1alpha1.ConditionCAPIAccepted,
				Status: metav1.ConditionTrue,
				Reason: "Accepted",
			}}
		}, exp: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := &infrav1alpha1.InfraProvider{
				ObjectMeta: metav1.ObjectMeta{
					Name: "custom", Generation: 1, ResourceVersion: "1",
					Annotations: map[string]string{infrav1alpha1.AnnotationReleaseRevision: "release-a"},
				},
				Status: infrav1alpha1.InfraProviderStatus{
					ObservedParametersRV: "parameters-1", ObservedDependenciesDigest: "digest-1",
				},
			}
			after := before.DeepCopy()
			tc.mutate(after)

			assert.Equal(t, tc.exp, InfraProviderChanged(event.UpdateEvent{ObjectOld: before, ObjectNew: after}))
		})
	}
}

// IsRegistration is the one definition of a registration: the watch predicates, the lazy
// InstanceClass source, RegistrationRequests and Load all resolve through it, so every condition it
// checks decides both what is watched and what is loaded.
func TestIsRegistrationSecret(t *testing.T) {
	secret := func(namespace, name string, labels map[string]string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, Labels: labels,
		}}
	}
	labelled := map[string]string{RegistrationSecretLabel: ""}

	tests := []struct {
		name string
		obj  *corev1.Secret
		want bool
	}{
		{
			name: "the copy under the bare prefix",
			obj:  secret(RegistrationSecretNamespace, RegistrationSecretBaseName, labelled),
			want: true,
		},
		{
			name: "the per-provider copy",
			obj:  secret(RegistrationSecretNamespace, RegistrationSecretBaseName+"-yandex", labelled),
			want: true,
		},
		{
			// The label alone is not enough: it is an empty-valued label anyone can copy, and a
			// Secret outside the prefix is not something a provider module publishes.
			name: "labelled, but named outside the prefix",
			obj:  secret(RegistrationSecretNamespace, "some-other-secret", labelled),
		},
		{
			name: "named with the prefix, but not labelled",
			obj:  secret(RegistrationSecretNamespace, RegistrationSecretBaseName+"-aws", nil),
		},
		{
			// Registrations live in one namespace; the same name elsewhere is somebody else's.
			name: "right name and label, wrong namespace",
			obj:  secret("default", RegistrationSecretBaseName, labelled),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsRegistrationSecret(tc.obj))
		})
	}
}

func TestIsLegacyBootstrapSecret(t *testing.T) {
	secret := func(namespace, name string, labels map[string]string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, Labels: labels,
		}}
	}

	tests := []struct {
		name string
		obj  *corev1.Secret
		want bool
	}{
		{
			name: "kube-system bootstrap secret with provider name",
			obj: secret("kube-system", "d8-cloud-provider-aws-bashible-bootstrap", map[string]string{
				"cloud-provider.deckhouse.io/bashible": "bootstrap",
				"cloud-provider.deckhouse.io/name":     "aws",
			}),
			want: true,
		},
		{
			name: "kube-system steps secret is not bootstrap",
			obj: secret("kube-system", "d8-cloud-provider-aws-bashible-steps", map[string]string{
				"cloud-provider.deckhouse.io/bashible": "steps",
				"cloud-provider.deckhouse.io/name":     "aws",
			}),
			want: false,
		},
		{
			name: "bootstrap label without provider name",
			obj: secret("kube-system", "d8-cloud-provider-aws-bashible-bootstrap", map[string]string{
				"cloud-provider.deckhouse.io/bashible": "bootstrap",
			}),
			want: false,
		},
		{
			name: "wrong namespace",
			obj: secret("default", "d8-cloud-provider-aws-bashible-bootstrap", map[string]string{
				"cloud-provider.deckhouse.io/bashible": "bootstrap",
				"cloud-provider.deckhouse.io/name":     "aws",
			}),
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsLegacyBootstrapSecret(tc.obj))
			assert.Equal(t, tc.want, IsInputSecret(tc.obj))
		})
	}
}

// A controller whose queue mixes registration keys with keys of other kinds routes on this, so a
// key that is not a registration must not pass — it names no provider to act on.
func TestIsRegistrationSecretKey(t *testing.T) {
	assert.True(t, IsRegistrationSecretKey(types.NamespacedName{
		Namespace: RegistrationSecretNamespace, Name: RegistrationSecretBaseName + "-yandex",
	}))
	assert.False(t, IsRegistrationSecretKey(types.NamespacedName{Name: "worker"}), "a NodeGroup key")
	assert.False(t, IsRegistrationSecretKey(types.NamespacedName{
		Namespace: "default", Name: RegistrationSecretBaseName,
	}), "the right name in the wrong namespace")
}

// NodeGroupHandler is what keeps a registration event affordable: one status reconcile lists every
// Machine and MachineDeployment in the cluster, so enqueueing the NodeGroups of other providers
// costs cluster-size work per group for nothing.
func TestNodeGroupHandler(t *testing.T) {
	awsData := map[string][]byte{
		"type":              []byte("aws"),
		"instanceClassKind": []byte("AWSInstanceClass"),
	}
	yandexData := map[string][]byte{
		"type":              []byte("yandex"),
		"instanceClassKind": []byte("YandexInstanceClass"),
	}
	aws := registrationSecret(RegistrationSecretBaseName+"-aws", awsData)
	yandex := registrationSecret(RegistrationSecretBaseName+"-yandex", yandexData)

	// The default registration is published under the fixed name, so its type — yandex — is what
	// the CloudPermanent group resolves to and nothing else.
	newHandler := func(t *testing.T) (handler.EventHandler, workqueue.TypedRateLimitingInterface[reconcile.Request]) {
		t.Helper()
		c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(
			aws, yandex, registrationSecret(RegistrationSecretBaseName, yandexData),
			cloudEphemeral("worker-aws", "AWSInstanceClass"),
			cloudEphemeral("worker-yandex", "YandexInstanceClass"),
			// Names a kind nobody registered. The kind does not route a NodeGroup while the
			// cluster runs one cloud, so this group hangs off the cluster provider like the rest.
			cloudEphemeral("worker-unknown", "VsphereInstanceClass"),
			nodeGroupOfType("master", v1.NodeTypeCloudPermanent),
			nodeGroupOfType("cloudstatic", v1.NodeTypeCloudStatic),
			nodeGroupOfType("static", v1.NodeTypeStatic),
		).Build()
		queue := workqueue.NewTypedRateLimitingQueue(
			workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
		t.Cleanup(queue.ShutDown)
		return NodeGroupHandler(c), queue
	}

	drain := func(t *testing.T, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) []string {
		t.Helper()
		names := make([]string, 0, queue.Len())
		for queue.Len() > 0 {
			req, _ := queue.Get()
			queue.Done(req)
			names = append(names, req.Name)
		}
		sort.Strings(names)
		return names
	}

	// A rotated credential or an edited zone list — what registration updates overwhelmingly are —
	// changes what the NodeGroups of the cluster's own cloud render. Static is not among them: it
	// runs outside every cloud.
	t.Run("the cluster provider takes every non-Static group with it", func(t *testing.T) {
		h, queue := newHandler(t)
		rotated := yandex.DeepCopy()
		rotated.Data["zones"] = []byte(`["ru-central1-a"]`)

		h.Update(context.Background(), event.UpdateEvent{ObjectOld: yandex, ObjectNew: rotated}, queue)

		assert.Equal(t,
			[]string{"cloudstatic", "master", "worker-aws", "worker-unknown", "worker-yandex"},
			drain(t, queue))
	})

	// A registration is published by every enabled cloud-provider module, but only the one named
	// by the cluster configuration has NodeGroups on it.
	t.Run("a registration that is not the cluster provider reaches nothing", func(t *testing.T) {
		h, queue := newHandler(t)
		rotated := aws.DeepCopy()
		rotated.Data["zones"] = []byte(`["eu-central-1a"]`)

		h.Update(context.Background(), event.UpdateEvent{ObjectOld: aws, ObjectNew: rotated}, queue)

		assert.Empty(t, drain(t, queue))
	})

	// The provider is decoded from the event object, which on a delete is the only place it
	// still exists.
	t.Run("create and delete resolve from the event object", func(t *testing.T) {
		want := []string{"cloudstatic", "master", "worker-aws", "worker-unknown", "worker-yandex"}

		h, queue := newHandler(t)
		h.Create(context.Background(), event.CreateEvent{Object: yandex}, queue)
		assert.Equal(t, want, drain(t, queue))

		h, queue = newHandler(t)
		h.Delete(context.Background(), event.DeleteEvent{Object: yandex}, queue)
		assert.Equal(t, want, drain(t, queue))
	})

	// An informer resync replays the object, and helm rewrites annotations without touching the
	// data — which is why the check is on the raw data and not on the object.
	t.Run("an update that changes no data enqueues nothing", func(t *testing.T) {
		h, queue := newHandler(t)
		// The cluster provider on purpose: a data change on this one does enqueue, so an empty
		// queue here can only come from the equality check.
		relabelled := yandex.DeepCopy()
		relabelled.ResourceVersion = "2"
		relabelled.Annotations = map[string]string{"meta.helm.sh/release-name": "cloud-provider-yandex"}

		h.Update(context.Background(), event.UpdateEvent{ObjectOld: yandex, ObjectNew: relabelled}, queue)

		assert.Empty(t, drain(t, queue))
	})

	t.Run("an object that is not a Secret carries no registration", func(t *testing.T) {
		h, queue := newHandler(t)
		var obj client.Object = &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: "not-a-secret"}}

		h.Update(context.Background(), event.UpdateEvent{ObjectOld: obj, ObjectNew: obj}, queue)

		assert.Empty(t, drain(t, queue))
	})
}

// An edit of any data key has to pass the raw comparison, including a key that stops being
// published: the CAPI keys default when absent, and the default is not what the old value was.
func TestNodeGroupHandler_EveryDataEditPasses(t *testing.T) {
	edits := map[string]func(*corev1.Secret){
		"an edited zone list":     func(s *corev1.Secret) { s.Data["zones"] = []byte(`["eu-central-1b"]`) },
		"a new key":               func(s *corev1.Secret) { s.Data["capiClusterName"] = []byte("aws") },
		"a key that is dropped":   func(s *corev1.Secret) { delete(s.Data, "machineClassKind") },
		"an edited nested tree":   func(s *corev1.Secret) { s.Data["aws"] = []byte(`{"keyName":"other"}`) },
		"a value emptied in-tree": func(s *corev1.Secret) { s.Data["aws"] = []byte(`{}`) },
	}

	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			before := registrationSecret(RegistrationSecretBaseName+"-aws", map[string][]byte{
				"type":              []byte("aws"),
				"instanceClassKind": []byte("AWSInstanceClass"),
				"machineClassKind":  []byte("AWSMachineClass"),
				"zones":             []byte(`["eu-central-1a"]`),
				"aws":               []byte(`{"keyName":"kn"}`),
			})
			after := before.DeepCopy()
			edit(after)

			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(
				before, registrationSecret(RegistrationSecretBaseName, map[string][]byte{"type": []byte("aws")}),
				cloudEphemeral("worker-aws", "AWSInstanceClass"),
			).Build()
			queue := workqueue.NewTypedRateLimitingQueue(
				workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
			defer queue.ShutDown()

			NodeGroupHandler(c).Update(context.Background(),
				event.UpdateEvent{ObjectOld: before, ObjectNew: after}, queue)

			assert.Equal(t, 1, queue.Len())
		})
	}
}

func TestIsInputSecret(t *testing.T) {
	plain := func(namespace, name string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
	}
	elsewhere := registrationSecret(RegistrationSecretBaseName, nil)
	elsewhere.Namespace = "d8-system"

	for _, testCase := range []struct {
		name   string
		object *corev1.Secret
		want   bool
		// A registration belongs to one provider, so the broad watch leaves it to the per-provider
		// handler and takes only what no single provider owns.
		wantTemplate bool
	}{
		{
			name:   "the registration under the bare prefix",
			object: registrationSecret(RegistrationSecretBaseName, nil),
			want:   true,
		},
		{
			name:   "a per-provider registration",
			object: registrationSecret(RegistrationSecretBaseName+"-yandex", nil),
			want:   true,
		},
		{
			name:         "the cluster configuration",
			object:       plain("kube-system", "d8-cluster-configuration"),
			want:         true,
			wantTemplate: true,
		},
		{
			name:         "a CAPI template",
			object:       plain("kube-system", "d8-cloud-provider-openstack-capi"),
			want:         true,
			wantTemplate: true,
		},
		{
			name:         "an MCM template",
			object:       plain("kube-system", "d8-cloud-provider-aws-mcm"),
			want:         true,
			wantTemplate: true,
		},
		{
			name:   "a registration outside the namespace it is published in",
			object: elsewhere,
		},
		{
			// The label is what makes a Secret a registration, so the name alone is not enough.
			name:   "an unlabelled Secret under the registration name",
			object: plain(RegistrationSecretNamespace, RegistrationSecretBaseName),
		},
		{
			name:   "an unrelated Secret",
			object: plain("kube-system", "other"),
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, IsInputSecret(testCase.object))
			assert.Equal(t, testCase.wantTemplate, IsTemplateSecret(testCase.object))
		})
	}
}

func instanceClass(kind, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("deckhouse.io/v1alpha1")
	u.SetKind(kind)
	u.SetName(name)
	return u
}

func cloudNodeGroup(name, classKind, className string) *v1.NodeGroup {
	return &v1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1.NodeGroupSpec{
			NodeType: v1.NodeTypeCloudEphemeral,
			CloudInstances: &v1.CloudInstancesSpec{
				ClassReference: v1.ClassReference{Kind: classKind, Name: className},
			},
		},
	}
}

func TestInstanceClassToNodeGroups(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, v1.AddToScheme(scheme))

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		cloudNodeGroup("worker", "AWSInstanceClass", "worker"),
		cloudNodeGroup("worker-copy", "AWSInstanceClass", "worker"),
		cloudNodeGroup("other-name", "AWSInstanceClass", "spot"),
		cloudNodeGroup("other-kind", "DVPInstanceClass", "worker"),
		&v1.NodeGroup{
			ObjectMeta: metav1.ObjectMeta{Name: "static"},
			Spec:       v1.NodeGroupSpec{NodeType: v1.NodeTypeStatic},
		},
	).Build()

	t.Run("enqueues every NodeGroup referencing the class", func(t *testing.T) {
		got := InstanceClassToNodeGroups(t.Context(), c, instanceClass("AWSInstanceClass", "worker"))

		names := make([]string, 0, len(got))
		for _, r := range got {
			names = append(names, r.Name)
		}
		assert.ElementsMatch(t, []string{"worker", "worker-copy"}, names,
			"a class edit must re-render every NodeGroup pointing at it, and nothing else")
	})

	t.Run("same name in another provider kind does not match", func(t *testing.T) {
		got := InstanceClassToNodeGroups(t.Context(), c, instanceClass("YandexInstanceClass", "worker"))
		assert.Empty(t, got)
	})

	t.Run("unknown class enqueues nothing", func(t *testing.T) {
		got := InstanceClassToNodeGroups(t.Context(), c, instanceClass("AWSInstanceClass", "absent"))
		assert.Empty(t, got)
	})

	t.Run("non-unstructured object is ignored", func(t *testing.T) {
		got := InstanceClassToNodeGroups(t.Context(), c, &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: "worker"}})
		assert.Empty(t, got)
	})
}
