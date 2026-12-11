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

// nolint:gci
package service

import (
	"context"
	"strings"
	"testing"
	"time"

	dvpapi "dvp-common/api"
	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/deckhouse/virtualization/api/core/v1alpha2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const testDisk = "pvc-1"
const testNode = "worker-0"
const testVM = "cluster-worker-0"

func attachmentTestObjects(phase v1alpha2.BlockDeviceAttachmentPhase) (*v1alpha2.VirtualMachine, *v1alpha2.VirtualDisk, *v1alpha2.VirtualMachineBlockDeviceAttachment) {
	vm := &v1alpha2.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: testVM, Namespace: "default", Labels: map[string]string{dvpapi.DVPVMHostnameLabel: testNode}}}
	disk := &v1alpha2.VirtualDisk{ObjectMeta: metav1.ObjectMeta{Name: testDisk, Namespace: "default", Labels: map[string]string{"virtualDiskName": testDisk}}, Status: v1alpha2.VirtualDiskStatus{AttachedToVirtualMachines: []v1alpha2.AttachedVirtualMachine{{Name: testVM, Mounted: true}}}}
	attachment := &v1alpha2.VirtualMachineBlockDeviceAttachment{
		ObjectMeta: metav1.ObjectMeta{Name: "vmbda-" + testDisk + "-" + testNode, Namespace: "default", UID: "old", Labels: map[string]string{"virtualMachineDiskName": testDisk, "virtualMachineName": testNode}},
		Spec:       v1alpha2.VirtualMachineBlockDeviceAttachmentSpec{VirtualMachineName: testVM, BlockDeviceRef: v1alpha2.VMBDAObjectRef{Kind: v1alpha2.VMBDAObjectRefKindVirtualDisk, Name: testDisk}},
		Status:     v1alpha2.VirtualMachineBlockDeviceAttachmentStatus{Phase: phase},
	}
	return vm, disk, attachment
}

func attachmentTestController(t *testing.T, funcs interceptor.Funcs, objs ...ctrlclient.Object) (*ControllerService, ctrlclient.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha2.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
	service := dvpapi.NewService(c, nil, "default")
	return NewController(&dvpapi.DVPCloudAPI{ComputeService: dvpapi.NewComputeService(service), DiskService: dvpapi.NewDiskService(service)}, "cluster"), c
}

func TestControllerPublishVolumeAttachmentState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		phase    v1alpha2.BlockDeviceAttachmentPhase
		deleting bool
		missing  bool
		mounted  bool
		diskHeld bool
		vmName   string
		code     codes.Code
	}{
		{name: "attached", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, mounted: true, vmName: testVM},
		{name: "deleting Attached", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, deleting: true, mounted: true, vmName: testVM, code: codes.Unavailable},
		{name: "Terminating without timestamp", phase: v1alpha2.BlockDeviceAttachmentPhaseTerminating, code: codes.Unavailable},
		{name: "Pending", phase: v1alpha2.BlockDeviceAttachmentPhasePending, code: codes.DeadlineExceeded},
		{name: "wrong VM", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, mounted: true, vmName: "another-vm", code: codes.DeadlineExceeded},
		{name: "not mounted", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, vmName: testVM, code: codes.DeadlineExceeded},
		{name: "Failed cleaned for retry", phase: v1alpha2.BlockDeviceAttachmentPhaseFailed, code: codes.Unavailable},
		{name: "new attachment", missing: true},
		{name: "old disk status blocks a new attachment", missing: true, diskHeld: true, vmName: testVM, code: codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm, disk, attachment := attachmentTestObjects(tc.phase)
			disk.Status.AttachedToVirtualMachines[0] = v1alpha2.AttachedVirtualMachine{Name: tc.vmName, Mounted: tc.mounted}
			if tc.deleting {
				attachment.Finalizers = []string{"virtualization.deckhouse.io/vmbda-protection"}
				attachment.DeletionTimestamp = &metav1.Time{Time: time.Now()}
			}
			objs := []ctrlclient.Object{vm, disk}
			if !tc.missing {
				objs = append(objs, attachment)
			} else if !tc.diskHeld {
				disk.Status.AttachedToVirtualMachines = nil
			}
			funcs := interceptor.Funcs{Create: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.CreateOption) error {
				if a, ok := obj.(*v1alpha2.VirtualMachineBlockDeviceAttachment); ok {
					a.Status.Phase = v1alpha2.BlockDeviceAttachmentPhaseAttached
					var currentDisk v1alpha2.VirtualDisk
					if err := c.Get(ctx, ctrlclient.ObjectKeyFromObject(disk), &currentDisk); err != nil {
						return err
					}
					currentDisk.Status.AttachedToVirtualMachines = []v1alpha2.AttachedVirtualMachine{{Name: testVM, Mounted: true}}
					if err := c.Update(ctx, &currentDisk); err != nil {
						return err
					}
				}
				return c.Create(ctx, obj, opts...)
			}}
			controller, c := attachmentTestController(t, funcs, objs...)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			response, err := controller.ControllerPublishVolume(ctx, &csi.ControllerPublishVolumeRequest{VolumeId: testDisk, NodeId: testNode})
			if status.Code(err) != tc.code {
				t.Fatalf("response=%v err=%v, want %s", response, err, tc.code)
			}
			var list v1alpha2.VirtualMachineBlockDeviceAttachmentList
			if err := c.List(context.Background(), &list); err != nil {
				t.Fatal(err)
			}
			if tc.phase == v1alpha2.BlockDeviceAttachmentPhaseFailed && len(list.Items) != 0 {
				t.Fatal("Failed attachment must be cleaned up")
			}
			if tc.diskHeld && len(list.Items) != 0 {
				t.Fatal("a new attachment must not be created before the old disk status is cleared")
			}
			if tc.deleting && (len(list.Items) != 1 || list.Items[0].UID != "old") {
				t.Fatal("terminating attachment must not be recreated")
			}
		})
	}
}

