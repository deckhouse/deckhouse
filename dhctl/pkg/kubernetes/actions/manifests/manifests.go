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

package manifests

import (
	"context"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	appsv1 "k8s.io/api/apps/v1"
	apiv1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/go_lib/registry/models/bashible"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config/digests"
)

const (
	deckhouseRegistrySecretName      = "deckhouse-registry"
	registryBashibleConfigSecretName = "registry-bashible-config"

	deployTimeEnvVarName            = "KUBERNETES_DEPLOYED"
	deployServiceHostEnvVarName     = "KUBERNETES_SERVICE_HOST"
	deployServicePortEnvVarName     = "KUBERNETES_SERVICE_PORT"
	deployTimeEnvVarFormat          = time.RFC3339
	pathSeparator                   = ":"
	NodeInfrastructureStateLabelKey = "node.deckhouse.io/terraform-state"
)

type DeckhouseDeploymentParams struct {
	Bundle   string
	Registry string
	LogLevel string

	DeployTime time.Time

	MasterNodeSelector bool
	KubeadmBootstrap   bool
}

func getDeckhouseInitImage() (string, error) {
	if val, ok := os.LookupEnv("DHCTL_TEST"); ok && val == "yes" {
		return "sha256:4c5064aa2864e7650e4f2dd5548a4a6a4aaa065b4f8779f01023f73132cde882", nil
	}

	return digests.GetImage("deckhouse", "init")
}

func findDeckhouseContainer(deployment *appsv1.Deployment) *apiv1.Container {
	if deployment == nil {
		return nil
	}
	for i := range deployment.Spec.Template.Spec.Containers {
		container := &deployment.Spec.Template.Spec.Containers[i]
		if container.Name == "deckhouse" {
			return container
		}
	}
	return nil
}

func GetDeckhouseDeployTime(deployment *appsv1.Deployment) time.Time {
	container := findDeckhouseContainer(deployment)
	if container == nil {
		return time.Time{}
	}
	for _, env := range container.Env {
		if env.Name != deployTimeEnvVarName {
			continue
		}

		deployTime, err := time.Parse(deployTimeEnvVarFormat, env.Value)
		if err != nil {
			return time.Time{}
		}
		return deployTime
	}
	return time.Time{}
}

func ParameterizeDeckhouseDeployment(input *appsv1.Deployment, params DeckhouseDeploymentParams) (*appsv1.Deployment, error) {
	deployment := input.DeepCopy()

	// Update the named container so sidecars and their order stay unchanged.
	deckhouseContainer := findDeckhouseContainer(deployment)
	if deckhouseContainer == nil {
		return nil, fmt.Errorf("deckhouse container is missing from deployment")
	}
	deckhousePodSpec := &deployment.Spec.Template.Spec
	deckhouseContainerEnv := deckhouseContainer.Env

	freshDeployment := params.DeployTime.IsZero()

	if freshDeployment {
		params.DeployTime = time.Now()
	}

	var (
		deployTime        bool
		deployServiceHost bool
		deployServicePort bool
	)
	for _, envEntry := range deckhouseContainerEnv {
		deployTime = deployTime || envEntry.Name == deployTimeEnvVarName
		deployServiceHost = deployServiceHost || envEntry.Name == deployServiceHostEnvVarName
		deployServicePort = deployServicePort || envEntry.Name == deployServicePortEnvVarName
	}

	if !deployTime {
		deckhouseContainerEnv = append(deckhouseContainerEnv,
			apiv1.EnvVar{
				Name:  deployTimeEnvVarName,
				Value: params.DeployTime.Format(deployTimeEnvVarFormat),
			},
		)
	}

	if params.MasterNodeSelector {
		deckhousePodSpec.NodeSelector = map[string]string{"node-role.kubernetes.io/control-plane": ""}
	}

	deckhousePodSpec.ImagePullSecrets = []apiv1.LocalObjectReference{
		{Name: "deckhouse-registry"},
	}

	if params.KubeadmBootstrap && freshDeployment {
		if !deployServiceHost {
			deckhouseContainerEnv = append(deckhouseContainerEnv,
				apiv1.EnvVar{
					Name: deployServiceHostEnvVarName,
					ValueFrom: &apiv1.EnvVarSource{
						FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.hostIP"},
					},
				},
			)
		}
		if !deployServicePort {
			deckhouseContainerEnv = append(deckhouseContainerEnv,
				apiv1.EnvVar{
					Name:  deployServicePortEnvVarName,
					Value: "6443",
				},
			)
		}
	}

	deckhouseContainer.Env = deckhouseContainerEnv

	return deployment, nil
}

