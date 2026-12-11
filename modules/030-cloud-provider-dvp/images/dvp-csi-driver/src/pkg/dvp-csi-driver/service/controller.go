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

// nolint:gci
package service

import (
	"context"
	"errors"
	"time"

	dvpapi "dvp-common/api"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	cloudprovider "k8s.io/cloud-provider"
	"k8s.io/klog/v2"

	"github.com/deckhouse/virtualization/api/core/v1alpha2"

	"dvp-csi-driver/pkg/utils"
)

const (
	ParameterDVPStorageClass = "dvpStorageClass"

	// publishAttachWaitTimeout keeps a single Publish below the external-attacher's RPC timeout.
	publishAttachWaitTimeout = 60 * time.Second

	// unpublishDetachWaitTimeout bounds the wait per call. The external-attacher retries longer detaches.
	unpublishDetachWaitTimeout = 15 * time.Second
)

type ControllerService struct {
	csi.UnimplementedControllerServer
	dvpCloudAPI *dvpapi.DVPCloudAPI
	clusterUUID string
}

var ControllerCaps = []csi.ControllerServiceCapability_RPC_Type{
	csi.ControllerServiceCapability_RPC_CREATE_DELETE_VOLUME,
	csi.ControllerServiceCapability_RPC_PUBLISH_UNPUBLISH_VOLUME, // attach/detach
	csi.ControllerServiceCapability_RPC_EXPAND_VOLUME,
}

func NewController(
	dvpCloudAPI *dvpapi.DVPCloudAPI,
	clusterUUID string,
) *ControllerService {
	return &ControllerService{
		dvpCloudAPI: dvpCloudAPI,
		clusterUUID: clusterUUID,
	}
}

func checkRequiredParams(params map[string]string) error {
	for _, paramName := range []string{ParameterDVPStorageClass} {
		if len(params[paramName]) == 0 {
			return status.Errorf(codes.InvalidArgument, "missing required parameter %q", paramName)
		}
	}
	return nil
}

func (c *ControllerService) CreateVolume(
	ctx context.Context,
	req *csi.CreateVolumeRequest,
) (*csi.CreateVolumeResponse, error) {
	klog.Infof("Creating disk %s", req.Name)

	if err := checkRequiredParams(req.Parameters); err != nil {
		return nil, err
	}

	dvpStorageClass := req.Parameters[ParameterDVPStorageClass]

	diskName := req.Name
	if len(diskName) == 0 {
		return nil, status.Error(codes.InvalidArgument, "required request parameter Name was not provided")
	}

	// Check access mode
	for _, cap := range req.GetVolumeCapabilities() {
		if cap.AccessMode.Mode != csi.VolumeCapability_AccessMode_SINGLE_NODE_READER_ONLY &&
			cap.AccessMode.Mode != csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER {
			return nil, status.Errorf(
				codes.InvalidArgument,
				"unsupported access mode %s, currently only RWO is supported",
				cap.AccessMode.Mode,
			)
		}
	}
	requiredSize := req.CapacityRange.GetRequiredBytes()

	if requiredSize < 0 {
		return nil, status.Error(codes.InvalidArgument, "Required Bytes cannot be negative")
	}

	// Check if a disk with the same name already exist
	disks, err := c.dvpCloudAPI.DiskService.ListDisksByName(ctx, diskName)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "error from parent DVP cluster while finding disk %s by name: %v", diskName, err)
	}
	if len(disks.Items) > 1 {
		return nil, status.Errorf(
			codes.FailedPrecondition,
			"found more than one disk with the name %s, please contact the DVP admin to check the name duplication",
			diskName,
		)
	}

	result := &csi.CreateVolumeResponse{
		Volume: &csi.Volume{},
	}

	if len(disks.Items) == 1 {
		disk := disks.Items[0]

		if disk.Status.Phase == v1alpha2.DiskReady || disk.Status.Phase == v1alpha2.DiskWaitForFirstConsumer {
			diskCapacity, err := utils.ConvertStringQuantityToInt64(disk.Status.Capacity)
			if err != nil || diskCapacity <= 0 {
				// WFFC disks may not have Status.Capacity populated yet;
				// fall back to Spec.PersistentVolumeClaim.Size so the size-mismatch check below stays honest.
				if size := disk.Spec.PersistentVolumeClaim.Size; size != nil {
					diskCapacity = size.Value()
				}
			}
			if requiredSize > 0 && diskCapacity > 0 && requiredSize > diskCapacity {
				return nil, status.Errorf(
					codes.AlreadyExists,
					"disk %q already exists with capacity %d bytes, which is smaller than requested %d bytes",
					disk.Name, diskCapacity, requiredSize,
				)
			}
			result.Volume.VolumeId = disk.Name
			result.Volume.CapacityBytes = diskCapacity
			return result, nil
		}

		if requiredSize <= 0 {
			return nil, status.Errorf(
				codes.Internal,
				"disk %q exists but is not ready yet (phase=%s) and requested size is %d",
				disk.Name, disk.Status.Phase, requiredSize,
			)
		}

		actualCapacity, err := c.waitDiskReadyAndGetCapacity(ctx, disk.Name, requiredSize)
		if err != nil {
			return nil, err
		}
		result.Volume.VolumeId = disk.Name
		result.Volume.CapacityBytes = actualCapacity
		return result, nil
	}

	disk, err := c.dvpCloudAPI.DiskService.CreateDisk(
		ctx,
		c.clusterUUID,
		"",
		diskName,
		requiredSize,
		dvpStorageClass,
		nil,
	)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "error from parent DVP cluster while creating disk %s: %v", diskName, err)
	}

	actualCapacity, err := c.waitDiskReadyAndGetCapacity(ctx, disk.Name, requiredSize)
	if err != nil {
		return nil, err
	}

	result.Volume.VolumeId = disk.Name
	result.Volume.CapacityBytes = actualCapacity
	return result, nil
}