func TestControllerPublishFailedAttachmentKeepsReplacement(t *testing.T) {
	vm, disk, attachment := attachmentTestObjects(v1alpha2.BlockDeviceAttachmentPhaseFailed)
	replacement := attachment.DeepCopy()
	replacement.UID = "replacement"
	replacement.Status.Phase = v1alpha2.BlockDeviceAttachmentPhaseAttached

	replaced := false
	replace := func(ctx context.Context, c ctrlclient.WithWatch) {
		t.Helper()
		if replaced {
			return
		}
		if err := c.Delete(ctx, attachment); err != nil {
			t.Fatal(err)
		}
		if err := c.Create(ctx, replacement); err != nil {
			t.Fatal(err)
		}
		replaced = true
	}

	attachmentLists := 0
	funcs := interceptor.Funcs{
		List: func(ctx context.Context, c ctrlclient.WithWatch, list ctrlclient.ObjectList, opts ...ctrlclient.ListOption) error {
			if _, ok := list.(*v1alpha2.VirtualMachineBlockDeviceAttachmentList); ok {
				attachmentLists++
				if attachmentLists == 2 {
					replace(ctx, c)
				}
			}
			return c.List(ctx, list, opts...)
		},
		Delete: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.DeleteOption) error {
			replace(ctx, c)
			return c.Delete(ctx, obj, opts...)
		},
	}
	controller, c := attachmentTestController(t, funcs, vm, disk, attachment)
	ctx := context.Background()
	_, err := controller.ControllerPublishVolume(ctx, &csi.ControllerPublishVolumeRequest{VolumeId: testDisk, NodeId: testNode})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("got %v, want Unavailable", err)
	}
	var current v1alpha2.VirtualMachineBlockDeviceAttachment
	if err := c.Get(ctx, ctrlclient.ObjectKeyFromObject(replacement), &current); err != nil {
		t.Fatal(err)
	}
	if current.UID != replacement.UID {
		t.Fatalf("found attachment UID %q, want %q", current.UID, replacement.UID)
	}
}

func TestControllerUnpublishVolumeWaitsForRelease(t *testing.T) {
	for _, tc := range []struct {
		name              string
		phase             v1alpha2.BlockDeviceAttachmentPhase
		finalizer         bool
		missingAttachment bool
		missingVM         bool
		diskHeld          bool
		code              codes.Code
	}{
		{name: "Failed can be unpublished", phase: v1alpha2.BlockDeviceAttachmentPhaseFailed},
		{name: "Failed still finalizing", phase: v1alpha2.BlockDeviceAttachmentPhaseFailed, finalizer: true, code: codes.Unavailable},
		{name: "Attached still finalizing", phase: v1alpha2.BlockDeviceAttachmentPhaseAttached, finalizer: true, code: codes.Unavailable},
		{name: "attachment gone but hot-unplug pending", missingAttachment: true, diskHeld: true, code: codes.Unavailable},
		{name: "already detached", missingAttachment: true},
		{name: "VM gone but attachment finalizing", missingVM: true, finalizer: true, code: codes.Unavailable},
		{name: "VM gone but disk still held", missingVM: true, diskHeld: true, code: codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm, disk, attachment := attachmentTestObjects(tc.phase)
			if !tc.diskHeld {
				disk.Status.AttachedToVirtualMachines = nil
			}
			if tc.finalizer {
				attachment.Finalizers = []string{"virtualization.deckhouse.io/vmbda-protection"}
			}
			objs := []ctrlclient.Object{disk}
			if !tc.missingVM {
				objs = append(objs, vm)
			}
			if !tc.missingAttachment {
				objs = append(objs, attachment)
			}
			controller, _ := attachmentTestController(t, interceptor.Funcs{}, objs...)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			response, err := controller.ControllerUnpublishVolume(ctx, &csi.ControllerUnpublishVolumeRequest{VolumeId: testDisk, NodeId: testNode})
			if status.Code(err) != tc.code {
				t.Fatalf("response=%v err=%v, want %s", response, err, tc.code)
			}
		})
	}
}