func DeckhouseDeployment(params DeckhouseDeploymentParams) (*appsv1.Deployment, error) {
	initContainerImage := params.Registry

	initImage, err := getDeckhouseInitImage()
	if err != nil {
		ctx := context.Background()
		dhlog.FromContext(ctx).ErrorContext(ctx, fmt.Sprintf("Cannot get init image: %v", err))
	} else {
		imageSplitIndex := strings.LastIndex(params.Registry, ":")
		initContainerImage = fmt.Sprintf("%s@%s", params.Registry[:imageSplitIndex], initImage)
	}

	deckhouseDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "deckhouse",
			Namespace: "d8-system",
			Labels: map[string]string{
				"heritage":                     "deckhouse",
				"app.kubernetes.io/managed-by": "Helm",
			},
			Annotations: map[string]string{
				"meta.helm.sh/release-name":      "deckhouse",
				"meta.helm.sh/release-namespace": "d8-system",
			},
		},
		Spec: appsv1.DeploymentSpec{
			RevisionHistoryLimit: new(int32(0)),
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": "deckhouse",
				},
			},
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RecreateDeploymentStrategyType,
			},
		},
	}

	hostPathDirectory := apiv1.HostPathDirectoryOrCreate

	deckhousePodTemplate := apiv1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels: deckhouseDeployment.Spec.Selector.MatchLabels,
			Annotations: map[string]string{
				"kubectl.kubernetes.io/default-container": "deckhouse",
			},
		},
		Spec: apiv1.PodSpec{
			HostNetwork:                  true,
			DNSPolicy:                    apiv1.DNSDefault,
			ServiceAccountName:           "deckhouse",
			AutomountServiceAccountToken: new(true),
			// system-cluster-critical: protects the bootstrap pod from eviction
			// under any node pressure while the cluster is being assembled, and
			// gives it scheduling priority over everything else. The helm chart
			// applies the same class, so when deckhouse later replaces this
			// Deployment with its own, priority does not change.
			PriorityClassName: "system-cluster-critical",
			SecurityContext: &apiv1.PodSecurityContext{
				RunAsUser:    new(int64(0)),
				RunAsGroup:   new(int64(0)),
				RunAsNonRoot: new(false),
			},
			Tolerations: []apiv1.Toleration{
				{Operator: apiv1.TolerationOpExists},
			},
			Volumes: []apiv1.Volume{
				{
					Name: "tmp",
					VolumeSource: apiv1.VolumeSource{
						EmptyDir: &apiv1.EmptyDirVolumeSource{Medium: apiv1.StorageMediumMemory},
					},
				},
				{
					Name: "kube",
					VolumeSource: apiv1.VolumeSource{
						EmptyDir: &apiv1.EmptyDirVolumeSource{Medium: apiv1.StorageMediumMemory},
					},
				},
				{
					Name: "downloaded",
					VolumeSource: apiv1.VolumeSource{
						HostPath: &apiv1.HostPathVolumeSource{
							Path: "/var/lib/deckhouse/downloaded",
							Type: &hostPathDirectory,
						},
					},
				},
				{
					Name: "deckhouse",
					VolumeSource: apiv1.VolumeSource{
						HostPath: &apiv1.HostPathVolumeSource{
							Path: "/var/lib/deckhouse",
							Type: &hostPathDirectory,
						},
					},
				},
				{
					Name: "dev-dir",
					VolumeSource: apiv1.VolumeSource{
						HostPath: &apiv1.HostPathVolumeSource{
							Path: "/dev",
							Type: &hostPathDirectory,
						},
					},
				},
			},
		},
	}

	deckhouseContainer := apiv1.Container{
		Name:            "deckhouse",
		Image:           params.Registry,
		ImagePullPolicy: apiv1.PullIfNotPresent,
		Command: []string{
			"/usr/bin/deckhouse-controller",
			"start",
		},
		WorkingDir: "/deckhouse",
		ReadinessProbe: &apiv1.Probe{
			InitialDelaySeconds: 5,
			PeriodSeconds:       5,
			FailureThreshold:    120,
			ProbeHandler: apiv1.ProbeHandler{
				HTTPGet: &apiv1.HTTPGetAction{
					// With hostNetwork, kubelet reaches the node loopback.
					// Bootstrap readiness must work before the controller receives its serving certificate.
					Host:   "127.0.0.1",
					Path:   "/readyz",
					Port:   intstr.FromInt(4222),
					Scheme: apiv1.URISchemeHTTP,
				},
			},
		},
		Ports: []apiv1.ContainerPort{
			{Name: "self", ContainerPort: 4222},
			{Name: "custom", ContainerPort: 4223},
		},
		VolumeMounts: []apiv1.VolumeMount{
			{
				Name:      "tmp",
				ReadOnly:  false,
				MountPath: "/tmp",
			},
			{
				Name:      "tmp",
				ReadOnly:  false,
				MountPath: "/run",
			},
			{
				Name:      "kube",
				ReadOnly:  false,
				MountPath: "/.kube",
			},
			{
				Name:      "downloaded",
				ReadOnly:  false,
				MountPath: "/deckhouse/downloaded",
			},
			{
				Name:      "dev-dir",
				ReadOnly:  false,
				MountPath: "/dev",
			},
		},
		SecurityContext: &apiv1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
			RunAsUser:              new(int64(0)),
			RunAsGroup:             new(int64(0)),
			RunAsNonRoot:           new(false),
			Privileged:             new(true),
		},
	}

	deckhouseInitContainer := apiv1.Container{
		Name:            "init-downloaded-modules",
		Image:           initContainerImage,
		ImagePullPolicy: apiv1.PullIfNotPresent,
		Command: []string{
			"sh", "-c", `mkdir -p /deckhouse/downloaded/modules && chown -hR 64535 /deckhouse/downloaded /deckhouse/downloaded/modules && chmod 0700 /deckhouse/downloaded /deckhouse/downloaded/modules`,
		},
		VolumeMounts: []apiv1.VolumeMount{
			{
				Name:      "deckhouse",
				ReadOnly:  false,
				MountPath: "/deckhouse",
			},
		},
		SecurityContext: &apiv1.SecurityContext{
			ReadOnlyRootFilesystem: new(true),
		},
	}

	modulesDirs := []string{
		"/deckhouse/modules",
		"/deckhouse/downloaded",
	}

	deckhouseContainerEnv := []apiv1.EnvVar{
		{
			Name: "DECKHOUSE_POD",
			ValueFrom: &apiv1.EnvVarSource{
				FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.name"},
			},
		},
		{
			Name: "DECKHOUSE_POD_IP",
			ValueFrom: &apiv1.EnvVarSource{
				FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIP"},
			},
		},
		{
			Name: "DECKHOUSE_NODE_NAME",
			ValueFrom: &apiv1.EnvVarSource{
				FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "spec.nodeName"},
			},
		},
		{
			Name:  "HELM_HOST",
			Value: "127.0.0.1:44434",
		},
		{
			Name:  "ADDON_OPERATOR_LISTEN_PORT",
			Value: "4222",
		},
		{
			Name:  "ADDON_OPERATOR_ADMISSION_SERVER_LISTEN_PORT",
			Value: "4223",
		},
		{
			Name:  "ADDON_OPERATOR_CRD_EXTRA_LABELS",
			Value: "heritage=deckhouse",
		},
		{
			Name:  "HELM_HISTORY_MAX",
			Value: "3",
		},
		{
			// GC trigger: a cycle runs once the heap grows GOGC% over the live set.
			// The in-cluster deckhouse runs GOGC=50 (fires at +50%) for steady-state
			// RSS frugality, and helm restores that on the post-converge Deployment.
			// The first converge is allocation-heavy — LoadModulesFromFS parses ~60
			// OpenAPI schemas, helm renders charts, hundreds of CRDs are applied — so
			// 50 collects ~twice as often, and Go's concurrent GC steals CPU from the
			// converge on a 2-vCPU master also running etcd/apiserver. 100 (the Go
			// default) roughly halves those cycles; the extra heap is bounded by the
			// GOMEMLIMIT backstop below.
			Name:  "GOGC",
			Value: "100",
		},
		{
			// Soft heap ceiling — a backstop, not a speedup. With GOGC=100 the heap
			// may grow to ~2x live size and this pod carries no memory limit, so an
			// absolute cap keeps a pathological spike from eating the master VM's RAM
			// (shared with etcd/apiserver/kubelet during bootstrap). It only engages
			// near the limit; in the common case peak heap stays well below it.
			Name:  "GOMEMLIMIT",
			Value: "1400MiB",
		},
		{
			// Disable client-side rate limiting during bootstrap. The bootstrap
			// incarnation installs hundreds of CRDs + runs initial kube-binding
			// Synchronization against a fresh, idle apiserver; the default client QPS
			// (5/10) serialized that into tens of seconds (client-side throttling).
			// QPS<0 makes client-go skip the rate limiter entirely (QPS=0 would fall
			// back to the 5 default, not disable) and defer fairness to apiserver APF.
			Name:  "KUBE_CLIENT_QPS",
			Value: "-1",
		},
		{
			Name:  "KUBE_CLIENT_BURST",
			Value: "-1",
		},
		{
			Name:  "OBJECT_PATCHER_KUBE_CLIENT_QPS",
			Value: "-1",
		},
		{
			Name:  "OBJECT_PATCHER_KUBE_CLIENT_BURST",
			Value: "-1",
		},
		{
			Name:  "HELM_MONITOR_KUBE_CLIENT_QPS",
			Value: "-1",
		},
		{
			Name:  "HELM_MONITOR_KUBE_CLIENT_BURST",
			Value: "-1",
		},
		{
			Name:  "ADDON_OPERATOR_CONFIG_MAP",
			Value: "deckhouse",
		},
		{
			Name:  "ADDON_OPERATOR_PROMETHEUS_METRICS_PREFIX",
			Value: "deckhouse_",
		},
		{
			Name: "ADDON_OPERATOR_NAMESPACE",
			ValueFrom: &apiv1.EnvVarSource{
				FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.namespace"},
			},
		},
		{
			Name:  "ADDON_OPERATOR_LISTEN_ADDRESS",
			Value: "127.0.0.1",
		},
		{
			Name:  "LOG_LEVEL",
			Value: params.LogLevel,
		},
		{
			Name:  "LOG_TYPE",
			Value: "json",
		},
		{
			Name:  "DECKHOUSE_BUNDLE",
			Value: params.Bundle,
		},
		{
			Name:  "DEBUG_HTTP_SERVER_ADDR",
			Value: "127.0.0.1:9652",
		},
		{
			Name:  "ADDON_OPERATOR_APPLIED_MODULE_EXTENDERS",
			Value: "EditionEnabled,Static,DynamicallyEnabled,KubeConfig,DeckhouseVersion,KubernetesVersion,Bootstrapped,ScriptEnabled,ModuleDependency",
		},
		{
			Name:  "DOWNLOADED_MODULES_DIR",
			Value: modulesDirs[1],
		},
		{
			Name:  "EXTERNAL_MODULES_DIR",
			Value: modulesDirs[1],
		},
		{
			Name:  "MODULES_DIR",
			Value: strings.Join(modulesDirs, pathSeparator),
		},
	}

	// Deployment composition
	deckhouseContainer.Env = deckhouseContainerEnv
	deckhousePodTemplate.Spec.Containers = []apiv1.Container{deckhouseContainer}
	deckhousePodTemplate.Spec.InitContainers = []apiv1.Container{deckhouseInitContainer}
	deckhouseDeployment.Spec.Template = deckhousePodTemplate

	return ParameterizeDeckhouseDeployment(deckhouseDeployment, params)
}

