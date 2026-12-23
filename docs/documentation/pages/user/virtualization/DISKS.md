---
title: "Virtual machine disks"
permalink: en/user/virtualization/disks.html
description: "Virtual machine disks: how storage affects disk behavior, creating an empty disk, creating one from an image, and uploading from the command line."
search: VM disks, VirtualDisk, creating a disk, disk upload, WaitForFirstConsumer
---

A disk stores virtual machine (VM) data, including the operating system and application files. A disk is described by the [VirtualDisk](/modules/virtualization/cr.html#virtualdisk) resource, and its specification consists of two blocks:

- [`persistentVolumeClaim`](/modules/virtualization/cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim): Storage parameters, that is, the StorageClass and the size.
- [`dataSource`](/modules/virtualization/cr.html#virtualdisk-v1alpha2-spec-datasource): The data source, which can be an image, another disk, or a snapshot.

Without the `dataSource` block, an empty disk is created, and then you have to specify at least the size in `persistentVolumeClaim`. If a source is set, you can omit the `persistentVolumeClaim` block, and Deckhouse Platform takes the size from the source and picks the storage class based on it too. When no class can be picked, Deckhouse Platform uses the cluster-wide default StorageClass or the class set for disks in the [module settings](/modules/virtualization/configuration.html#parameters-virtualdisks-defaultstorageclassname).

The `PHASE` column in the `d8 k get vd` output shows the progress of disk creation; for its values, see the [`.status.phase`](/modules/virtualization/cr.html#virtualdisk-v1alpha2-status-phase) field. If a disk stays not ready for a long time, the [`.status.conditions`](/modules/virtualization/cr.html#virtualdisk-v1alpha2-status-conditions) block tells you the reason.

Until a disk reaches the `Ready` phase, you can change any field of the `.spec` block, and the creation restarts after the change. For a ready disk, only the size and the storage class remain editable, in the [`.spec.persistentVolumeClaim.size`](/modules/virtualization/cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-size) and [`.spec.persistentVolumeClaim.storageClassName`](/modules/virtualization/cr.html#virtualdisk-v1alpha2-spec-persistentvolumeclaim-storageclassname) parameters.

{% alert level="warning" %}
You can't create a disk from an ISO image.
{% endalert %}

## How storage affects a disk

Disk behavior depends on the storage behind the selected StorageClass. The differences show up in two properties.

The volume type determines the format in which Deckhouse Platform creates the disk. On file system volumes (`FileSystem`, for example NFS), the disk is created in the `qcow2` format, and on block devices (`Block`, for example iSCSI or Ceph RBD), data is written directly. Some storage types support both.

The volume binding mode determines when the disk is created:

- `Immediate`: The disk is created right away, independently of virtual machines, and you can attach it to a machine on any cluster node.

  ![VolumeBindingMode: Immediate](../../images/virtualization/vd-immediate.png)

- `WaitForFirstConsumer`: The disk is created only after it's attached to a virtual machine, and it's placed on the node where that machine starts.

  ![VolumeBindingMode: WaitForFirstConsumer](../../images/virtualization/vd-wffc.png)

Deckhouse Platform determines the remaining parameters, including the disk format, on its own from the capabilities of the selected StorageClass.

To view the available storage types, run the following command:

```shell
d8 k get storageclass
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
NAME                   PROVISIONER                           RECLAIMPOLICY   VOLUMEBINDINGMODE      ALLOWVOLUMEEXPANSION   AGE
rv-thin-r1 (default)   replicated.csi.storage.deckhouse.io   Delete          Immediate              true                   48d
rv-thin-r2             replicated.csi.storage.deckhouse.io   Delete          Immediate              true                   48d
nfs-4-1-wffc           nfs.csi.k8s.io                        Delete          WaitForFirstConsumer   true                   30d
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

In the web interface, the same list is available on the **System** tab, in **Storage** → **Storage classes**.

## Creating an empty disk

An empty disk is what you need to install an operating system on it or to store data separately from the system disk.

{% tabs vd-blank %}

{% tab "Using the CLI" %}

1. Create a [VirtualDisk](/modules/virtualization/cr.html#virtualdisk) resource with the size and the storage class:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: blank-disk
   spec:
     # Disk storage parameters.
     persistentVolumeClaim:
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
       size: 100Mi
   EOF
   ```

1. Verify that the disk is created:

   ```shell
   d8 k get vd blank-disk
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME         PHASE   CAPACITY   VIRTUALMACHINE   AGE
   blank-disk   Ready   100Mi                       1m2s
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

{% endtab %}

{% tab "Using the web interface" %}

You can skip this step and create the disk while creating the VM.

1. Go to the **[Projects](../../glossary.html#project)** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter `blank-disk` in the **Disk name** field.
1. In the **Size** field, specify the size with units, for example `100Mi`.
1. In the **Storage class** field, select a StorageClass or keep the default one.
1. Click **Create**.
1. Check the disk status on its page.

{% endtab %}

{% endtabs %}

## Creating a disk from an image

You can fill a disk with data from an image created earlier, either a project [VirtualImage](/modules/virtualization/cr.html#virtualimage) or a cluster [ClusterVirtualImage](/modules/virtualization/cr.html#clustervirtualimage).

Specifying the disk size is optional. If you don't set it, Deckhouse Platform creates the disk exactly at the unpacked size of the image, and if you do set it, the size must be no smaller than the unpacked one.

{% tabs vd-from-image %}

{% tab "Using the CLI" %}

1. Check the unpacked image size in the `UNPACKEDSIZE` column:

   ```shell
   d8 k get vi ubuntu-24-04 -o wide
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME           PHASE   CDROM   PROGRESS   STOREDSIZE   UNPACKEDSIZE   REGISTRY URL                                                                              TARGETPVC   AGE
   ubuntu-24-04   Ready   false   100%       285.9Mi      2.5Gi          dvcr.d8-virtualization.svc/vi/default/ubuntu-24-04:eac95605-7e0b-4a32-bb50-cc7284fd89d0               122m
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Create a disk with a size larger than the unpacked one:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: linux-vm-root
   spec:
     # Disk storage parameters.
     persistentVolumeClaim:
       # The size is larger than the unpacked image size.
       size: 10Gi
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
     # The source the disk is created from.
     dataSource:
       type: ObjectRef
       objectRef:
         kind: VirtualImage
         name: ubuntu-24-04
   EOF
   ```

1. Create a second disk without specifying the size:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: linux-vm-root-2
   spec:
     # Disk storage parameters.
     persistentVolumeClaim:
       # Specify the name of your StorageClass.
       storageClassName: rv-thin-r2
     # The source the disk is created from.
     dataSource:
       type: ObjectRef
       objectRef:
         kind: VirtualImage
         name: ubuntu-24-04
   EOF
   ```

1. Compare the sizes of the created disks:

   ```shell
   d8 k get vd
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME              PHASE   CAPACITY   VIRTUALMACHINE   AGE
   linux-vm-root     Ready   10Gi                        7m52s
   linux-vm-root-2   Ready   2590Mi                      7m15s
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   The first disk got the specified 10 GiB, and the second one got the unpacked image size.

{% endtab %}

{% tab "Using the web interface" %}

You can skip this step and create the disk while creating the VM.

1. Go to the **[Projects](../../glossary.html#project)** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter `linux-vm-root` in the **Disk name** field.
1. In the **Source** field, select the image you need from the drop-down list.
1. If required, specify a larger size in the **Size** field or keep the default value.
1. In the **Storage class** field, select a StorageClass or keep the default one.
1. Click **Create**.
1. Check the disk status on its page.

{% endtab %}

{% endtabs %}

## Uploading a disk from the command line

If the image file is on your computer, upload it straight into a disk. Deckhouse Platform creates a temporary upload endpoint for this and waits for the data.

{% tabs vd-upload %}

{% tab "Using the CLI" %}

1. Create a [VirtualDisk](/modules/virtualization/cr.html#virtualdisk) resource with the `Upload` source:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: virtualization.deckhouse.io/v1alpha2
   kind: VirtualDisk
   metadata:
     name: uploaded-disk
   spec:
     dataSource:
       type: Upload
   EOF
   ```

   The resource moves to the `WaitForUserUpload` phase and is ready to accept the file. Start the upload within 10 minutes, otherwise the resource moves to the `Failed` phase and you have to create it again.

1. Get the addresses that accept the file:

   ```shell
   d8 k get vd uploaded-disk -o jsonpath="{.status.imageUploadURLs}" | jq
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   {
     "external": "https://virtualization.example.com/upload/<SECRET_URL>",
     "inCluster": "http://10.222.165.239/upload"
   }
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Use the `inCluster` address if you upload the file from one of the cluster nodes, and `external` in all other cases.

1. Upload the file to the selected address:

   ```shell
   curl https://virtualization.example.com/upload/<SECRET_URL> --progress-bar -T <IMAGE_FILE> | cat
   ```

   Where `<SECRET_URL>` is the address from the previous step, and `<IMAGE_FILE>` is the path to the image file on your computer.

1. Verify that the disk has reached the `Ready` phase:

   ```shell
   d8 k get vd uploaded-disk
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME            PHASE   CAPACITY   VIRTUALMACHINE   AGE
   uploaded-disk   Ready   3Gi                         7d23h
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

{% endtab %}

{% tab "Using the web interface" %}

1. Go to the **[Projects](../../glossary.html#project)** tab and select the project you need.
1. Go to **Virtualization** → **Disks**.
1. Click **Create**.
1. In the form that opens, enter the disk name in the **Disk name** field.
1. In the **Disk** block, select **Upload** in the **Data source** field.
1. Drag the file to the highlighted area, or click it and select the file on your computer.
1. In the **Size** field, specify the disk size, and in the **Storage class** field, select a StorageClass.
1. Click **Create**.

> If the selected storage class uses the `WaitForFirstConsumer` volume binding mode, the **Upload** option isn't available. Without a consumer, the disk isn't created and there's nowhere to upload the file, so select a storage class with the `Immediate` mode or upload the data as an image.
>
> For the same reason, an empty disk created in advance with such a storage class stays in the "WAITING FOR VM" status and isn't offered in the **Disks / Images** window when attaching to a virtual machine, because only a ready disk can be selected. Create such disks right from the virtual machine form with the **Blank** or **Create from** options.

{% endtab %}

{% endtabs %}

Disk properties are convenient to review in the web interface, in **Virtualization** → **Disks**:

- The list shows the disk name, status, size, storage class in the **Class** column, the virtual machine that uses the disk in the **Used by** column, and the resource age.
- On the disk page, the **Configuration** tab shows the data source, size, storage class, and the list of VMs in the **Used in** row.
- The **Diagnostics** tab shows the PVC name, its phase, size, storage class, PV name, and age, as well as the duration of the disk creation stages in the **Diagnostics summary** block.