func TestGetDevicePathRequiresLocalMountedDisk(t *testing.T) {
	for _, tc := range []struct {
		name, vmName string
		mounted      bool
		want         string
	}{
		{name: "wrong VM", vmName: "another-vm", mounted: true, want: "not mounted"},
		{name: "not mounted", vmName: testVM, want: "not mounted"},
		{name: "device absent", vmName: testVM, mounted: true, want: "device path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vm, disk, _ := attachmentTestObjects(v1alpha2.BlockDeviceAttachmentPhaseAttached)
			disk.Status.AttachedToVirtualMachines[0] = v1alpha2.AttachedVirtualMachine{Name: tc.vmName, Mounted: tc.mounted}
			controller, _ := attachmentTestController(t, interceptor.Funcs{}, vm, disk)
			node := NewNode(testNode, controller.dvpCloudAPI)
			path, err := node.getDevicePath(context.Background(), testDisk)
			if path != "" || status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("path=%q err=%v, want Unavailable containing %q", path, err, tc.want)
			}
		})
	}
}

func TestUnpublishWaitsForFinalizerAndDiskStatus(t *testing.T) {
	vm, disk, attachment := attachmentTestObjects(v1alpha2.BlockDeviceAttachmentPhaseAttached)
	attachment.Finalizers = []string{"virtualization.deckhouse.io/vmbda-protection"}
	attachmentLists, diskLists := 0, 0
	funcs := interceptor.Funcs{List: func(ctx context.Context, c ctrlclient.WithWatch, list ctrlclient.ObjectList, opts ...ctrlclient.ListOption) error {
		if _, ok := list.(*v1alpha2.VirtualMachineBlockDeviceAttachmentList); ok {
			attachmentLists++
			// The first GET-by-labels is for DELETE. The following poll still sees the
			// terminating object; only the next poll observes completion of hot-unplug.
			if attachmentLists == 3 {
				var a v1alpha2.VirtualMachineBlockDeviceAttachment
				if err := c.Get(ctx, ctrlclient.ObjectKeyFromObject(attachment), &a); err != nil {
					return err
				}
				a.Finalizers = nil
				if err := c.Update(ctx, &a); err != nil {
					return err
				}
			}
		}
		if err := c.List(ctx, list, opts...); err != nil {
			return err
		}
		if disks, ok := list.(*v1alpha2.VirtualDiskList); ok {
			diskLists++
			// VD status can lag behind removal of the attachment itself.
			if diskLists >= 2 {
				for i := range disks.Items {
					disks.Items[i].Status.AttachedToVirtualMachines = nil
				}
			}
		}
		return nil
	}}
	controller, _ := attachmentTestController(t, funcs, vm, disk, attachment)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := controller.ControllerUnpublishVolume(ctx, &csi.ControllerUnpublishVolumeRequest{VolumeId: testDisk, NodeId: testNode})
	if err != nil {
		t.Fatal(err)
	}
	if attachmentLists < 3 || diskLists < 2 {
		t.Fatalf("returned before hot-unplug: attachment polls=%d disk polls=%d", attachmentLists, diskLists)
	}
}

func TestGetDevicePathReportsVMLookupErrors(t *testing.T) {
	vm, disk, _ := attachmentTestObjects(v1alpha2.BlockDeviceAttachmentPhaseAttached)
	duplicate := vm.DeepCopy()
	duplicate.Name += "-duplicate"
	for _, tc := range []struct {
		name      string
		vms       []ctrlclient.Object
		lookupErr error
		code      codes.Code
		message   string
	}{
		{name: "missing hostname", code: codes.FailedPrecondition, message: "no VM"},
		{name: "duplicate hostname", vms: []ctrlclient.Object{vm, duplicate}, code: codes.FailedPrecondition, message: "multiple VMs"},
		{name: "API unavailable", lookupErr: k8serrors.NewServiceUnavailable("test outage"), code: codes.Unavailable, message: "test outage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			funcs := interceptor.Funcs{List: func(ctx context.Context, c ctrlclient.WithWatch, list ctrlclient.ObjectList, opts ...ctrlclient.ListOption) error {
				if _, ok := list.(*v1alpha2.VirtualMachineList); ok && tc.lookupErr != nil {
					return tc.lookupErr
				}
				return c.List(ctx, list, opts...)
			}}
			controller, _ := attachmentTestController(t, funcs, append([]ctrlclient.Object{disk}, tc.vms...)...)
			node := NewNode(testNode, controller.dvpCloudAPI)
			_, err := node.getDevicePath(context.Background(), testDisk)
			if status.Code(err) != tc.code || !strings.Contains(status.Convert(err).Message(), tc.message) {
				t.Fatalf("got %v, want %s containing %q", err, tc.code, tc.message)
			}
		})
	}
}
