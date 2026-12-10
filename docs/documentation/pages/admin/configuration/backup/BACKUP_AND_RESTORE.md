---
title: Backup and restore
permalink: en/admin/configuration/backup/backup-and-restore.html
description: "Setting up backup and recovery in the Deckhouse Platform. Manual cluster recovery, disaster recovery. Data protection strategies."
---

## Manual cluster restore

### Restoring a cluster with a single control plane node

To properly restore the cluster, follow these steps on the [master node](../../../glossary.html#master-node):

1. Prepare the `etcdutl` utility. Locate and copy the executable on the node:

   ```shell
   ETCD_PID=$(crictl inspect $(crictl ps --name etcd -q | head -1) | jq .info.pid)
   cp /proc/${ETCD_PID}/root/usr/bin/etcdutl /usr/local/bin/etcdutl
   chmod +x /usr/local/bin/etcdutl
   ```

   Check the version of `etcdutl`:

   ```shell
   etcdutl version
   ```

   Make sure the output of `etcdutl version` is displayed without errors.

   If `etcdutl` is not found, download the binary from [the official etcd repository](https://github.com/etcd-io/etcd/releases), choosing a version that matches your cluster's etcd version:

   ```shell
   wget "https://github.com/etcd-io/etcd/releases/download/v3.6.1/etcd-v3.6.1-linux-amd64.tar.gz"
   tar -xzvf etcd-v3.6.1-linux-amd64.tar.gz && mv etcd-v3.6.1-linux-amd64/etcdutl /usr/local/bin/etcdutl
   ```

1. Check the etcd version in the cluster (if the Kubernetes API is accessible):

   ```shell
   d8 k -n kube-system exec -ti etcd-$(hostname) -- etcdutl version
   ```

   If the command executes successfully, it will display the current etcd version.

1. Stop etcd. Move the etcd manifest to prevent kubelet from launching the etcd pod:

   ```shell
   mv /etc/kubernetes/manifests/etcd.yaml ~/etcd.yaml
   ```

1. Make sure the etcd pod is stopped:

   ```shell
   crictl ps | grep etcd
   ```

   If the command returns nothing, the etcd pod has been successfully stopped.

1. Backup current etcd data. Create a backup copy of the `member` directory:

   ```shell
   cp -r /var/lib/etcd/member/ /var/lib/deckhouse-etcd-backup
   ```

   This backup will allow you to roll back in case of issues.

1. Place the etcd snapshot file. Copy or move the [`etcd-backup.snapshot`](#creating-backups-with-deckhouse-cli) file to the current user's (root) home directory:

   ```shell
   cp /path/to/backup/etcd-backup.snapshot ~/etcd-backup.snapshot
   ```

   Ensure the file is readable:

   ```shell
   ls -la ~/etcd-backup.snapshot
   ```

1. Clean the etcd directory. Remove old data to prepare for restore:

   ```shell
   rm -rf /var/lib/etcd
   ```

   Verify that `/var/lib/etcd` is now empty or does not exist:

   ```shell
   ls -la /var/lib/etcd
   ```

1. Restore the etcd database from the snapshot using `etcdutl`:

   ```shell
   ETCDCTL_API=3 etcdutl snapshot restore ~/etcd-backup.snapshot  --data-dir=/var/lib/etcd
   ```

   After the command completes, check that files have appeared in `/var/lib/etcd/`, reflecting the restored state.

1. Start etcd. Move the manifest back so that kubelet relaunches the etcd pod:

   ```shell
   mv ~/etcd.yaml /etc/kubernetes/manifests/etcd.yaml
   ```

1. Wait for the pod to be created and reach `Running` state. Make sure it is up and running:

   ```shell
   crictl ps --label io.kubernetes.pod.name=etcd-$HOSTNAME
   ```

   Pod startup may take some time. Once etcd is running, the cluster will be restored from the snapshot.

   Output example:

   <!-- markdownlint-disable MD031 -->
   ```console
   CONTAINER        IMAGE            CREATED              STATE     NAME      ATTEMPT     POD ID          POD
   4b11d6ea0338f    16d0a07aa1e26    About a minute ago   Running   etcd      0           ee3c8c7d7bba6   etcd-gs-test
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Restart the master node.

### Restoring a multi-master cluster

To properly restore a [multi-master cluster](../../../glossary.html#multi-master), follow these steps:

1. Enable High Availability (HA) mode. This is necessary to preserve at least one Prometheus replica and its PVC, since HA is disabled by default in [single-master clusters](../../../glossary.html#single-master).

1. Enable maintenance mode on the remaining master node to prevent `control-plane-manager` from creating new operations on it during the restore procedure (CPM will continue to remove components from the nodes being detached):

   ```shell
   d8 k label cpn <REMAINING_MASTER_NAME> control-plane-manager.deckhouse.io/maintenance=""
   ```

1. Switch the cluster to single master mode:

   - In a [cloud cluster](../../../glossary.html#cloud-cluster), follow the [instructions](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#common-scaling-scenarios).
   - In a [static cluster](../../../glossary.html#static-cluster), remove any unnecessary master nodes from the `control-plane` role by following the [instructions](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#removing-the-master-role-from-a-node-without-deleting-the-node-itself) and then remove them from the cluster.
   - In a static cluster with the configured [HA mode](../../../glossary.html#ha-mode) based on two master nodes and an [arbiter node](../../../glossary.html#arbiter-node), remove the arbiter node and additional master nodes.
   - In a cloud cluster with the configured HA mode based on two master nodes and an arbiter node, use the [instructions](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#reducing-the-number-of-master-nodes-in-a-cloud-cluster) to remove the additional master nodes and the arbiter node.

1. Restore etcd from the backup on the only remaining master node. Follow the [instructions](#restoring-a-cluster-with-a-single-control-plane-node) for restoring a cluster with a single control-plane node.

1. Make sure the maintenance mode label is removed from the remaining master node (after restoring from the backup it is usually already gone, but it is better to verify explicitly):

   ```shell
   d8 k label cpn <REMAINING_MASTER_NAME> control-plane-manager.deckhouse.io/maintenance-
   ```

1. Once etcd is restored, remove the records of the previously deleted master nodes from the cluster using the following command (replace with the actual node name):

   ```shell
   d8 k delete node <MASTER_NODE_NAME>
   ```

   > **Warning.** If the `d8 k` or `kubectl` commands are unavailable on the node, check the `/etc/kubernetes/kubernetes-api-proxy/upstreams.json` configuration file. It should only specify your current API server. If the configuration contains lines with IP addresses of old master nodes, remove them. Edit the configuration in a similar way on all other nodes.

1. Reboot the master node. Ensure that the other nodes transition to the `Ready` state.

1. Wait for Deckhouse to process all tasks in the queue:

   ```shell
   d8 system queue main
   ```

1. Switch the cluster back to multi-master mode. For cloud clusters, follow the [instructions](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#common-scaling-scenarios).

Once you go through these steps, the cluster will be successfully restored in the multi-master configuration.

## Restoring individual objects

### Restoring Kubernetes objects from an etcd backup

To restore individual cluster objects (e.g., specific Deployments, Secrets, or ConfigMaps) from an etcd snapshot, follow these steps:

1. Launch a temporary etcd instance. Create a separate etcd instance that runs independently from the main cluster.
1. Load data from [backup copy](#backing-up-etcd) into temporary etcd instance. Use the existing etcd snapshot file to populate the temporary instance with the necessary data.
1. Unload the manifests of the necessary objects in YAML format.
1. Restore cluster objects from uploaded YAML files.

#### Example of steps to restore objects from an etcd backup

In the example below, `etcd-backup.snapshot` is a [etcd shapshot](#backing-up-etcd), `infra-production` is the namespace in which objects need to be restored.

- To decode objects from `etcd` you would need [auger](https://github.com/etcd-io/auger/tree/main). It can be built from source on any machine that has Docker installed (it cannot be done on cluster nodes).

  ```shell
  git clone -b v1.0.1 --depth 1 https://github.com/etcd-io/auger
  cd auger
  make release
  build/auger -h
  ```
  
- Resulting executable `build/auger`, and also the `snapshot` from the backup copy of etcd must be uploaded on master-node, on which following actions would be performed.

- If the cluster ran in Deckhouse Platform Core or Ultimate, some object values in etcd may be compressed with the zstd algorithm (such a value starts with `k8s:cmp:zstd:v1:`). To decode them, the `zstd` utility is also required on the master node.

- This method does not work for encrypted values in the Secret objects with the [`apiserver.encryptionEnabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-encryptionenabled) parameter of the `control-plane-manager` module enabled.

Following actions are performed on a [master node](../../../glossary.html#master-node), to which `etcd snapshot` file and `auger` tool were copied:

1. Set the correct access permissions for the backup file:

   ```shell
   chmod 644 etcd-backup.snapshot
   ```

1. Set full path for snapshot file and for the tool into environmental variables:

   ```shell
   SNAPSHOT=/root/etcd-restore/etcd-backup.snapshot
   AUGER_BIN=/root/auger 
   chmod +x $AUGER_BIN
   ```

1. Run a Pod with temporary instance of `etcd`.
   - Create Pod manifest. It should schedule on current master node by `$HOSTNAME` variable, and mounts snapshot file by `$SNAPSHOT` variable, which it then restores in temporary `etcd` instance:

     ```shell
     cat <<EOF >etcd.pod.yaml 
     apiVersion: v1
     kind: Pod
     metadata:
       name: etcdrestore
       namespace: default
     spec:
       nodeName: $HOSTNAME
       tolerations:
       - operator: Exists
       initContainers:
       - command:
         - etcdutl
         - snapshot
         - restore
         - "/tmp/etcd-snapshot"
         - --data-dir=/default.etcd
         image: $(kubectl -n kube-system get pod -l component=etcd -o jsonpath="{.items[*].spec.containers[*].image}" | cut -f 1 -d ' ')
         imagePullPolicy: IfNotPresent
         name: etcd-snapshot-restore
         # Uncomment the fragment below to set limits for the container if the node does not have enough resources to run it.
         # resources:
         #   requests:
         #     ephemeral-storage: "200Mi"
         #   limits:
         #     ephemeral-storage: "500Mi"
         volumeMounts:
         - name: etcddir
           mountPath: /default.etcd
         - name: etcd-snapshot
           mountPath: /tmp/etcd-snapshot
           readOnly: true
       containers:
       - command:
         - etcd
         image: $(kubectl -n kube-system get pod -l component=etcd -o jsonpath="{.items[*].spec.containers[*].image}" | cut -f 1 -d ' ')
         imagePullPolicy: IfNotPresent
         name: etcd-temp
         volumeMounts:
         - name: etcddir
           mountPath: /default.etcd
       volumes:
       - name: etcddir
         emptyDir: {}
         # Use the snippet below instead of emptyDir: {} to set limits for the container if the node's resources are insufficient to run it.
         # emptyDir:
         #  sizeLimit: 500Mi
       - name: etcd-snapshot
         hostPath:
           path: $SNAPSHOT
           type: File
     EOF
     ```

   - Create Pod from the resulting manifest:

     ```shell
     d8 k create -f etcd.pod.yaml
     ```

1. Set environment variables. In this example:

   - `infra-production` — namespace which we will search resources in.

   - `/root/etcd-restore/output` — path for outputting recovered resource manifests.

   - `/root/auger` — path to `auger` executable.

     ```shell
     FILTER=infra-production
     BACKUP_OUTPUT_DIR=/root/etcd-restore/output
     mkdir -p $BACKUP_OUTPUT_DIR && cd $BACKUP_OUTPUT_DIR
     ```

1. Commands below will filter needed resources by `$FILTER` and output them into `$BACKUP_OUTPUT_DIR` directory:

   ```shell
   RAW_VALUE=$(mktemp)
   files=($(kubectl -n default exec etcdrestore -c etcd-temp -- etcdctl --endpoints=localhost:2379 get / --prefix --keys-only | grep "$FILTER"))
   for file in "${files[@]}"
   do
     FILENAME=$(echo "$file" | sed -e "s#/registry/##g;s#/#_#g")
     kubectl -n default exec etcdrestore -c etcd-temp -- etcdctl --endpoints=localhost:2379 get "$file" --print-value-only > "$RAW_VALUE"
     if [ "$(head -c 16 "$RAW_VALUE" | tr -d '\0')" = "k8s:cmp:zstd:v1:" ]; then
       tail -c +17 "$RAW_VALUE" | head -c -1 | zstd -d | $AUGER_BIN decode > "$BACKUP_OUTPUT_DIR/$FILENAME.yaml"
     else
       $AUGER_BIN decode < "$RAW_VALUE" > "$BACKUP_OUTPUT_DIR/$FILENAME.yaml"
     fi
     echo "$BACKUP_OUTPUT_DIR/$FILENAME.yaml"
   done
   rm -f "$RAW_VALUE"
   ```

1. [Restore objects](#restoring-cluster-objects-from-exported-yaml-files) from exported YAML files.

1. Delete the Pod with a temporary instance of etcd:

   ```bash
   d8 k -n default delete pod etcdrestore
   ```

### Restoring cluster objects from exported YAML files

To restore objects from exported YAML files, follow these steps:

1. Prepare the YAML files for restoration. Before applying them to the cluster, remove technical fields that may be outdated or interfere with the recovery process:

   - `creationTimestamp`
   - `UID`
   - `status`

   You can edit these fields manually or use YAML/JSON processing tools such as `yq` or `jq`.

1. Create the objects in the cluster. To restore individual resources, run:

   ```shell
   d8 k create -f <PATH_TO_FILE>.json
   ```

   You can specify either a single file or a directory path.

1. To restore multiple objects at once, use the `find` command:

   ```shell
   find $BACKUP_OUTPUT_DIR -type f -name "*.yaml" -exec d8 k create -f {} \;
   ```

   This will locate all `.yaml` files within the specified `$BACKUP_OUTPUT_DIR` and apply them sequentially using `d8 k create`.

After completing these steps, the selected objects will be recreated in the cluster based on the definitions in the YAML files.

### Restoring the licensing cluster key

Deckhouse Platform licensing keeps the cluster key and the registration counter in two objects:

- Secret `d8-system/cluster-key` holds the cluster key.
- ConfigMap `d8-system/license-registration` holds the counter of cluster data files. The customer portal accepts a cluster data file only if its number is greater than the numbers of the files uploaded before.

A [license key](../../../glossary.html#license-key) is issued for the cluster UUID, the one in the ConfigMap `kube-system/d8-cluster-uuid`, and can also be bound to the cluster key.

If the cluster has these objects, include both of them in its backups. An [etcd backup](#backing-up-etcd) contains them. To save them separately, run:

```shell
d8 k -n d8-system get configmap license-registration -o yaml > license-registration.yaml
d8 k -n d8-system get secret cluster-key -o yaml > cluster-key.yaml
```

Store `cluster-key.yaml` as securely as the other secrets of the cluster.

If the cluster key is damaged, or Deckhouse Platform has created a new one because the Secret was lost or the cluster was rebuilt from a backup, the license keys bound to the old cluster key stop applying. If the cluster still has the UUID the license keys were issued for, restore the cluster key from a backup. A cluster with another UUID needs license keys of its own whatever its cluster key: get them in the customer portal.

Only Deckhouse Platform and `system:sudouser` may change the two objects, so a backup tool cannot restore them on behalf of its own account. Restore them manually:

1. Take the manifests of both objects from the same backup, the most recent one, and prepare them as described in [Restoring cluster objects from exported YAML files](#restoring-cluster-objects-from-exported-yaml-files). Also remove the `resourceVersion` and `managedFields` fields.
1. Apply the manifests on behalf of `system:sudouser`. The command replaces the objects that Deckhouse Platform has created in their place:

   ```shell
   d8 k --as=system:sudouser apply --server-side --force-conflicts -f license-registration.yaml -f cluster-key.yaml
   ```

Deckhouse Platform picks up the restored key within an hour. After that, the license keys issued for the cluster apply again: both the ones restored from the backup and the ones uploaded again in the [Deckhouse web UI](../../../glossary.html#web-ui) section "Licensing". To list the records that are still rejected as issued for another cluster key, run:

```shell
d8 k get clusterlicenses -o jsonpath='{range .items[*]}{range .status.records[?(@.reason=="ClusterKeyMismatch")]}{.id}: {.message}{"\n"}{end}{range .status.records[?(@.reason=="ClusterKeyMissing")]}{.id}: {.message}{"\n"}{end}{end}'
```

Once the key is picked up, the output is empty. A record rejected with the reason `ClusterMismatch` was issued for another cluster UUID, and restoring the key does not change it.

### Restoring control plane component manifests from a control-plane-manager backup

Before applying any change to a control plane component (`etcd`, `kube-apiserver`, `kube-controller-manager`, or `kube-scheduler`), the `control-plane-manager` module automatically backs up the files it is about to overwrite on that node. Backups are stored per component and per operation in:

```text
/etc/kubernetes/deckhouse/backup/<Component>/<operation-name>/
```

The `control-plane-manager` module keeps the 7 most recent operations per component. Older backups are removed automatically. The contents of a backup directory depend on the component. For example, for `kube-apiserver`, its [static pod](../../../glossary.html#static-pod) manifest, TLS certificates, and the `admin.conf` file are saved:

```text
/etc/kubernetes/deckhouse/backup/KubeAPIServer/kubeapiserver-ef53e5-n2snk/
├── manifests/kube-apiserver.yaml
├── pki/apiserver.crt
├── pki/apiserver.key
└── admin.conf
```

Next to the backup in the `/etc/kubernetes/deckhouse/diffs/<component>/<operation-name>/` directory, the module keeps a unified diff file containing the differences of the changes made. For example:

```text
/etc/kubernetes/deckhouse/diffs/KubeAPIServer/kubeapiserver-ef53e5-n2snk/
├── manifests/kube-apiserver.yaml.diff
└── extra-files/...
```

You can use these backups to revert a control plane component to its previous state — for example, after a change applied by `control-plane-manager` (such as one triggered by editing a ModuleConfig) broke the component.

To restore a control plane component file from a `control-plane-manager` backup, do the following:

1. On the target master node, list the available backups for the component and pick the operation to restore from:

   ```shell
   ls -lt /etc/kubernetes/deckhouse/backup/<COMPONENT>/
   ```

   Optionally, inspect the corresponding diff file to see what changed in that operation:

   ```shell
   cat /etc/kubernetes/deckhouse/diffs/<COMPONENT>/<OPERATION_NAME>/manifests/*.diff
   ```

1. Enable maintenance mode on the node's [ControlPlaneNode](/modules/control-plane-manager/cr.html#controlplanenode) resource. This prevents `control-plane-manager` from starting new operations on the node while you are restoring files manually. An operation already in progress is not affected.

   ```shell
   d8 k label cpn <NODE_NAME> control-plane-manager.deckhouse.io/maintenance=""
   ```

1. Copy the required file(s) from the backup directory back to their original location, preserving their relative path under `/etc/kubernetes`. For example, to restore the `kube-apiserver` manifest:

   ```shell
   cp /etc/kubernetes/deckhouse/backup/KubeAPIServer/<OPERATION_NAME>/manifests/kube-apiserver.yaml /etc/kubernetes/manifests/kube-apiserver.yaml
   ```

   Restoring a static pod manifest is enough to trigger kubelet to restart the pod automatically, and no manual restart is required.

1. If you restored certificates, keys, `admin.conf`, and similar files under `pki/` but didn't change the manifest itself, restart the corresponding component's pod manually. Kubelet only tracks changes in the manifest file and doesn't restart the container when mounted files are changed.

   Deleting the pod is enough for kubelet to recreate it from the unchanged static manifest:

   ```shell
   d8 k -n kube-system delete po <COMPONENT_POD_NAME>
   ```

   Here `<COMPONENT_POD_NAME>` is the static pod's name, for example, `kube-apiserver-<NODE_NAME>`.

   If the API server itself is unreachable (for example, if you are restoring a certificate of a single control plane node, making the API server unreachable), restart the container directly on the node instead:

   ```shell
   crictl stopp $(crictl pods --name=<COMPONENT_NAME> -q)
   ```

1. Make sure the component came back up healthy:

   ```shell
   d8 k -n kube-system wait pod \
     --timeout=10m \
     --for=condition=ContainersReady \
     -l app=d8-control-plane-manager \
     --field-selector spec.nodeName=<NODE_NAME>
   ```

1. Disable maintenance mode:

   ```shell
   d8 k label cpn <NODE_NAME> control-plane-manager.deckhouse.io/maintenance-
   ```

{% alert level="warning" %}
Restoring files from a backup only reverts their on-disk state. If the change you're reverting is still requested by the current cluster configuration (for example, set in a ModuleConfig), `control-plane-manager` will detect the drift and create a new operation to reapply it as soon as maintenance mode is disabled. If you want to keep the restored state, modify the initial cluster configuration first.
{% endalert %}

## Restoring objects after changing the master node IP address

{% alert level="warning" %}
This section describes a scenario where only the IP address of the [master node](../../../glossary.html#master-node) has changed, and all other objects in the etcd backup (such as CA certificates) remain valid. It assumes the restoration is performed in a single-master-node cluster.
{% endalert %}

To restore etcd objects after changing the master node's IP address, follow these steps:

1. Restore etcd from the backup. Use the standard etcd restore procedure with a snapshot. Make sure not to change any parameters during restoration other than the etcd data itself.

1. Update the IP address in static configuration files:

   - Check the Kubernetes component manifest files located in `/etc/kubernetes/manifests/`.
   - Review kubelet's system configuration files (typically found in `/etc/systemd/system/kubelet.service.d/` or similar directories).
   - Update the IP address in any other configurations that reference the old address, if necessary.

1. Back up the current certificates:

   ```shell
   cp -r /etc/kubernetes/pki ./pki-backup
   ```

1. Renew control-plane certificates with the new IP address added to SANs:

   ```shell
   d8 tools pki certs renew all --san <NEW_IP>
   ```

1. Restart all services so that components load the updated certificates and configurations.

1. Wait for kubelet to regenerate its own certificate.

These actions can be performed either [automatically](#automated-object-extraction-when-changing-ip-address) using a script, or [manually](#manual-object-restore-after-changing-the-ip-address) by running the required commands step-by-step.

### Automated object extraction when changing IP address

To simplify cluster recovery after the master node's IP address changes, use the script provided below. Before running the script:

1. Specify the correct paths and IP addresses:
   - `ETCD_SNAPSHOT_PATH`: The path to the etcd snapshot backup.
   - `OLD_IP`: The old master node IP address used when the backup was created.
   - `NEW_IP`: The new IP address of the master node.

1. [Download](#restoring-a-cluster-with-a-single-control-plane-node) `etcdutl` if it is not installed.

1. After running the script, wait for the kubelet to regenerate its certificate with the new IP address. You can verify this in the `/var/lib/kubelet/pki/` directory, where a new certificate should appear.

{% offtopic title="Object extraction script" %}

```shell
ETCD_SNAPSHOT_PATH="./etcd-backup.snapshot" # Path to the etcd snapshot.
OLD_IP=10.242.32.34                         # Old master node IP address.
NEW_IP=10.242.32.21                         # New master node IP address.
NODE_NAME=master-0                          # Must match --name in the etcd static pod manifest.

mv /etc/kubernetes/manifests/etcd.yaml ~/etcd.yaml
mkdir ./etcd_old
mv /var/lib/etcd ./etcd_old
ETCD_PID=$(crictl inspect $(crictl ps --name etcd -q | head -1) | jq .info.pid)
ETCDUTL_PATH=/proc/${ETCD_PID}/root/usr/bin/etcdutl

$ETCDUTL_PATH snapshot restore "$ETCD_SNAPSHOT_PATH" \
  --data-dir=/var/lib/etcd \
  --name="$NODE_NAME" \
  --initial-advertise-peer-urls="https://$NEW_IP:2380" \
  --initial-cluster="$NODE_NAME=https://$NEW_IP:2380"

find /etc/kubernetes/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
find /etc/systemd/system/kubelet.service.d -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
find /var/lib/bashible/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
sed -i "s/$OLD_IP/$NEW_IP/g" ~/etcd.yaml

cp -r /etc/kubernetes/pki ./pki-backup

d8 tools pki certs renew all --san $NEW_IP

mv ~/etcd.yaml /etc/kubernetes/manifests/etcd.yaml

crictl ps --name 'kube-apiserver' -o json | jq -r '.containers[0].id' | xargs crictl stop
crictl ps --name 'kubernetes-api-proxy' -o json | jq -r '.containers[0].id' | xargs crictl stop
crictl ps --name 'etcd' -o json | jq -r '.containers[].id' | xargs crictl stop

systemctl daemon-reload
systemctl restart kubelet.service
```

{% endofftopic %}

### Manual object restore after changing the IP address

If you prefer to manually make changes during cluster recovery after the master node’s IP address has changed, follow these steps:

1. Restore etcd from the backup:

   - Move the etcd manifest so that kubelet stops the corresponding pod:

     ```shell
     mv /etc/kubernetes/manifests/etcd.yaml ~/etcd.yaml
     ```

   - Create a directory to temporarily store the previous etcd data:

     ```shell
     mkdir ./etcd_old
     mv /var/lib/etcd ./etcd_old
     ```

   - Find or download the `etcdutl` utility if it’s not available, and perform the snapshot restore:

     ```shell
     ETCD_SNAPSHOT_PATH="./etcd-backup.snapshot" # Path to the etcd snapshot.
     NEW_IP=10.242.32.21                         # New master node IP address.
     NODE_NAME=master-0                          # Must match --name in the etcd static pod manifest.
     ETCD_PID=$(crictl inspect $(crictl ps --name etcd -q | head -1) | jq .info.pid)
     ETCDUTL_PATH=/proc/${ETCD_PID}/root/usr/bin/etcdutl

     $ETCDUTL_PATH snapshot restore "$ETCD_SNAPSHOT_PATH" \
       --data-dir=/var/lib/etcd \
       --name="$NODE_NAME" \
       --initial-advertise-peer-urls="https://$NEW_IP:2380" \
       --initial-cluster="$NODE_NAME=https://$NEW_IP:2380"
     ```

1. Update the IP address in static configuration files. If the old IP address is used in manifests or kubelet services, replace it with the new one:

    ```shell
    OLD_IP=10.242.32.34                         # Old master node IP address.
    NEW_IP=10.242.32.21                         # New master node IP address.

    find /etc/kubernetes/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
    find /etc/systemd/system/kubelet.service.d -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
    find /var/lib/bashible/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
    sed -i "s/$OLD_IP/$NEW_IP/g" ~/etcd.yaml
    ```

1. Back up the current certificates:

   ```shell
   cp -r /etc/kubernetes/pki ./pki-backup
   ```

1. Renew control-plane certificates with the new IP address added to SANs:

   ```shell
   d8 tools pki certs renew all --san <NEW_IP>
   ```

1. Restore the etcd manifest (so kubelet starts the etcd pod again) and restart all services so that components load the updated certificates and configurations. To immediately stop active containers, run:

    ```shell
    mv ~/etcd.yaml /etc/kubernetes/manifests/etcd.yaml

    crictl ps --name 'kube-apiserver' -o json | jq -r '.containers[0].id' | xargs crictl stop
    crictl ps --name 'kubernetes-api-proxy' -o json | jq -r '.containers[0].id' | xargs crictl stop
    crictl ps --name 'etcd' -o json | jq -r '.containers[].id' | xargs crictl stop

    systemctl daemon-reload
    systemctl restart kubelet.service
    ```

    Verify etcd is running by checking the pod list using `crictl ps | grep etcd` or reviewing the kubelet logs.

1. Wait for kubelet to regenerate its own certificate. Kubelet will automatically generate a new certificate with the updated IP address:

   - Check the `/var/lib/kubelet/pki/` directory.
   - Ensure the new certificate is present and valid.

Once these steps are completed, the cluster will be successfully restored and fully functional with the new master node IP address.

## Creating backups with Deckhouse CLI

[Deckhouse CLI](../../../glossary.html#deckhouse-cli) (`d8`) provides the `backup` command for creating backups of various cluster components:

- `etcd`: Snapshot of the Deckhouse key-value data store.
- `cluster-config`: Archive containing key configuration objects of the cluster.
- `loki`: Export of logs from the built-in Loki API.

### Backing up etcd

An etcd snapshot allows you to preserve the current state of the cluster at the key-value storage level. This is a full dump that can be used for recovery.

To create a snapshot, run the following command:

```shell
d8 backup etcd <path-to-snapshot> [flags]
```

Flags:

- `-p`, `--etcd-pod string`: Name of the etcd pod to snapshot.
- `-h`, `--help`: Show help for the etcd command.
- `--verbose`: Enable verbose output for detailed logging.

Example:

```shell
d8 backup etcd etcd-backup.snapshot
```

Example output:

```console
2025/04/22 08:38:58 Trying to snapshot etcd-sandbox-master-0
2025/04/22 08:39:01 Snapshot successfully taken from etcd-sandbox-master-0
```

#### Automatic etcd backup

Deckhouse automatically performs a daily etcd backup using a CronJob that runs inside the `d8-etcd-backup` pod in the `kube-system` namespace. The job creates a snapshot of the database, compresses it, and saves the archive locally on the node at `/var/lib/etcd/`:

```shell
etcdctl snapshot save etcd-backup.snapshot
tar -czvf etcd-backup.tar.gz etcd-backup.snapshot
mv etcd-backup.tar.gz /var/lib/etcd/etcd-backup.tar.gz
```

To configure automatic etcd backups, use the [`control-plane-manager`](/modules/control-plane-manager/) module. The required parameters are specified in its configuration:

| Parameter                  | Description                                                                 |
|---------------------------|-----------------------------------------------------------------------------|
| `etcd.backup.enabled`     | Enables daily etcd backup.                                                  |
| `etcd.backup.cronSchedule`| Cron-formatted schedule for running the backup. Local time of `kube-controller-manager` is used. |
| `etcd.backup.hostPath`    | Path on [master nodes](../../../glossary.html#master-node) where etcd backup archives will be stored.             |

Example configuration fragment:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    etcd:
      backup:
        cronSchedule: 0 14 * * *
        enabled: true
```

Backups on different master nodes run with a 15-minute offset from each other, so the archives on different nodes can contain snapshots taken at different times. If a backup job fails on a node, its archive can be even older. To restore, use the snapshot with the highest revision. To find out the revision, unpack the archive and run:

```shell
tar -xzf etcd-backup.tar.gz
etcdutl snapshot status etcd-backup.snapshot -w table
```

### Cluster configuration backup

The `d8 backup cluster-config` command creates an archive containing a set of key resources related to the cluster configuration. This is not a full backup of all objects, but a specific whitelist.

To create the backup, run the following command:

```shell
d8 backup cluster-config <path-to-backup-file>
```

Example:

```shell
d8 backup cluster-config /backup/cluster-config-2025-04-21.tar
```

The archive includes only those objects that meet the following criteria:

- CustomResource objects whose CRDs are annotated with:

  ```console
  backup.deckhouse.io/cluster-config=true
  ```

- StorageClasses with the label:

  ```console
  heritage=deckhouse
  ```

- Secrets and ConfigMaps from namespaces starting with `d8-` or `kube-`, if they are explicitly listed in the whitelist file.

- Cluster-level Roles and Bindings (ClusterRole and ClusterRoleBinding), if they are not labeled with:

  ```console
  heritage=deckhouse
  ```

> The backup includes only CR objects, but not the CRD definitions themselves. To fully restore the cluster, the corresponding CRDs must already be present (e.g., installed by Deckhouse modules).

Example whitelist content:

| Namespace           | Object     | Name                                               |
|---------------------|------------|----------------------------------------------------|
| `d8-system`         | Secret     | `d8-cluster-terraform-state`                      |
|                     |            | <span title="The string is interpreted as a regular expression and covers all secrets whose names start with d8-node-terraform-state-."><code style="color:#d63384">$regexp:^d8-node-terraform-state-(.*)$</code></span> |
|                     |            | `deckhouse-registry`                              |
|                     | ConfigMap  | `d8-deckhouse-version-info`                       |
| `kube-system`       | ConfigMap  | `d8-cluster-is-bootstraped`                       |
|                     |            | `d8-cluster-uuid`                                 |
|                     |            | `extension-apiserver-authentication`              |
|                     | Secret     | `d8-cloud-provider-discovery-data`                |
|                     |            | `d8-cluster-configuration`                        |
|                     |            | `d8-cni-configuration`                            |
|                     |            | `d8-control-plane-manager-config`                 |
|                     |            | `d8-node-manager-cloud-provider`                  |
|                     |            | `d8-pki`                                          |
|                     |            | `d8-provider-cluster-configuration`               |
|                     |            | `d8-static-cluster-configuration`                 |
|                     |            | `d8-secret-encryption-key`                        |
| `d8-cert-manager`   | Secret     | `cert-manager-letsencrypt-private-key`            |
|                     |            | `selfsigned-ca-key-pair`                          |

### Exporting logs from Loki

The `d8 backup loki` command is intended for exporting logs from the built-in Loki. This is not a full backup, but rather a diagnostic export: the resulting data cannot be restored back into Loki.

To perform the export, `d8` accesses the Loki API using the `loki` ServiceAccount in the `d8-monitoring` namespace, authenticated via a token stored in a Kubernetes secret.

The `loki` ServiceAccount is automatically created starting from Deckhouse v1.69.0. However, to use the `d8 backup loki` command, you must manually create the token secret and assign the necessary Role and RoleBinding if they are not already present.

Apply the manifests below before running `d8 backup loki` to ensure the command can properly authenticate and access the Loki API.

Example manifests:

```yaml
---
apiVersion: v1
kind: Secret
metadata:
  name: loki-api-token
  namespace: d8-monitoring
  annotations:
    kubernetes.io/service-account.name: loki
type: kubernetes.io/service-account-token
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: access-to-loki-from-d8
  namespace: d8-monitoring
rules:
  - apiGroups: ["apps"]
    resources:
      - "statefulsets/http"
    resourceNames: ["loki"]
    verbs: ["create", "get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: access-to-loki-from-d8
  namespace: d8-monitoring
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: access-to-loki-from-d8
subjects:
  - kind: ServiceAccount
    name: loki
    namespace: d8-monitoring
```

To create a log backup, run the following command:

```shell
d8 backup loki [flags]
```

Example:

```shell
d8 backup loki --days 1 > ./loki.log
```

Flags:

- `--start`, `--end`: Time range boundaries in the format "YYYY-MM-DD HH:MM:SS".
- `--days`: The time window size for log export (default is 5 days).
- `--limit`: The maximum number of log lines per request (default is 5000).

You can list all available flags using the following command:

```shell
d8 backup loki --help
```