func (c *ControllerService) waitDiskReadyAndGetCapacity(ctx context.Context, diskName string, fallbackSize int64) (int64, error) {
	if err := c.dvpCloudAPI.DiskService.WaitDiskCreation(ctx, diskName); err != nil {
		if errors.Is(err, dvpapi.ErrQuotaExceeded) {
			return 0, status.Errorf(codes.ResourceExhausted, "disk %s failed to provision in parent DVP cluster: %v", diskName, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, status.Errorf(codes.DeadlineExceeded, "disk %s provisioning timed out in parent DVP cluster: %v", diskName, err)
		}
		if errors.Is(err, context.Canceled) {
			return 0, status.Errorf(codes.Aborted, "disk %s provisioning canceled in parent DVP cluster: %v", diskName, err)
		}
		return 0, status.Errorf(codes.Internal, "disk %s failed to provision in parent DVP cluster: %v", diskName, err)
	}

	readyDisk, err := c.dvpCloudAPI.DiskService.GetDiskByName(ctx, diskName)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "error fetching disk %s after provisioning: %v", diskName, err)
	}

	capacity, err := utils.ConvertStringQuantityToInt64(readyDisk.Status.Capacity)
	if err != nil || capacity <= 0 {
		return fallbackSize, nil
	}
	return capacity, nil
}

func (c *ControllerService) DeleteVolume(
	ctx context.Context,
	req *csi.DeleteVolumeRequest,
) (*csi.DeleteVolumeResponse, error) {
	diskName := req.VolumeId
	klog.Infof("Removing disk %v", diskName)

	_, err := c.dvpCloudAPI.DiskService.GetDiskByName(ctx, diskName)
	if err != nil {
		if errors.Is(err, dvpapi.ErrNotFound) || errors.Is(err, cloudprovider.DiskNotFound) {
			return &csi.DeleteVolumeResponse{}, nil
		}
		return nil, status.Errorf(codes.Internal, "error from parent DVP cluster while finding disk %v by id: %v", diskName, err)
	}

	err = c.dvpCloudAPI.DiskService.RemoveDiskByName(ctx, diskName)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "error from parent DVP cluster while removing disk %v by id: %v", diskName, err)
	}

	klog.Infof("Finished removing disk %v", diskName)
	return &csi.DeleteVolumeResponse{}, nil
}