func DeckhouseNamespace(name string) *apiv1.Namespace {
	return &apiv1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				"heritage": "deckhouse",
				"extended-monitoring.deckhouse.io/enabled":   "",
				"pod-security.kubernetes.io/enforce":         "privileged",
				"pod-security.kubernetes.io/enforce-version": "latest",
			},
		},
		Spec: apiv1.NamespaceSpec{
			Finalizers: []apiv1.FinalizerName{
				apiv1.FinalizerKubernetes,
			},
		},
	}
}

func DeckhouseServiceAccount() *apiv1.ServiceAccount {
	return &apiv1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name: "deckhouse",
			Labels: map[string]string{
				"heritage":                     "deckhouse",
				"app.kubernetes.io/managed-by": "Helm",
			},
			Annotations: map[string]string{
				"meta.helm.sh/release-name":      "deckhouse",
				"meta.helm.sh/release-namespace": "d8-system",
			},
		},
		AutomountServiceAccountToken: new(false),
	}
}

func DeckhouseAdminClusterRole() *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: "cluster-admin",
			Labels: map[string]string{
				"heritage": "deckhouse",
			},
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{rbacv1.APIGroupAll},
				Resources: []string{rbacv1.ResourceAll},
				Verbs:     []string{rbacv1.VerbAll},
			},
			{
				NonResourceURLs: []string{rbacv1.NonResourceAll},
				Verbs:           []string{rbacv1.VerbAll},
			},
		},
	}
}

