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

// Package quota holds what the ProjectQuotaStatus controller and webhooks share: which keys a project quota
// accepts, how the module enforcement and the mode of a quota map to the label of a namespace, and how
// the usage of the namespaces adds up to the status of a ProjectQuotaStatus.
package quota

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/quota/evaluator"
)

const (
	// ProjectNamespacesAlias is an alias of ProjectNamespacesKey. The controller expands an alias when
	// it writes the ResourceQuota objects and leaves the object as written, so a GitOps tool does not see
	// a difference to sync.
	ProjectNamespacesAlias corev1.ResourceName = "projectNamespaces"
	// ProjectNamespacesKey counts the ProjectNamespace objects of the project. They live in the main
	// namespace only, so the usage of the project is that of its main namespace.
	ProjectNamespacesKey corev1.ResourceName = "count/projectnamespaces.deckhouse.io"

	// LoadBalancersAlias is an alias of services.loadbalancers kept for the projects of an earlier
	// release: the resourceQuota parameter of deckhouse.io/v1alpha2 took it, and the templates of their
	// own that turned it into services.loadbalancers still read it. A ResourceQuota does not accept it.
	LoadBalancersAlias corev1.ResourceName = "requests.loadbalancers"

	// ReservedPrefix is kept for the project-level keys that no ResourceQuota counts.
	ReservedPrefix = "projectquota.deckhouse.io/"

	// VirtualMachineGroup and VirtualMachineResource are the objects the vm family counts.
	VirtualMachineGroup    = "virtualization.deckhouse.io"
	VirtualMachineResource = "virtualmachines"
)

// standardKeys are the keys without a slash that a ResourceQuota counts in a namespace. resourcequotas
// is not among them: d8-project-quota takes one of it in every namespace by itself.
var standardKeys = []corev1.ResourceName{
	corev1.ResourceCPU,
	corev1.ResourceMemory,
	corev1.ResourceEphemeralStorage,
	corev1.ResourcePods,
	corev1.ResourceRequestsCPU,
	corev1.ResourceRequestsMemory,
	corev1.ResourceRequestsEphemeralStorage,
	corev1.ResourceRequestsStorage,
	corev1.ResourceLimitsCPU,
	corev1.ResourceLimitsMemory,
	corev1.ResourceLimitsEphemeralStorage,
	corev1.ResourceServices,
	corev1.ResourceServicesLoadBalancers,
	corev1.ResourceServicesNodePorts,
	corev1.ResourcePersistentVolumeClaims,
	corev1.ResourceConfigMaps,
	corev1.ResourceSecrets,
	corev1.ResourceReplicationControllers,
}

// futureFamilies are the parts of the keys of the project-level families, which no ResourceQuota
// counts. The keys of a family the quota counts (evaluator.IsVMKey) are accepted; the others are
// refused rather than taken for extended resources.
var futureFamilies = []string{
	".virtualization.deckhouse.io/",
	".loadbalancerclass.network.deckhouse.io/",
	".loadbalancerpool.network.deckhouse.io/",
	"loadbalancers.network.deckhouse.io/",
}

// Served says whether and how the API server serves the resource a count/ key names.
type Served int

const (
	ServedUnknown Served = iota
	// ServedNamespaced is a namespaced resource the resource quota controller can count.
	ServedNamespaced
	// ServedClusterScoped is a cluster-scoped resource, which no ResourceQuota counts.
	ServedClusterScoped
	// ServedNotCountable is a namespaced resource without one of the verbs the resource quota
	// controller needs: create, list, watch and delete.
	ServedNotCountable
	// ServedResourceMissing is a resource the group does not have, a typo.
	ServedResourceMissing
	// ServedGroupNotServed is a group the API server does not serve, the one of a module that is not
	// enabled yet.
	ServedGroupNotServed
)

// Discovery tells how the API server serves a resource.
type Discovery interface {
	Lookup(group, resource string) (Served, error)
}

// KeyCheck is the outcome of checking the keys of a quota.
type KeyCheck struct {
	// Denied are the reasons to refuse the quota.
	Denied []string
	// Warnings are kept keys that would be refused now, and keys of groups that are not served yet.
	Warnings []string
	// NotServed are the count/ keys of groups that are not served yet; nothing counts them.
	NotServed []string
}

// aliases are the keys a quota accepts for others, and the keys they stand for.
var aliases = map[corev1.ResourceName]corev1.ResourceName{
	ProjectNamespacesAlias: ProjectNamespacesKey,
	LoadBalancersAlias:     corev1.ResourceServicesLoadBalancers,
}