func (c *ControllerService) ControllerPublishVolume(
	ctx context.Context, req *csi.ControllerPublishVolumeRequest,
) (*csi.ControllerPublishVolumeResponse, error) {
	if len(req.VolumeId) == 0 {
		return nil, status.Error(codes.InvalidArgument, "required request parameter VolumeId wasn't set")
	}
	if len(req.NodeId) == 0 {
		return nil, status.Error(codes.InvalidArgument, "required request parameter NodeId wasn't set")
	}

	diskName := req.VolumeId
	vmHostname := req.NodeId

	vm, err := c.dvpCloudAPI.ComputeService.GetVMByHostname(ctx, vmHostname)
	if err != nil {
		if errors.Is(err, dvpapi.ErrNotFound) || errors.Is(err, cloudprovider.InstanceNotFound) {
			klog.Infof("VM %v not found in parent DVP cluster, cannot publish disk %v", vmHostname, diskName)
			return nil, status.Error(codes.NotFound, "VM not found in parent DVP cluster")
		}
		return nil, status.Errorf(codes.Internal, "error from parent DVP cluster while finding VM %v: %v", vmHostname, err)
	}

	vmbda, err := c.dvpCloudAPI.ComputeService.GetVMBDA(ctx, diskName, vmHostname)
	if err != nil && !errors.Is(err, dvpapi.ErrNotFound) {
		return nil, status.Errorf(codes.Internal, "Publish: failed to get attachment for disk=%s vm=%s: %v", diskName, vmHostname, err)
	}
	if vmbda != nil {
		if vmbda.DeletionTimestamp != nil || vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseTerminating {
			return nil, status.Errorf(codes.Unavailable, "Publish: disk=%s vm=%s attachment is detaching", diskName, vmHostname)
		}
		if vmbda.Status.Phase == v1alpha2.BlockDeviceAttachmentPhaseFailed {
			err := c.dvpCloudAPI.ComputeService.DeleteVMBDAIfUnchanged(ctx, vmbda)
			if k8serrors.IsConflict(err) {
				return nil, status.Errorf(codes.Unavailable, "Publish: failed attachment changed for disk=%s vm=%s", diskName, vmHostname)
			}
			if err != nil {
				return nil, status.Errorf(codes.Internal, "Publish: cannot remove failed attachment for disk=%s vm=%s: %v", diskName, vmHostname, err)
			}
			return nil, status.Errorf(codes.Unavailable, "Publish: failed attachment for disk=%s vm=%s is being removed", diskName, vmHostname)
		}
	}

	// Disk status can still reference this VM after the previous vmBDA disappears.
	if vmbda == nil {
		disk, err := c.dvpCloudAPI.DiskService.GetDiskByName(ctx, diskName)
		if errors.Is(err, dvpapi.ErrNotFound) || errors.Is(err, cloudprovider.DiskNotFound) {
			return nil, status.Errorf(codes.NotFound, "Publish: disk %s not found in parent DVP cluster", diskName)
		}
		if err != nil {
			return nil, status.Errorf(codes.Internal, "Publish: failed to get disk %s: %v", diskName, err)
		}
		for _, attachment := range disk.Status.AttachedToVirtualMachines {
			if attachment.Name == vm.Name {
				return nil, status.Errorf(codes.Unavailable, "Publish: disk %s is still detaching from VM %s", diskName, vm.Name)
			}
		}
	}

	waitCtx, cancel := context.WithTimeout(ctx, publishAttachWaitTimeout)
	defer cancel()
	if vmbda != nil {
		err = c.dvpCloudAPI.ComputeService.WaitDiskAttaching(waitCtx, vmbda.Name, vmbda.UID)
	} else {
		err = c.dvpCloudAPI.ComputeService.AttachDiskToVM(waitCtx, diskName, vmHostname)
	}
	if err != nil {
		code := codes.Internal
		switch {
		case errors.Is(err, dvpapi.ErrAttachmentChanged):
			code = codes.Unavailable
		case errors.Is(err, context.DeadlineExceeded):
			code = codes.DeadlineExceeded
		case errors.Is(err, context.Canceled):
			code = codes.Canceled
		}
		return nil, status.Errorf(code, "Publish: failed to attach disk=%s vm=%s: %v", diskName, vmHostname, err)
	}
	return &csi.ControllerPublishVolumeResponse{}, nil
}

func (c *ControllerService) ControllerUnpublishVolume(ctx context.Context, req *csi.ControllerUnpublishVolumeRequest) (*csi.ControllerUnpublishVolumeResponse, error) {
	if req.VolumeId == "" || req.NodeId == "" {
		return nil, status.Error(codes.InvalidArgument, "VolumeId and NodeId are required")
	}
	diskName, vmHostname := req.VolumeId, req.NodeId
	vm, err := c.dvpCloudAPI.ComputeService.GetVMByHostname(ctx, vmHostname)
	if err != nil && !errors.Is(err, dvpapi.ErrNotFound) && !errors.Is(err, cloudprovider.InstanceNotFound) {
		return nil, status.Errorf(codes.Internal, "Unpublish: failed to find VM %s: %v", vmHostname, err)
	}
	vmName := ""
	if vm != nil {
		vmName = vm.Name
	} else {
		attachment, err := c.dvpCloudAPI.ComputeService.GetVMBDA(ctx, diskName, vmHostname)
		if err != nil && !errors.Is(err, dvpapi.ErrNotFound) {
			return nil, status.Errorf(codes.Internal, "Unpublish: failed to get attachment for disk %s: %v", diskName, err)
		}
		if attachment != nil {
			vmName = attachment.Spec.VirtualMachineName
		}
	}
	// Do not gate deletion on the attachment phase: Failed must be removable too (#20145).
	if err := c.dvpCloudAPI.ComputeService.DetachDiskFromVM(ctx, diskName, vmHostname); err != nil {
		return nil, status.Errorf(codes.Internal, "Unpublish: failed to detach disk=%s vm=%s: %v", diskName, vmHostname, err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, unpublishDetachWaitTimeout)
	defer cancel()
	if err := c.dvpCloudAPI.ComputeService.WaitDiskDetaching(waitCtx, diskName, vmHostname, vmName); err != nil {
		code := codes.Internal
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = codes.Unavailable
		}
		return nil, status.Errorf(code, "Unpublish: disk=%s is still detaching from vm=%s: %v", diskName, vmHostname, err)
	}
	return &csi.ControllerUnpublishVolumeResponse{}, nil
}