func DeckhouseAdminClusterRoleBinding() *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: "deckhouse",
			Labels: map[string]string{
				"heritage": "deckhouse",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     "cluster-admin",
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      rbacv1.ServiceAccountKind,
				Name:      "deckhouse",
				Namespace: "d8-system",
			},
		},
	}
}

func DeckhouseRegistrySecret(data map[string][]byte) *apiv1.Secret {
	ret := &apiv1.Secret{
		Type: apiv1.SecretTypeDockerConfigJson,
		ObjectMeta: metav1.ObjectMeta{
			Name: deckhouseRegistrySecretName,
			Labels: map[string]string{
				"heritage":                     "deckhouse",
				"app.kubernetes.io/managed-by": "Helm",
				"app":                          "registry",
			},
			Annotations: map[string]string{
				"meta.helm.sh/release-name":      "deckhouse",
				"meta.helm.sh/release-namespace": "d8-system",
			},
		},
		Data: data,
	}
	return ret
}

// RegistryBashibleConfigSecret is the node registry configuration the installer hands the first
// nodes, marked as the installer's.
//
// The mark is what keeps the registry module's switch gate from reading this document as one the v1
// implementation left: by its contents an installation with no registry settings is a v1 `Direct`
// cluster, and an installation from a bundle a v1 `Local` one, and the gate refuses both. See
// bashible.InstallerMarkAnnotation.
func RegistryBashibleConfigSecret(data map[string][]byte) *apiv1.Secret {
	ret := &apiv1.Secret{
		Type: apiv1.SecretTypeOpaque,
		ObjectMeta: metav1.ObjectMeta{
			Name: registryBashibleConfigSecretName,
			Labels: map[string]string{
				"heritage":                     "deckhouse",
				"app.kubernetes.io/managed-by": "Helm",
				"app":                          "registry",
			},
			Annotations: map[string]string{
				"helm.sh/resource-policy":        "keep",
				"meta.helm.sh/release-name":      "registry",
				"meta.helm.sh/release-namespace": "d8-system",
				bashible.InstallerMarkAnnotation: bashible.InstallerMark(data["config"]),
			},
		},
		Data: data,
	}
	return ret
}