// CheckKeys checks the keys of hard. A key that old has already is kept with a warning when it would
// be refused now, so that an object accepted by an earlier release stays writable; only a key the
// write adds is checked strictly. A nil discovery skips the checks of count/ keys.
func CheckKeys(hard, old corev1.ResourceList, discovery Discovery) (KeyCheck, error) {
	var check KeyCheck
	for _, alias := range slices.Sorted(maps.Keys(aliases)) {
		key := aliases[alias]
		_, hasAlias := hard[alias]
		_, hasKey := hard[key]
		if !hasAlias || !hasKey {
			continue
		}
		_, hadAlias := old[alias]
		_, hadKey := old[key]
		if hadAlias && hadKey {
			// Canonical takes the lower of the two
			check.Warnings = append(check.Warnings, fmt.Sprintf("%s and %s are the same limit, and the lower one applies; set one of them", alias, key))
			continue
		}
		check.Denied = append(check.Denied, fmt.Sprintf("%s and %s are the same limit; set one of them", alias, key))
	}

	keys := make([]corev1.ResourceName, 0, len(hard))
	for key := range hard {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	for _, key := range keys {
		if key == LoadBalancersAlias {
			check.Warnings = append(check.Warnings, fmt.Sprintf("%s: use %s", key, corev1.ResourceServicesLoadBalancers))
		}
		// The API server refuses such a key or value in d8-project-quota, so the controller leaves it
		// out of the quota and the project quota does not limit it.
		if refusals := ResourceQuotaRefusals(Canonical(corev1.ResourceList{key: hard[key]})); len(refusals) > 0 {
			if _, kept := old[key]; kept {
				check.Warnings = append(check.Warnings, fmt.Sprintf("%s: %s; kept because the object already has it, but left out of the %s ResourceQuota",
					key, refusals[0].Reason, v1alpha3.ProjectQuotaName))
				continue
			}
			check.Denied = append(check.Denied, fmt.Sprintf("%s: %s", key, refusals[0].Reason))
			continue
		}
		reason, served, err := keyRefusal(key, discovery)
		if err != nil {
			return KeyCheck{}, err
		}
		if served == ServedGroupNotServed {
			check.NotServed = append(check.NotServed, string(key))
			check.Warnings = append(check.Warnings, fmt.Sprintf("%s: the API server does not serve this group yet, so nothing counts the key until the module that provides it is enabled", key))
			continue
		}
		if reason == "" {
			continue
		}
		if _, kept := old[key]; kept {
			check.Warnings = append(check.Warnings, fmt.Sprintf("%s: %s; the key is kept because the object has it already", key, reason))
			continue
		}
		check.Denied = append(check.Denied, fmt.Sprintf("%s: %s", key, reason))
	}
	if warning := vmAndPodKeys(hard); warning != "" {
		check.Warnings = append(check.Warnings, warning)
	}
	return check, nil
}

// vmAndPodKeys warns about a quota that limits virtual machines by their specification and pods by
// their requests or limits at once: the pod of a virtual machine counts in the keys of the pods too,
// twice during a migration, so a project with virtual machines reaches such a limit sooner than its
// virtual machines say.
func vmAndPodKeys(hard corev1.ResourceList) string {
	var vm, pod bool
	for key := range hard {
		name := string(key)
		switch {
		case evaluator.IsVMKey(key):
			vm = true
		case key == corev1.ResourceCPU || key == corev1.ResourceMemory || strings.HasPrefix(name, "requests.") || strings.HasPrefix(name, "limits."):
			pod = true
		}
	}
	if !vm || !pod {
		return ""
	}
	return "the quota limits virtual machines by their specification and pods by their requests or limits: the pod of a virtual machine counts in " +
		"the keys of pods too, twice while the machine migrates, so the project reaches those limits sooner than its virtual machines say"
}

// LBHard returns the limits of a canonical quota of the lb family.
func LBHard(canonical corev1.ResourceList) corev1.ResourceList {
	out := corev1.ResourceList{}
	for key, value := range canonical {
		if evaluator.IsLBKey(key) {
			out[key] = value.DeepCopy()
		}
	}
	return out
}

// VMHard returns the limits of a canonical quota of the vm family.
func VMHard(canonical corev1.ResourceList) corev1.ResourceList {
	out := corev1.ResourceList{}
	for key, value := range canonical {
		if evaluator.IsVMKey(key) {
			out[key] = value.DeepCopy()
		}
	}
	return out
}

// keyRefusal returns why the key is refused, empty when it is accepted, and how its resource is
// served for a count/ key.
func keyRefusal(key corev1.ResourceName, discovery Discovery) (string, Served, error) {
	name := string(key)
	switch {
	case key == ProjectNamespacesAlias, key == LoadBalancersAlias:
		return "", ServedUnknown, nil
	case name == "resourcequotas" || name == "count/resourcequotas":
		return "the d8-project-quota ResourceQuota takes one in every namespace of the project by itself; this key cannot be limited", ServedUnknown, nil
	case strings.HasPrefix(name, ReservedPrefix):
		return "the " + ReservedPrefix + " prefix is reserved and not implemented yet", ServedUnknown, nil
	case strings.HasPrefix(name, "count/"):
		return countKeyRefusal(strings.TrimPrefix(name, "count/"), discovery)
	case evaluator.IsVMKey(key):
		if discovery == nil {
			return "", ServedUnknown, nil
		}
		served, err := discovery.Lookup(VirtualMachineGroup, VirtualMachineResource)
		if err != nil {
			return "", ServedUnknown, fmt.Errorf("look up the virtual machines: %w", err)
		}
		return "", served, nil
	case evaluator.IsLBKey(key):
		return "", ServedUnknown, nil
	case isFutureFamily(name):
		return "the project quota does not count this family of keys yet", ServedUnknown, nil
	case slices.Contains(standardKeys, key),
		strings.HasPrefix(name, corev1.ResourceRequestsHugePagesPrefix),
		isExtendedRequest(name),
		isStorageClassKey(name),
		isDeviceClassKey(name):
		return "", ServedUnknown, nil
	}
	return "a ResourceQuota does not count this key; see the list of accepted keys in the documentation of the project quota", ServedUnknown, nil
}

func countKeyRefusal(resource string, discovery Discovery) (string, Served, error) {
	if resource == "" {
		return "the key names no resource", ServedUnknown, nil
	}
	if discovery == nil {
		return "", ServedUnknown, nil
	}
	name, group, _ := strings.Cut(resource, ".")
	served, err := discovery.Lookup(group, name)
	if err != nil {
		return "", ServedUnknown, fmt.Errorf("look up the %q resource: %w", resource, err)
	}
	switch served {
	case ServedClusterScoped:
		return "the resource is cluster-scoped, and a ResourceQuota counts only namespaced objects", served, nil
	case ServedNotCountable:
		return "the resource lacks one of the verbs create, list, watch and delete, so the resource quota controller does not count it", served, nil
	case ServedResourceMissing:
		return "the API server serves the group but no such resource in it; check the spelling (the resource is plural and lowercase)", served, nil
	}
	return "", served, nil
}

func isFutureFamily(name string) bool {
	return slices.ContainsFunc(futureFamilies, func(part string) bool { return strings.Contains(name, part) })
}

// isExtendedRequest reports a request of an extended resource, such as requests.nvidia.com/gpu.
func isExtendedRequest(name string) bool {
	return strings.HasPrefix(name, corev1.DefaultResourceRequestsPrefix) && strings.Contains(name, "/")
}

// isStorageClassKey reports <class>.storageclass.storage.k8s.io/requests.storage and
// <class>.storageclass.storage.k8s.io/persistentvolumeclaims.
func isStorageClassKey(name string) bool {
	class, limit, ok := strings.Cut(name, ".storageclass.storage.k8s.io/")
	return ok && class != "" && (limit == string(corev1.ResourceRequestsStorage) || limit == string(corev1.ResourcePersistentVolumeClaims))
}

// isDeviceClassKey reports <class>.deviceclass.resource.k8s.io/devices.
func isDeviceClassKey(name string) bool {
	class, limit, ok := strings.Cut(name, ".deviceclass.resource.k8s.io/")
	return ok && class != "" && limit == "devices"
}

// Canonical returns hard with the aliases expanded. Of an alias and the key it stands for, which a
// stored object may hold both, the lower limit is taken.
func Canonical(hard corev1.ResourceList) corev1.ResourceList {
	out := make(corev1.ResourceList, len(hard))
	for key, value := range hard {
		if canonical, ok := aliases[key]; ok {
			key = canonical
		}
		if other, ok := out[key]; ok && other.Cmp(value) <= 0 {
			continue
		}
		out[key] = value.DeepCopy()
	}
	return out
}

// ResourceQuotaHard returns the limits of a canonical quota that go into the d8-project-quota
// ResourceQuota: everything but the project-level keys, which never go into one, and the keys and
// values the API server refuses in a ResourceQuota (see ResourceQuotaRefusals).
func ResourceQuotaHard(canonical corev1.ResourceList) corev1.ResourceList {
	out := make(corev1.ResourceList, len(canonical))
	for key, value := range canonical {
		if !inResourceQuota(key) || resourceQuotaRefusal(key, value) != "" {
			continue
		}
		out[key] = value.DeepCopy()
	}
	return out
}

// Refusal is a key of a quota that the API server refuses, with its value, in a ResourceQuota, and why.
type Refusal struct {
	Key    corev1.ResourceName
	Reason string
}

// ResourceQuotaRefusals returns, sorted by key, the keys of a canonical quota that go into the
// d8-project-quota ResourceQuota and that the API server would refuse there, with their values.
// ResourceQuotaHard leaves these keys out.
func ResourceQuotaRefusals(canonical corev1.ResourceList) []Refusal {
	var refusals []Refusal
	for key, value := range canonical {
		if !inResourceQuota(key) {
			continue
		}
		if reason := resourceQuotaRefusal(key, value); reason != "" {
			refusals = append(refusals, Refusal{Key: key, Reason: reason})
		}
	}
	slices.SortFunc(refusals, func(a, b Refusal) int { return strings.Compare(string(a.Key), string(b.Key)) })
	return refusals
}

// inResourceQuota reports whether a key of a canonical quota goes into the ResourceQuota objects.
func inResourceQuota(key corev1.ResourceName) bool {
	name := string(key)
	return !strings.HasPrefix(name, ReservedPrefix) && (strings.HasPrefix(name, "count/") || !isFutureFamily(name))
}

// resourceQuotaKeys are the names without a slash a ResourceQuota accepts, beside the ones of huge
// pages: IsStandardQuotaResourceName of the API server.
var resourceQuotaKeys = append(slices.Clone(standardKeys), corev1.ResourceQuotas)

// wholeResourceQuotaKeys are the names without a slash whose limit must be a whole number:
// IsIntegerResourceName of the API server.
var wholeResourceQuotaKeys = []corev1.ResourceName{
	corev1.ResourcePods,
	corev1.ResourceQuotas,
	corev1.ResourceServices,
	corev1.ResourceReplicationControllers,
	corev1.ResourceSecrets,
	corev1.ResourceConfigMaps,
	corev1.ResourcePersistentVolumeClaims,
	corev1.ResourceServicesNodePorts,
	corev1.ResourceServicesLoadBalancers,
}

// resourceQuotaRefusal returns why the API server refuses the key with the value in spec.hard of a
// ResourceQuota, empty when it accepts them. It follows ValidateResourceQuotaSpec of the API server:
// the key is a qualified name, a key without a slash is a standard resource name of a quota, the value
// is not negative, and the value of a key that counts objects or devices is a whole number. Such a
// d8-project-quota cannot be made at all, and the namespaces of the project would wait for it.
func resourceQuotaRefusal(key corev1.ResourceName, value resource.Quantity) string {
	name := string(key)
	if len(validation.IsQualifiedName(name)) > 0 {
		return "a ResourceQuota does not accept this key"
	}
	if !strings.Contains(name, "/") && !slices.Contains(resourceQuotaKeys, key) &&
		!strings.HasPrefix(name, corev1.ResourceHugePagesPrefix) && !strings.HasPrefix(name, corev1.ResourceRequestsHugePagesPrefix) {
		return "a ResourceQuota does not accept this key"
	}
	if value.Sign() < 0 {
		return "a ResourceQuota does not accept a negative limit"
	}
	if wholeResourceQuotaKey(name) && value.MilliValue()%1000 != 0 {
		return "a ResourceQuota accepts only a whole number"
	}
	return ""
}

// wholeResourceQuotaKey reports a key whose limit must be a whole number: one of
// wholeResourceQuotaKeys, or an extended resource of the API server, a key with a slash outside the
// kubernetes.io domains and without the requests. prefix, such as count/deployments.apps.
func wholeResourceQuotaKey(name string) bool {
	if slices.Contains(wholeResourceQuotaKeys, corev1.ResourceName(name)) {
		return true
	}
	if !strings.Contains(name, "/") || strings.Contains(name, corev1.ResourceDefaultNamespacePrefix) ||
		strings.HasPrefix(name, corev1.DefaultResourceRequestsPrefix) {
		return false
	}
	return len(validation.IsQualifiedName(corev1.DefaultResourceRequestsPrefix+name)) == 0
}
