/*
Copyright 2025 Flant JSC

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
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/go-multierror"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	cloudprovider "k8s.io/cloud-provider"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

const (
	DVPVMHostnameLabel         = "dvp.deckhouse.io/hostname"
	attachmentDiskNameLabel    = "virtualMachineDiskName"
	attachmentMachineNameLabel = "virtualMachineName"
	DVPLoadBalancerLabelPrefix = "dvp.deckhouse.io/"

	DeckhouseManagedByLabelKey   = "deckhouse.io/managed-by"
	DeckhouseManagedByLabelValue = "deckhouse"
)

const (
	// DefaultVMDeletionTimeout is the maximum time to wait for VM deletion
	DefaultVMDeletionTimeout = 10 * time.Minute
	// DefaultDiskAttachTimeout is the maximum time to wait for a VirtualDisk to attach to a VM
	DefaultDiskAttachTimeout = 10 * time.Minute
)

type ComputeService struct {
	*Service
}

func NewComputeService(service *Service) *ComputeService {
	return &ComputeService{service}
}

func (c *ComputeService) CreateVM(ctx context.Context, machine *v1alpha2.VirtualMachine) (*v1alpha2.VirtualMachine, error) {
	if machine.Namespace != "" && machine.Namespace != c.namespace {
		return nil, fmt.Errorf("namespace mismatch: expected %s got %s", c.namespace, machine.ObjectMeta.Namespace)
	}

	machine.Namespace = c.namespace

	if err := c.client.Create(ctx, machine); err != nil {
		return nil, fmt.Errorf("create VirtualMachine resource: %w", err)
	}

	return machine, nil
}

func (c *ComputeService) UpdateVM(ctx context.Context, vm *v1alpha2.VirtualMachine) error {
	return c.client.Update(ctx, vm)
}

func (c *ComputeService) GetVMByName(ctx context.Context, name string) (*v1alpha2.VirtualMachine, error) {
	var instance v1alpha2.VirtualMachine

	if err := c.client.Get(ctx, types.NamespacedName{Name: name, Namespace: c.namespace}, &instance); err != nil {
		if k8serrors.IsNotFound(err) {
			return nil, cloudprovider.InstanceNotFound
		}
		return nil, err
	}
	return &instance, nil
}

func (c *ComputeService) GetVMByHostname(ctx context.Context, hostname string) (*v1alpha2.VirtualMachine, error) {
	var instanceList v1alpha2.VirtualMachineList

	selector, err := labels.Parse(fmt.Sprintf("%s=%s", DVPVMHostnameLabel, hostname))
	if err != nil {
		return nil, err
	}

	opts := &client.ListOptions{
		Namespace:     c.namespace,
		LabelSelector: selector,
	}

	if err := c.client.List(ctx, &instanceList, opts); err != nil {
		if k8serrors.IsNotFound(err) {
			return nil, cloudprovider.InstanceNotFound
		}
		return nil, err
	}

	if len(instanceList.Items) == 0 {
		return nil, cloudprovider.InstanceNotFound
	}

	if len(instanceList.Items) > 1 {
		return nil, fmt.Errorf("%w: %q", ErrVMHostnameAmbiguous, hostname)
	}

	return &instanceList.Items[0], nil
}

func (c *ComputeService) GetVMByID(ctx context.Context, id string) (*v1alpha2.VirtualMachine, error) {
	var (
		instanceList v1alpha2.VirtualMachineList
		instance     *v1alpha2.VirtualMachine
	)
	if err := c.client.List(ctx, &instanceList, &client.ListOptions{Namespace: c.namespace}); err != nil {
		return nil, err
	}

	for _, obj := range instanceList.Items {
		if obj.GetUID() == types.UID(id) {
			instance = &obj
			break
		}
	}

	if instance == nil {
		return nil, cloudprovider.InstanceNotFound
	}

	return instance, nil
}

func (c *ComputeService) DeleteVM(ctx context.Context, name string) error {
	vm, err := c.GetVMByName(ctx, name)
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get VirtualMachine resource: %w", err)
	}

	if err = c.client.Delete(ctx, vm); err != nil {
		return fmt.Errorf("delete VirtualMachine resource: %w", err)
	}

	// Create context with timeout for waiting
	waitCtx, cancel := context.WithTimeout(ctx, DefaultVMDeletionTimeout)
	defer cancel()

	klog.Infof("Waiting for VirtualMachine %s deletion (timeout: %v)", name, DefaultVMDeletionTimeout)

	// Wait for VM to be deleted with timeout
	err = c.Wait(waitCtx, name, vm, func(obj client.Object) (bool, error) {
		return obj == nil, nil
	})

	if err != nil {
		// Check if timeout exceeded
		if errors.Is(err, context.DeadlineExceeded) {
			klog.Warningf("VirtualMachine %s deletion timed out after %v, VM may still be terminating in parent DVP cluster", name, DefaultVMDeletionTimeout)
			return fmt.Errorf("VM deletion timeout after %v, VM may still be terminating in parent DVP cluster: %w", DefaultVMDeletionTimeout, err)
		}
		// Check if operation was canceled
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("VM deletion was canceled: %w", err)
		}
		// Other errors
		return fmt.Errorf("await VirtualMachine deletion: %w", err)
	}

	klog.Infof("VirtualMachine %s deleted successfully", name)
	return nil
}

func (c *ComputeService) GetDisksForDetachAndDelete(_ context.Context, vm *v1alpha2.VirtualMachine, detachDisks bool) ([]string, []string, error) {
	disksToDetach := make([]string, 0)
	disksToDelete := make([]string, 0)

	for _, device := range vm.Status.BlockDeviceRefs {
		if device.Kind != v1alpha2.DiskDevice {
			continue
		}
		if device.Hotplugged {
			if detachDisks {
				disksToDetach = append(disksToDetach, device.Name)
			}
			continue
		}
		disksToDelete = append(disksToDelete, device.Name)
	}

	return disksToDetach, disksToDelete, nil
}

func (c *ComputeService) StartVM(ctx context.Context, name string) error {
	err := c.client.Create(ctx, &v1alpha2.VirtualMachineOperation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: c.namespace,
		},
		Spec: v1alpha2.VirtualMachineOperationSpec{
			Type:           v1alpha2.VMOPTypeStart,
			VirtualMachine: name,
		},
	})
	if err != nil {
		return fmt.Errorf("create VirtualMachineOperation resource: %w", err)
	}

	err = c.Wait(ctx, name, &v1alpha2.VirtualMachine{}, func(obj client.Object) (bool, error) {
		if obj == nil {
			return false, nil
		}
		return obj.(*v1alpha2.VirtualMachine).Status.Phase == v1alpha2.MachineRunning, nil
	})
	if err != nil {
		return fmt.Errorf("wait for VM running phase: %w", err)
	}

	return nil
}

func (c *ComputeService) StopVM(ctx context.Context, name string) error {
	err := c.client.Create(ctx, &v1alpha2.VirtualMachineOperation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: c.namespace,
		},
		Spec: v1alpha2.VirtualMachineOperationSpec{
			Type:           v1alpha2.VMOPTypeStop,
			VirtualMachine: name,
		},
	})
	if err != nil {
		return fmt.Errorf("create VirtualMachineOperation resource: %w", err)
	}

	err = c.Wait(ctx, name, &v1alpha2.VirtualMachine{}, func(obj client.Object) (bool, error) {
		if obj == nil {
			return false, nil
		}
		return obj.(*v1alpha2.VirtualMachine).Status.Phase == v1alpha2.MachineStopped, nil
	})
	if err != nil {
		return fmt.Errorf("wait for VM starting phase: %w", err)
	}

	return nil
}

func (c *ComputeService) GetVMIPAddresses(vm *v1alpha2.VirtualMachine) ([]string, []string, error) {
	if vm == nil {
		return nil, nil, cloudprovider.InstanceNotFound
	}
	return []string{vm.Status.IPAddress}, []string{vm.Status.IPAddress}, nil
}

func (c *ComputeService) GetVMHostname(vm *v1alpha2.VirtualMachine) (string, error) {
	if vm == nil {
		return "", cloudprovider.InstanceNotFound
	}
	if hostname, ok := vm.Labels[DVPVMHostnameLabel]; ok {
		return hostname, nil
	}
	return "", cloudprovider.InstanceNotFound
}

func (c *ComputeService) AttachDiskToVM(ctx context.Context, diskName string, vmHostname string) error {
	vm, err := c.GetVMByHostname(ctx, vmHostname)
	if err != nil {
		return err
	}

	vmBDAName := fmt.Sprintf("vmbda-%s-%s", diskName, vmHostname)

	vmbda, err := c.getVMBDA(ctx, diskName, vmHostname)
	if vmbda != nil && err == nil {
		return c.WaitDiskAttaching(ctx, vmbda.Name, vmbda.UID)
	}

	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	vmbda = &v1alpha2.VirtualMachineBlockDeviceAttachment{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha2.VirtualMachineBlockDeviceAttachmentKind,
			APIVersion: v1alpha2.Version,
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      vmBDAName,
			Namespace: c.namespace,
			Labels: map[string]string{
				"deckhouse.io/managed-by":       "deckhouse",
				"dvp.deckhouse.io/cluster-uuid": vm.Labels["dvp.deckhouse.io/cluster-uuid"],
				"dvp.deckhouse.io/hostname":     vmHostname,
				attachmentDiskNameLabel:         diskName,
				attachmentMachineNameLabel:      vmHostname,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "virtualization.deckhouse.io/v1alpha2",
					Kind:       "VirtualMachine",
					Name:       vm.Name,
					UID:        vm.UID,
				},
			},
		},
		Spec: v1alpha2.VirtualMachineBlockDeviceAttachmentSpec{
			VirtualMachineName: vm.Name,
			BlockDeviceRef: v1alpha2.VMBDAObjectRef{
				Kind: v1alpha2.VMBDAObjectRefKindVirtualDisk,
				Name: diskName,
			},
		},
	}

	err = c.client.Create(ctx, vmbda)
	if err != nil {
		if !k8serrors.IsAlreadyExists(err) {
			return err
		}
		// Re-read the incarnation that actually exists, including its deletion state.
		vmbda, err = c.getVMBDA(ctx, diskName, vmHostname)
		if err != nil {
			return err
		}
	}
	return c.WaitDiskAttaching(ctx, vmbda.Name, vmbda.UID)
}

// DeleteVMBDAIfUnchanged deletes the observed version of the attachment.
func (c *ComputeService) DeleteVMBDAIfUnchanged(ctx context.Context, vmbda *v1alpha2.VirtualMachineBlockDeviceAttachment) error {
	return client.IgnoreNotFound(c.client.Delete(ctx, vmbda, client.Preconditions{
		UID: &vmbda.UID, ResourceVersion: &vmbda.ResourceVersion,
	}))
}

func (c *ComputeService) DetachDiskFromVM(ctx context.Context, diskName string, vmHostname string) error {
	vmbda, err := c.getVMBDA(ctx, diskName, vmHostname)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := c.client.Delete(ctx, vmbda, client.Preconditions{UID: &vmbda.UID}); err != nil && !k8serrors.IsNotFound(err) {
		return err
	}
	return nil
}

// WaitDiskDetaching waits until the VM releases the disk: the attachment is gone and the disk
// no longer lists the VM. A missing disk counts as released.
// When both the VM and its attachment are gone, vmName is empty. The wait can finish
// while DVP is still clearing the old VM entry from the VirtualDisk status.
func (c *ComputeService) WaitDiskDetaching(ctx context.Context, diskName, vmHostname, vmName string) error {
	return wait.PollUntilContextCancel(ctx, defaultWaitCheckInterval, true, func(ctx context.Context) (bool, error) {
		_, err := c.getVMBDA(ctx, diskName, vmHostname)
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return false, err
		}

		disk, err := NewDiskService(c.Service).GetDiskByName(ctx, diskName)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return true, nil
			}
			return false, err
		}

		for _, vm := range disk.Status.AttachedToVirtualMachines {
			if vm.Name == vmName {
				return false, nil
			}
		}
		return true, nil
	})
}

func (c *ComputeService) DetachDisksFromVM(ctx context.Context, disksName []string, vmName string) error {
	merr := &multierror.Error{}
	for _, diskName := range disksName {
		err := c.DetachDiskFromVM(ctx, diskName, vmName)
		if err != nil {
			merr = multierror.Append(merr, fmt.Errorf("detach VirtualDisk %s: %w", diskName, err))
		}
	}
	if err := merr.ErrorOrNil(); err != nil {
		return fmt.Errorf("detach VirtualDisks: %w", err)
	}
	return nil
}

func (c *ComputeService) getVMBDA(ctx context.Context, diskName string, vmHostname string) (*v1alpha2.VirtualMachineBlockDeviceAttachment, error) {
	selector, err := labels.Parse(fmt.Sprintf("%s=%s,%s=%s", attachmentDiskNameLabel, diskName, attachmentMachineNameLabel, vmHostname))
	if err != nil {
		return nil, err
	}

	var vmbdas v1alpha2.VirtualMachineBlockDeviceAttachmentList
	err = c.client.List(ctx, &vmbdas, &client.ListOptions{
		LabelSelector: selector,
		Namespace:     c.namespace,
	})
	if err != nil {
		return nil, err
	}

	if len(vmbdas.Items) == 0 {
		return nil, ErrNotFound
	}

	if len(vmbdas.Items) != 1 {
		return nil, fmt.Errorf("more attachments found than expected: please report a bug %w", ErrDuplicateAttachment)
	}

	return &vmbdas.Items[0], nil
}

func isDeckhouseManagedSecret(secret *corev1.Secret) bool {
	if secret.Labels == nil {
		return false
	}
	return secret.Labels[DeckhouseManagedByLabelKey] == DeckhouseManagedByLabelValue
}

func (c *ComputeService) CreateCloudInitProvisioningSecret(ctx context.Context, clusterUUID, vmHostname, name string, userData []byte, vmName string, vmUID types.UID) error {
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: c.namespace,
			Labels: map[string]string{
				DeckhouseManagedByLabelKey:      DeckhouseManagedByLabelValue,
				"dvp.deckhouse.io/cluster-uuid": clusterUUID,
				"dvp.deckhouse.io/hostname":     vmHostname,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "virtualization.deckhouse.io/v1alpha2",
					Kind:       "VirtualMachine",
					Name:       vmName,
					UID:        vmUID,
				},
			},
		},
		Immutable:  ptr.To(true),
		Type:       v1alpha2.SecretTypeCloudInit,
		StringData: map[string]string{"userData": string(userData)},
	}

	_, err := c.clientset.CoreV1().Secrets(c.namespace).Create(ctx, s, metav1.CreateOptions{})
	if err == nil {
		return nil
	}
	if !k8serrors.IsAlreadyExists(err) {
		return fmt.Errorf("create '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, err)
	}

	// Secret already exists — load it and decide what to do.
	existing, getErr := c.clientset.CoreV1().Secrets(c.namespace).Get(ctx, name, metav1.GetOptions{})
	if getErr != nil {
		return fmt.Errorf("get existing '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, getErr)
	}

	// Not managed by Deckhouse (legacy or user-created): keep as-is and continue reconcile.
	if !isDeckhouseManagedSecret(existing) {
		klog.Warningf(
			"cloud-init secret %s/%s already exists without %s=%s; leaving unchanged and continuing with existing userData",
			c.namespace, name, DeckhouseManagedByLabelKey, DeckhouseManagedByLabelValue,
		)
		return nil
	}

	if bytes.Equal(existing.Data["userData"], userData) {
		if existing.Immutable == nil || !*existing.Immutable {
			existing.Immutable = ptr.To(true)
			if _, updateErr := c.clientset.CoreV1().Secrets(c.namespace).Update(ctx, existing, metav1.UpdateOptions{}); updateErr != nil {
				return fmt.Errorf("patch immutable on existing '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, updateErr)
			}
		}
		return nil
	}

	// Immutable secret with different data: delete and recreate.
	if delErr := c.clientset.CoreV1().Secrets(c.namespace).Delete(ctx, name, metav1.DeleteOptions{}); delErr != nil && !k8serrors.IsNotFound(delErr) {
		return fmt.Errorf("delete stale '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, delErr)
	}
	if _, createErr := c.clientset.CoreV1().Secrets(c.namespace).Create(ctx, s, metav1.CreateOptions{}); createErr != nil && !k8serrors.IsAlreadyExists(createErr) {
		return fmt.Errorf("recreate '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, createErr)
	}
	return nil
}

func (c *ComputeService) EnsureCloudInitSecretImmutable(ctx context.Context, name string) error {
	secret, err := c.clientset.CoreV1().Secrets(c.namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, err)
	}

	if !isDeckhouseManagedSecret(secret) || (secret.Immutable != nil && *secret.Immutable) {
		return nil
	}

	secret.Immutable = ptr.To(true)
	if _, updateErr := c.clientset.CoreV1().Secrets(c.namespace).Update(ctx, secret, metav1.UpdateOptions{}); updateErr != nil {
		return fmt.Errorf("patch immutable on '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, updateErr)
	}
	return nil
}

func (c *ComputeService) DeleteCloudInitProvisioningSecret(ctx context.Context, name string) error {
	if err := c.clientset.CoreV1().Secrets(c.namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		if k8serrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("delete '%s[%s]' secret: %w", name, v1alpha2.SecretTypeCloudInit, err)
	}
	return nil
}

func (c *ComputeService) EnsureVMLabelByHostname(ctx context.Context, hostname, key, val string) error {
	vm, err := c.GetVMByHostname(ctx, hostname)
	if err != nil {
		return err
	}

	before := vm.DeepCopy()
	if vm.Labels == nil {
		vm.Labels = map[string]string{}
	}
	if cur, ok := vm.Labels[key]; ok && cur == val {
		return nil
	}
	vm.Labels[key] = val
	return c.client.Patch(ctx, vm, client.MergeFrom(before))
}

func (c *ComputeService) RemoveVMLabelByHostname(ctx context.Context, hostname, key string) error {
	vm, err := c.GetVMByHostname(ctx, hostname)
	if err != nil {
		return err
	}
	if vm.Labels == nil {
		return nil
	}
	if _, ok := vm.Labels[key]; !ok {
		return nil
	}
	before := vm.DeepCopy()
	delete(vm.Labels, key)
	return c.client.Patch(ctx, vm, client.MergeFrom(before))
}

// IsVMBDAttached excludes objects that still report Attached while hot-unplug is starting.
func IsVMBDAttached(vmbda *v1alpha2.VirtualMachineBlockDeviceAttachment) bool {
	return vmbda != nil && vmbda.DeletionTimestamp == nil &&
		vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseAttached
}

// IsDiskAttached confirms that DVP has mounted the disk on the VM named in this attachment.
func (c *ComputeService) IsDiskAttached(ctx context.Context, vmbda *v1alpha2.VirtualMachineBlockDeviceAttachment) (bool, error) {
	if !IsVMBDAttached(vmbda) {
		return false, nil
	}
	disk, err := NewDiskService(c.Service).GetDiskByName(ctx, vmbda.Spec.BlockDeviceRef.Name)
	if err != nil {
		return false, err
	}
	for _, vm := range disk.Status.AttachedToVirtualMachines {
		if vm.Name == vmbda.Spec.VirtualMachineName && vm.Mounted {
			return true, nil
		}
	}
	return false, nil
}

// WaitDiskAttaching follows one attachment incarnation, never a replacement with the same name.
func (c *ComputeService) WaitDiskAttaching(ctx context.Context, vmBDAName string, uid types.UID) error {
	var lastPhase v1alpha2.BlockDeviceAttachmentPhase
	return c.Wait(ctx, vmBDAName, &v1alpha2.VirtualMachineBlockDeviceAttachment{}, func(obj client.Object) (bool, error) {
		if obj == nil {
			return false, fmt.Errorf("vmBDA %s disappeared: %w", vmBDAName, ErrAttachmentChanged)
		}
		vmbda := obj.(*v1alpha2.VirtualMachineBlockDeviceAttachment)
		if vmbda.UID != uid || vmbda.DeletionTimestamp != nil || vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseTerminating {
			return false, fmt.Errorf("vmBDA %s uid=%s phase=%s deletionTimestamp=%v: %w", vmBDAName, vmbda.UID, vmbda.Status.Phase, vmbda.DeletionTimestamp, ErrAttachmentChanged)
		}
		if vmbda.Status.Phase != lastPhase {
			klog.Infof("Waiting for vmBDA %s uid=%s phase=%s", vmBDAName, vmbda.UID, vmbda.Status.Phase)
			lastPhase = vmbda.Status.Phase
		}
		if vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseFailed {
			return false, fmt.Errorf("disk attaching failed; check VirtualMachineBlockDeviceAttachment %s in the parent cluster", vmBDAName)
		}
		return c.IsDiskAttached(ctx, vmbda)
	})
}

func (c *ComputeService) GetVMBDA(ctx context.Context, diskName, vmHostname string) (*v1alpha2.VirtualMachineBlockDeviceAttachment, error) {
	return c.getVMBDA(ctx, diskName, vmHostname)
}