// RegistryImageAddressConfigMap is the registry module's record that image references name the
// in-cluster registry, written by the installer where that is true from the start.
//
// Owned by the module's release rather than by the installer: the release is what withdraws it once
// the module stops managing the pull path, and the module keeps it from the moment it first reads it.
// No `keep` policy, unlike the bashible configuration, for exactly that reason.
func RegistryImageAddressConfigMap(data map[string]string) *apiv1.ConfigMap {
	return &apiv1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      registry_const.ImageAddressConfigMapName,
			Namespace: "d8-system",
			Labels: map[string]string{
				"heritage":                     "deckhouse",
				"module":                       "registry",
				"app":                          "registry",
				"app.kubernetes.io/managed-by": "Helm",
			},
			Annotations: map[string]string{
				"meta.helm.sh/release-name":      "registry",
				"meta.helm.sh/release-namespace": "d8-system",
			},
		},
		Data: data,
	}
}

func generateSecret(name, namespace string, data map[string][]byte, labels map[string]string) *apiv1.Secret {
	preparedLabels := make(map[string]string)
	maps.Copy(preparedLabels, labels)
	return &apiv1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    preparedLabels,
		},
		Data: data,
	}
}

const InfrastructureClusterStateName = "d8-cluster-terraform-state"

func SecretWithInfrastructureState(data []byte) *apiv1.Secret {
	return generateSecret(
		InfrastructureClusterStateName,
		"d8-system",
		map[string][]byte{
			"cluster-tf-state.json": data,
		},
		map[string]string{
			"heritage": "deckhouse",
		},
	)
}