func (c *ControllerService) ControllerExpandVolume(ctx context.Context, req *csi.ControllerExpandVolumeRequest) (*csi.ControllerExpandVolumeResponse, error) {
	if len(req.GetVolumeId()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "Volume ID not provided")
	}

	volumeName := req.GetVolumeId()

	capRange := req.GetCapacityRange()
	if capRange == nil {
		return nil, status.Error(codes.InvalidArgument, "Capacity range not provided")
	}
	requestedSizeBytes := capRange.GetRequiredBytes()

	if requestedSizeBytes < 0 {
		return nil, status.Error(codes.InvalidArgument, "Required Bytes cannot be negative")
	}

	newSize := utils.ConvertInt64ToStringQuantity(requestedSizeBytes)

	klog.Infof("Expanding volume %v to %v", volumeName, newSize)

	disk, err := c.dvpCloudAPI.DiskService.GetDiskByName(ctx, volumeName)
	if err != nil {
		if errors.Is(err, dvpapi.ErrNotFound) || errors.Is(err, cloudprovider.DiskNotFound) {
			return nil, status.Errorf(codes.NotFound, "disk %v wasn't found", volumeName)
		}
		return nil, status.Errorf(codes.Internal, "error from parent DVP cluster while finding disk %v: %v", volumeName, err)
	}

	diskSize, err := utils.ConvertStringQuantityToInt64(disk.Status.Capacity)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to parse disk %v capacity %q: %v", volumeName, disk.Status.Capacity, err)
	}

	if diskSize >= requestedSizeBytes {
		klog.Infof("Volume %v of size %d is larger than requested size %s, no need to extend",
			volumeName, diskSize, newSize)
		return &csi.ControllerExpandVolumeResponse{
			CapacityBytes:         diskSize,
			NodeExpansionRequired: false,
		}, nil
	}

	err = c.dvpCloudAPI.DiskService.ResizeDisk(
		ctx,
		volumeName,
		newSize,
	)
	if err != nil {
		return nil, status.Errorf(codes.ResourceExhausted, "failed to expand volume %v, error from parent DVP cluster: %v", volumeName, err)
	}
	klog.Infof("Expanded Disk %v to %v", volumeName, newSize)

	newSizeBytes, err := utils.ConvertStringQuantityToInt64(newSize)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to parse new size %q for volume %v: %v", newSize, volumeName, err)
	}

	return &csi.ControllerExpandVolumeResponse{
		CapacityBytes:         newSizeBytes,
		NodeExpansionRequired: isNodeExpansionRequired(req.GetVolumeCapability(), disk),
	}, nil
}

func isNodeExpansionRequired(
	vc *csi.VolumeCapability,
	disk *v1alpha2.VirtualDisk,
) bool {
	// If this is a raw block device, no expansion should be necessary on the node
	if vc != nil && vc.GetBlock() != nil {
		return false
	}
	// If disk is not attached to any VM then no need to expand
	if (disk != nil && len(disk.Status.AttachedToVirtualMachines) == 0) || disk == nil {
		return false
	}
	return true
}

func (c *ControllerService) ControllerGetCapabilities(context.Context, *csi.ControllerGetCapabilitiesRequest) (*csi.ControllerGetCapabilitiesResponse, error) {
	caps := make([]*csi.ControllerServiceCapability, 0, len(ControllerCaps))
	for _, capability := range ControllerCaps {
		caps = append(
			caps,
			&csi.ControllerServiceCapability{
				Type: &csi.ControllerServiceCapability_Rpc{
					Rpc: &csi.ControllerServiceCapability_RPC{
						Type: capability,
					},
				},
			},
		)
	}
	return &csi.ControllerGetCapabilitiesResponse{Capabilities: caps}, nil
}
