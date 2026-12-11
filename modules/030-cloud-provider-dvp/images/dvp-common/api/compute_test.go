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
	"errors"
	"testing"
	"time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"
)

func makeVMBDA(diskName, vmHostname string, terminating bool) *v1alpha2.VirtualMachineBlockDeviceAttachment {
	vmbda := &v1alpha2.VirtualMachineBlockDeviceAttachment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vmbda-" + diskName + "-" + vmHostname,
			Namespace: testNamespace,
			Labels: map[string]string{
				attachmentDiskNameLabel:    diskName,
				attachmentMachineNameLabel: vmHostname,
			},
		},
	}
	vmbda.Spec = v1alpha2.VirtualMachineBlockDeviceAttachmentSpec{
		VirtualMachineName: vmHostname,
		BlockDeviceRef: v1alpha2.VMBDAObjectRef{
			Kind: v1alpha2.VMBDAObjectRefKindVirtualDisk,
			Name: diskName,
		},
	}
	if terminating {
		vmbda.Finalizers = []string{"virtualization.deckhouse.io/vmbda-protection"}
		vmbda.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	}
	return vmbda
}

func makeAttachedVMD(name string, vmNames ...string) *v1alpha2.VirtualDisk {
	vd := makeVMD(name, v1alpha2.DiskReady, nil)
	for _, vmName := range vmNames {
		vd.Status.AttachedToVirtualMachines = append(vd.Status.AttachedToVirtualMachines, v1alpha2.AttachedVirtualMachine{Name: vmName, Mounted: true})
	}
	return vd
}

func TestWaitDiskDetaching(t *testing.T) {
	const (
		disk     = "pvc-1"
		hostname = "worker-0"
		vmName   = "cluster-worker-0"
	)

	tests := []struct {
		name     string
		objs     []ctrlclient.Object
		detached bool
	}{
		{
			name: "attachment still exists",
			objs: []ctrlclient.Object{makeVMBDA(disk, hostname, false), makeAttachedVMD(disk, vmName)},
		},
		{
			name: "attachment is terminating",
			objs: []ctrlclient.Object{makeVMBDA(disk, hostname, true), makeAttachedVMD(disk)},
		},
		{
			name: "attachment is gone but the disk still lists the VM",
			objs: []ctrlclient.Object{makeAttachedVMD(disk, vmName)},
		},
		{
			name:     "disk is released",
			objs:     []ctrlclient.Object{makeAttachedVMD(disk)},
			detached: true,
		},
		{
			name:     "disk is already given to another VM",
			objs:     []ctrlclient.Object{makeVMBDA(disk, "worker-1", false), makeAttachedVMD(disk, "cluster-worker-1")},
			detached: true,
		},
		{
			name:     "disk is deleted",
			detached: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(tt.objs...).Build()
			compute := NewComputeService(&Service{client: c, namespace: testNamespace})

			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			err := compute.WaitDiskDetaching(ctx, disk, hostname, vmName)

			if tt.detached && err != nil {
				t.Fatalf("expected the disk to be detached, got %v", err)
			}
			if !tt.detached && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected to keep waiting until the deadline, got %v", err)
			}
		})
	}
}

func TestWaitDiskAttachingTracksUIDAndReadiness(t *testing.T) {
	for _, tc := range []struct {
		name        string
		phase       v1alpha2.BlockDeviceAttachmentPhase
		deleting    bool
		uid         types.UID
		vm          string
		mounted     bool
		missing     bool
		wantChanged bool
		wantTimeout bool
	}{
		{name: "ready", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, uid: "old", vm: "worker-0", mounted: true},
		{name: "deleting Attached", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, deleting: true, uid: "old", vm: "worker-0", mounted: true, wantChanged: true},
		{name: "Terminating without timestamp", phase: v1alpha2.BlockDeviceAttachmentPhaseTerminating, uid: "old", wantChanged: true},
		{name: "replacement already Attached", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, uid: "new", vm: "worker-0", mounted: true, wantChanged: true},
		{name: "disappeared", missing: true, wantChanged: true},
		{name: "mounted on different VM", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, uid: "old", vm: "worker-1", mounted: true, wantTimeout: true},
		{name: "not mounted yet", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, uid: "old", vm: "worker-0", wantTimeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attachment := makeVMBDA("pvc-1", "worker-0", tc.deleting)
			attachment.UID = tc.uid
			attachment.Status.Phase = tc.phase
			disk := makeAttachedVMD("pvc-1", tc.vm)
			disk.Status.AttachedToVirtualMachines[0].Mounted = tc.mounted
			objs := []ctrlclient.Object{disk}
			if !tc.missing {
				objs = append(objs, attachment)
			}
			c := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(objs...).Build()
			compute := NewComputeService(&Service{client: c, namespace: testNamespace})
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			err := compute.WaitDiskAttaching(ctx, attachment.Name, "old")
			if tc.wantChanged {
				if !errors.Is(err, ErrAttachmentChanged) {
					t.Fatalf("expected attachment change, got %v", err)
				}
			} else if tc.wantTimeout {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected readiness timeout, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAttachDiskToVMAlreadyExistsRechecksDeletion(t *testing.T) {
	attachment := makeVMBDA("pvc-1", "worker-0", true)
	attachment.Status.Phase = v1alpha2.BlockDeviceAttachmentPhaseAttached
	vm := &v1alpha2.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: "worker-0", Namespace: testNamespace, Labels: map[string]string{DVPVMHostnameLabel: "worker-0"}}}
	creates := 0
	c := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(vm).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.CreateOption) error {
			creates++
			// Simulate the old object appearing between the initial GET and CREATE.
			if err := c.Create(ctx, attachment); err != nil {
				return err
			}
			if err := c.Delete(ctx, attachment); err != nil {
				return err
			}
			return k8serrors.NewAlreadyExists(schema.GroupResource{Group: "virtualization.deckhouse.io", Resource: "virtualmachineblockdeviceattachments"}, obj.GetName())
		}}).Build()
	compute := NewComputeService(&Service{client: c, namespace: testNamespace})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := compute.AttachDiskToVM(ctx, "pvc-1", "worker-0"); !errors.Is(err, ErrAttachmentChanged) {
		t.Fatalf("expected terminating object to be rejected, got %v", err)
	}
	if creates != 1 {
		t.Fatalf("creates=%d, want 1", creates)
	}
}

func TestWaitDiskAttachingStopsWhenUIDChanges(t *testing.T) {
	attachment := makeVMBDA("pvc-1", "worker-0", false)
	attachment.UID = "old"
	attachment.Status.Phase = v1alpha2.BlockDeviceAttachmentPhasePending
	reads := 0
	c := fake.NewClientBuilder().WithScheme(newTestScheme(t)).WithObjects(attachment, makeAttachedVMD("pvc-1", "worker-0")).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c ctrlclient.WithWatch, key ctrlclient.ObjectKey, obj ctrlclient.Object, opts ...ctrlclient.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if a, ok := obj.(*v1alpha2.VirtualMachineBlockDeviceAttachment); ok {
				reads++
				if reads > 1 {
					a.UID = "new"
					a.Status.Phase = v1alpha2.BlockDeviceAttachmentPhaseAttached
				}
			}
			return nil
		}}).Build()
	compute := NewComputeService(&Service{client: c, namespace: testNamespace})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := compute.WaitDiskAttaching(ctx, attachment.Name, "old"); !errors.Is(err, ErrAttachmentChanged) {
		t.Fatalf("must reject replacement during polling: %v", err)
	}
	if reads != 2 {
		t.Fatalf("reads=%d, want 2", reads)
	}
}