func PatchWithInfrastructureState(stateData []byte) any {
	return map[string]any{
		"data": map[string]any{
			"cluster-tf-state.json": stateData,
		},
	}
}

func SecretWithClusterConfig(data []byte) *apiv1.Secret {
	return generateSecret(
		"d8-cluster-configuration",
		"kube-system",
		map[string][]byte{"cluster-configuration.yaml": data},
		map[string]string{"name": "d8-cluster-configuration"},
	)
}

const (
	ClusterKubernetesCm          = "d8-cluster-kubernetes"
	ClusterKubernetesCmNamespace = "kube-system"
)

// update-observer owns this object but only starts once the control-plane-manager DaemonSet is up,
// while node-controller and the release requirements check read it immediately — hence the seed.
// The heritage label is load-bearing: the label-objects ValidatingAdmissionPolicy keys off it, and
// that is what stops anyone but the platform's own service accounts from deleting this object.
func ClusterKubernetesConfigMap(kubernetesVersion string, trackDefault bool) *apiv1.ConfigMap {
	// A ConfigMap protocol value, unrelated to the ModuleConfig enum of the same spelling.
	updateMode := "Manual"
	if trackDefault {
		updateMode = "Automatic"
	}

	spec := fmt.Sprintf("desiredVersion: %q\nupdateMode: %s\n", kubernetesVersion, updateMode)
	// Only the floor: the rest of the status is observed, and its absence is what tells the hooks and
	// the observer that nothing has reconciled yet.
	status := fmt.Sprintf("maxUsedKubernetesVersion: %q\n", kubernetesVersion)

	return &apiv1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ClusterKubernetesCm,
			Namespace: ClusterKubernetesCmNamespace,
			Labels: map[string]string{
				"heritage": "deckhouse",
				"name":     ClusterKubernetesCm,
			},
		},
		Data: map[string]string{"spec": spec, "status": status},
	}
}

func SecretWithProviderClusterConfig(configData, discoveryData []byte) *apiv1.Secret {
	data := make(map[string][]byte)
	if configData != nil {
		data["cloud-provider-cluster-configuration.yaml"] = configData
	}

	if discoveryData != nil {
		data["cloud-provider-discovery-data.json"] = discoveryData
	}

	return generateSecret(
		"d8-provider-cluster-configuration",
		"kube-system",
		data,
		map[string]string{"name": "d8-provider-cluster-configuration"},
	)
}

// SecretWithCandiCloudProviderDiscoveryData carries the terraform-derived cloud
// discovery payload for mc-flow clusters, where the legacy
// d8-provider-cluster-configuration Secret is absent. The Secret lives in the
// provider's d8-cloud-provider-<name> namespace, alongside the module's
// workloads.
func SecretWithCandiCloudProviderDiscoveryData(namespace string, discoveryData []byte) *apiv1.Secret {
	return generateSecret(
		"d8-candi-cloud-provider-discovery-data",
		namespace,
		map[string][]byte{"cloud-provider-discovery-data.json": discoveryData},
		map[string]string{"name": "d8-candi-cloud-provider-discovery-data"},
	)
}

func SecretWithStaticClusterConfig(configData []byte) *apiv1.Secret {
	data := make(map[string][]byte)
	if configData != nil {
		data["static-cluster-configuration.yaml"] = configData
	}
	return generateSecret(
		"d8-static-cluster-configuration",
		"kube-system",
		data,
		map[string]string{"name": "d8-static-cluster-configuration"},
	)
}

func SecretNameForNodeInfrastructureState(nodeName string) string {
	return "d8-node-terraform-state-" + nodeName
}

func SecretWithNodeInfrastructureState(nodeName, nodeGroup string, data, settings []byte) *apiv1.Secret {
	body := map[string][]byte{"node-tf-state.json": data}
	if settings != nil {
		body["node-group-settings.json"] = settings
	}
	return generateSecret(
		SecretNameForNodeInfrastructureState(nodeName),
		"d8-system",
		body,
		map[string]string{
			"node.deckhouse.io/node-group":  nodeGroup,
			"node.deckhouse.io/node-name":   nodeName,
			NodeInfrastructureStateLabelKey: "",
			"heritage":                      "deckhouse",
		},
	)
}

func PatchWithNodeInfrastructureState(stateData []byte) any {
	return map[string]any{
		"data": map[string]any{
			"node-tf-state.json": stateData,
		},
	}
}

func SecretMasterDevicePath(nodeName string, devicePath []byte) *apiv1.Secret {
	return generateSecret(
		"d8-masters-kubernetes-data-device-path",
		"d8-system",
		map[string][]byte{
			nodeName: devicePath,
		},
		map[string]string{
			"heritage": "deckhouse",
		},
	)
}

func SecretConvergeState(state []byte) *apiv1.Secret {
	return generateSecret(
		"d8-dhctl-converge-state",
		"d8-system",
		map[string][]byte{
			"state.json": state,
		},
		map[string]string{},
	)
}

const (
	ClusterUUIDCmKey       = "cluster-uuid"
	ClusterUUIDCm          = "d8-cluster-uuid"
	ClusterUUIDCmNamespace = "kube-system"
)

func ClusterUUIDConfigMap(uuid string) *apiv1.ConfigMap {
	return &apiv1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ClusterUUIDCm,
			Namespace: ClusterUUIDCmNamespace,
			// The deckhouse global hook creates this same ConfigMap labelled when it
			// finds none, so dhctl's object must not differ from the hook's.
			Labels: map[string]string{"heritage": "deckhouse"},
		},
		Data: map[string]string{ClusterUUIDCmKey: uuid},
	}
}

const (
	CommanderUUIDCmKey       = "commander-uuid"
	CommanderUUIDCm          = "d8-commander-uuid"
	CommanderUUIDCmNamespace = "kube-system"
)

func CommanderUUIDConfigMap(uuid string) *apiv1.ConfigMap {
	return &apiv1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      CommanderUUIDCm,
			Namespace: CommanderUUIDCmNamespace,
		},
		Data: map[string]string{CommanderUUIDCmKey: uuid},
	}
}

func KubeDNSService(ipAddress string) *apiv1.Service {
	return &apiv1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kube-dns",
			Namespace: metav1.NamespaceSystem,
			Labels: map[string]string{
				"k8s-app": "kube-dns",
			},
		},
		Spec: apiv1.ServiceSpec{
			ClusterIP: ipAddress,
			Ports: []apiv1.ServicePort{
				{
					Name:       "dns",
					Port:       53,
					Protocol:   "UDP",
					TargetPort: intstr.FromInt(53),
				},
				{
					Name:       "dns-tcp",
					Port:       53,
					TargetPort: intstr.FromInt(53),
				},
			},
			Selector: map[string]string{
				"k8s-app": "kube-dns",
			},
		},
	}
}
