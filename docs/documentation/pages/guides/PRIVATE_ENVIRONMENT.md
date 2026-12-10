---
title: Installing Deckhouse Platform in a private environment
permalink: en/guides/private-environment.html
description: A guide to installing the Deckhouse Platform in a private environment
lang: en
---

This guide describes how to deploy a Deckhouse Platform cluster in a [private environment](../glossary.html#private-environment) with no direct access to the Deckhouse Platform container image registry (`registry.deckhouse.io`) and to external deb/rpm package repositories used on nodes running [supported operating systems](../reference/supported_versions.html#linux).

## Private environment specifics

Deploying in a private environment is almost the same as deploying [on bare metal](/products/kubernetes-platform/gs/bm/step2.html).

Key specifics:

* Proxy server parameters set [in the cluster configuration](../reference/api/cr.html#clusterconfiguration-proxy) during installation are automatically propagated to the `HTTP_PROXY`, `HTTPS_PROXY`, and `NO_PROXY` environment variables for **cluster nodes and Deckhouse Platform components**.
  User applications (pods) do not receive these variables from the cluster configuration automatically. To give them Internet access via a proxy, you must set the environment variables (`HTTP_PROXY`, `HTTPS_PROXY`, and, if needed, `NO_PROXY`) explicitly in manifests. Depending on corporate policy, application access may be arranged in other ways—for example, by allowing direct egress from nodes.
* A container registry with Deckhouse Platform images is deployed separately with access from inside the perimeter, and the cluster is configured to use it with the required permissions.

Cluster nodes are usually accessed through a dedicated physical server or virtual machine called a [bastion host](../glossary.html#bastion-host). A proxy for access to external resources from the internal network is deployed according to your [network policy](../glossary.html#network-policy) and infrastructure architecture; depending on requirements, it may run on the bastion host or on a separate machine.
A private container registry should preferably run on a separate VM or server in the internal network. Colocating the registry on the bastion host is not recommended for production. An exception may be lab or simplified stand-alone setups for limited use cases.

{% alert level="info" %}
Depending on your organization’s security policies, access to external resources may be fully disabled. In that case, no proxy is used for outbound access to external networks. Required external artifacts (for example, an archive of Deckhouse Platform container images) are brought into the perimeter onto the target VM by any permitted means—for example, removable media.
{% endalert %}

Overall private environment diagram:

<img src="../images/guides/install_to_private_environment/private_environment-scheme.png" alt="Deckhouse Platform deployment diagram in a private environment">

{% alert level="info" %}
The diagram also shows an internal OS package repository. It is used to install packages on nodes when access to official repositories is not available even through a proxy.
Many private environments already run internal OS package mirrors, and installation uses them—in that case, a proxy for package traffic is not required.
A proxy server is used for other kinds of traffic:
- pulling container images from the public Deckhouse Platform registry to the bastion host
- Deckhouse Platform components and nodes calling external resources (if allowed by policy)
- optionally, pod applications accessing external services.
{% endalert %}

## Infrastructure selection

This guide describes deploying a cluster in a private environment consisting of one [master node](../glossary.html#master-node) and one [worker node](../glossary.html#worker-node).

You will need:

- a personal computer from which you run operations
- a dedicated physical server or virtual machine for the bastion host
- a dedicated physical server or virtual machine for the container registry
- optionally, a physical server or virtual machine for the proxy server
- two physical servers or two virtual machines for the cluster nodes.

Server requirements:

* **Bastion**: at least 4 CPU cores, 8 GB RAM, and 150 GB on fast storage. That much disk space is needed because the bastion host temporarily holds all Deckhouse Platform images used for installation. Images are downloaded from the public Deckhouse Platform registry to the bastion host before being pushed to the private container registry and packed into archives; these steps require substantial free space.
* **VM for the private registry**: at least 4 CPU cores, 8 GB RAM, and at least 150 GB on fast storage for Deckhouse Platform images. Plan disk capacity with a margin, using the bundle size after `d8 mirror push` as a guide.
* **Cluster nodes**: choose [resources for future cluster nodes](../requirements/#resource-requirements) based on expected workload. For example, the minimum recommended configuration is 4 CPU cores (_8 CPU cores recommended_), 8 GB RAM (_16 GB RAM recommended_), and 60 GB on fast storage (400+ IOPS) per node. If you plan to enable the [in-cluster cache](../glossary.html#in-cluster-cache) of the [`registry`](/modules/registry/) module, the master nodes also need disk space for the cache store (see ["Disk layout and size"](fs-requirements.html#registry-store-on-master-nodes)).

## Preparing a private container registry

{% alert level="warning" %}
Deckhouse Platform supports Basic and Bearer token authentication schemes for container registries (Basic is tried first; if it fails, Bearer is used).

If a reverse proxy is placed in front of the registry, it must correctly forward the Registry API v2 header `Docker-Distribution-API-Version: registry/2.0`. Otherwise the Basic check may fail, and the subsequent Bearer attempt may fail with the error `couldn't find bearer realm parameter`.
{% endalert %}

You may use any supported private container registry. Compatibility has been tested and is guaranteed for the following: [Nexus](https://github.com/sonatype/nexus-public), [Harbor](https://github.com/goharbor/harbor), [Artifactory](https://jfrog.com/artifactory/), [Docker Registry](https://docs.docker.com/registry/), and [Quay](https://quay.io/).

The instructions below cover two private container registry options — [Docker Registry](https://docs.docker.com/registry/) and [Harbor](https://goharbor.io/). Choose the matching tab.

### Installing a container registry

{% tabs registry-install %}
{% tab "Docker Registry" %}

Install Docker Registry from your distribution’s repositories. For example, on a RHEL-based OS:

```bash
dnf install registry httpd-tools
```

Create a user and password with htpasswd. For example, to create user `deckhouse` with password `<PASSWORD>`:

```bash
htpasswd -bcB /etc/registry/htpasswd deckhouse <PASSWORD>
```

Generate a self-signed certificate for the registry:

```bash
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -keyout /etc/registry/private.key -out /etc/registry/public.crt -days 3650 -nodes -subj "/C=US/ST=California/L=SanFrancisco/O=example/OU=IT/CN=registry.local" -addext "subjectAltName=DNS:registry.local"
```

Replace `registry.local` with the address that will be used for the image registry in your network.

Update the registry configuration with the certificates you created. Edit `/etc/registry/config.yml`:

```yaml
version: 0.1
log:
  fields:
    service: registry
storage:
  cache:
    blobdescriptor: inmemory
  filesystem:
    rootdirectory: /var/lib/registry
  delete:
    enabled: true
http:
  addr: :443
  tls:
    certificate: /etc/registry/public.crt
    key: /etc/registry/private.key
  headers:
    X-Content-Type-Options: [nosniff]
auth:
  htpasswd:
    realm: basic-realm
    path: /etc/registry/htpasswd
health:
  storagedriver:
    enabled: true
    interval: 10s
    threshold: 3
```

Enable the service at boot and confirm it is running:

```bash
systemctl enable --now registry.service
systemctl status registry.service
```

{% endtab %}
{% tab "Harbor" %}

Later sections of this guide use Harbor as the example. It supports policy configuration and role-based access control (RBAC), [vulnerability scanning](../glossary.html#vulnerability-scanning), and marking trusted artifacts. Harbor is a CNCF project.

Install the latest Harbor release from the project’s [GitHub releases page](https://github.com/goharbor/harbor/releases). Download the [installer](../glossary.html#installer) archive from the desired release, selecting the asset with `harbor-offline-installer` in its name.

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/download-harbor-installer.png" alt="Downloading the Harbor installer...">
</div>

Copy the download URL. For example, for `harbor-offline-installer-v2.14.1.tgz` it will look like this: `https://github.com/goharbor/harbor/releases/download/v2.14.1/harbor-offline-installer-v2.14.1.tgz`.

Connect via SSH to the **virtual machine where Harbor will run** and download the archive using any convenient method.
If that VM has no direct Internet access, download the archive on your workstation or on the [bastion host](../glossary.html#bastion-host), then copy it to the Harbor VM.

{% offtopic title="How to download the archive with wget..." %}
Run the command (use the current URL):

```bash
wget https://github.com/goharbor/harbor/releases/download/v2.14.1/harbor-offline-installer-v2.14.1.tgz
```

{% endofftopic %}

{% offtopic title="How to download the archive with curl..." %}
Run the command (use the current URL):

```bash
curl -O https://github.com/goharbor/harbor/releases/download/v2.14.1/harbor-offline-installer-v2.14.1.tgz
```

{% endofftopic %}

Extract the downloaded archive (specify the archive name):

```bash
tar -zxf ./harbor-offline-installer-v2.14.1.tgz
```

The extracted `harbor` directory contains the files required for installation.

On **the same VM**, install [Docker](https://docs.docker.com/engine/install/) and the [Docker Compose](https://docs.docker.com/compose/install/#plugin-linux-only) plugin. You will need them to configure TLS access to the registry and to run the Harbor installer.

Before deploying the registry, generate a self-signed TLS certificate.

{% alert level="info" %}
Due to access restrictions in a [private environment](../glossary.html#private-environment), it is not possible to obtain certificates from services such as Let's Encrypt, since the service will not be able to perform the validation required to issue a certificate.

There are several ways to generate certificates. This guide describes one of them. If needed, use any other suitable approach or provide an existing certificate.
{% endalert %}

Create the `certs` directory inside the `harbor` directory:

```bash
cd harbor/
mkdir certs
cd certs
```

Generate a self-signed certificate for Harbor:

```bash
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -keyout registry.local.key -out registry.local.crt -sha256 -days 3650 -nodes -subj "/C=US/ST=California/L=SanFrancisco/O=example/OU=IT/CN=registry.local" -addext "subjectAltName=DNS:registry.local"
```

Replace `registry.local` with the address that will be used for the image registry in your network.

Verify that the certificates were created successfully:

```bash
ls -la
```

{% offtopic title="Example command output..." %}

```console
$ ls -la
total 12
drwxrwxr-x 2 ubuntu ubuntu 4096 Dec  5 14:58 .
drwxrwxr-x 3 ubuntu ubuntu 4096 Dec  4 12:53 ..
-rw-rw-r-- 1 ubuntu ubuntu  909 Dec  5 14:58 registry.local.crt
-rw------- 1 ubuntu ubuntu  292 Dec  5 14:57 registry.local.key
```

{% endofftopic %}

Next, configure Docker to work with the private container registry over TLS. Create the `registry.local` directory under `/etc/docker/certs.d/`:

```bash
sudo mkdir -p /etc/docker/certs.d/registry.local
```

> The `-p` option tells `mkdir` to create parent directories if they do not exist (in this case, the `certs.d` directory).

Copy the certificate into it as the root CA (for a self-signed certificate this is the same file):

```bash
cp registry.local.crt /etc/docker/certs.d/registry.local/ca.crt
```

This certificate will be used when accessing the registry via the `registry.local` domain name.

Return to the `harbor` directory (installer root):

```bash
cd ..
```

Copy the configuration file template that comes with the installer:

```bash
cp harbor.yml.tmpl harbor.yml
```

Update the following parameters in `harbor.yml`:

* `hostname`: set to `registry.local` (the certificates were generated for this name)
* `certificate`: specify the path to the generated certificate in the `certs` directory (for example, `/home/ubuntu/harbor/certs/registry.local.crt`)
* `private_key`: specify the path to the private key (for example, `/home/ubuntu/harbor/certs/registry.local.key`)
* `harbor_admin_password`: set a password for accessing the web UI.

Save the file.

{% offtopic title="Example configuration file..." %}

```yaml
# Configuration file of Harbor

# The IP address or hostname to access admin UI and registry service.
# DO NOT use localhost or 127.0.0.1, because Harbor needs to be accessed by external clients.
hostname: registry.local

# http related config
http:
  # port for http, default is 80. If https enabled, this port will redirect to https port
  port: 80

# https related config
https:
  # https port for harbor, default is 443
  port: 443
  # The path of cert and key files for nginx
  certificate: /home/ubuntu/harbor/certs/registry.local.crt
  private_key: /home/ubuntu/harbor/certs/registry.local.key
  # enable strong ssl ciphers (default: false)
  # strong_ssl_ciphers: false

# # Harbor will set ipv4 enabled only by default if this block is not configured
# # Otherwise, please uncomment this block to configure your own ip_family stacks
# ip_family:
#   # ipv6Enabled set to true if ipv6 is enabled in docker network, currently it affected the nginx related component
#   ipv6:
#     enabled: false
#   # ipv4Enabled set to true by default, currently it affected the nginx related component
#   ipv4:
#     enabled: true

# # Uncomment following will enable tls communication between all harbor components
# internal_tls:
#   # set enabled to true means internal tls is enabled
#   enabled: true
#   # put your cert and key files on dir
#   dir: /etc/harbor/tls/internal


# Uncomment external_url if you want to enable external proxy
# And when it enabled the hostname will no longer used
# external_url: https://reg.mydomain.com:8433

# The initial password of Harbor admin
# It only works in first time to install harbor
# Remember Change the admin password from UI after launching Harbor.
harbor_admin_password: <PASSWORD>

# Harbor DB configuration
database:
  # The password for the user('postgres' by default) of Harbor DB. Change this before any production use.
  password: <PASSWORD>
  # The maximum number of connections in the idle connection pool. If it <=0, no idle connections are retained.
  max_idle_conns: 100
  # The maximum number of open connections to the database. If it <= 0, then there is no limit on the number of open connections.
  # Note: the default number of connections is 1024 for postgres of harbor.
  max_open_conns: 900
  # The maximum amount of time a connection may be reused. Expired connections may be closed lazily before reuse. If it <= 0, connections are not closed due to a connection's age.
  # The value is a duration string. A duration string is a possibly signed sequence of decimal numbers, each with optional fraction and a unit suffix, such as "300ms", "-1.5h" or "2h45m". Valid time units are "ns", "us" (or "µs"), "ms", "s", "m", "h".
  conn_max_lifetime: 5m
  # The maximum amount of time a connection may be idle. Expired connections may be closed lazily before reuse. If it <= 0, connections are not closed due to a connection's idle time.
  # The value is a duration string. A duration string is a possibly signed sequence of decimal numbers, each with optional fraction and a unit suffix, such as "300ms", "-1.5h" or "2h45m". Valid time units are "ns", "us" (or "µs"), "ms", "s", "m", "h".
  conn_max_idle_time: 0

# The default data volume
data_volume: /data

# Harbor Storage settings by default is using /data dir on local filesystem
# Uncomment storage_service setting If you want to using external storage
# storage_service:
#   # ca_bundle is the path to the custom root ca certificate, which will be injected into the truststore
#   # of registry's containers.  This is usually needed when the user hosts a internal storage with self signed certificate.
#   ca_bundle:

#   # storage backend, default is filesystem, options include filesystem, azure, gcs, s3, swift and oss
#   # for more info about this configuration please refer https://distribution.github.io/distribution/about/configuration/
#   # and https://distribution.github.io/distribution/storage-drivers/
#   filesystem:
#     maxthreads: 100
#   # set disable to true when you want to disable registry redirect
#   redirect:
#     disable: false

# Trivy configuration
#
# Trivy DB contains vulnerability information from NVD, Red Hat, and many other upstream vulnerability databases.
# It is downloaded by Trivy from the GitHub release page https://github.com/aquasecurity/trivy-db/releases and cached
# in the local file system. In addition, the database contains the update timestamp so Trivy can detect whether it
# should download a newer version from the Internet or use the cached one. Currently, the database is updated every
# 12 hours and published as a new release to GitHub.
trivy:
  # ignoreUnfixed The flag to display only fixed vulnerabilities
  ignore_unfixed: false
  # skipUpdate The flag to enable or disable Trivy DB downloads from GitHub
  #
  # You might want to enable this flag in test or CI/CD environments to avoid GitHub rate limiting issues.
  # If the flag is enabled you have to download the `trivy-offline.tar.gz` archive manually, extract `trivy.db` and
  # `metadata.json` files and mount them in the `/home/scanner/.cache/trivy/db` path.
  skip_update: false
  #
  # skipJavaDBUpdate If the flag is enabled you have to manually download the `trivy-java.db` file and mount it in the
  # `/home/scanner/.cache/trivy/java-db/trivy-java.db` path
  skip_java_db_update: false
  #
  # The offline_scan option prevents Trivy from sending API requests to identify dependencies.
  # Scanning JAR files and pom.xml may require Internet access for better detection, but this option tries to avoid it.
  # For example, the offline mode will not try to resolve transitive dependencies in pom.xml when the dependency doesn't
  # exist in the local repositories. It means a number of detected vulnerabilities might be fewer in offline mode.
  # It would work if all the dependencies are in local.
  # This option doesn't affect DB download. You need to specify "skip-update" as well as "offline-scan" in an air-gapped environment.
  offline_scan: false
  #
  # Comma-separated list of what security issues to detect. Possible values are `vuln`, `config` and `secret`. Defaults to `vuln`.
  security_check: vuln
  #
  # insecure The flag to skip verifying registry certificate
  insecure: false
  #
  # timeout The duration to wait for scan completion.
  # There is upper bound of 30 minutes defined in scan job. So if this `timeout` is larger than 30m0s, it will also timeout at 30m0s.
  timeout: 5m0s
  #
  # github_token The GitHub access token to download Trivy DB
  #
  # Anonymous downloads from GitHub are subject to the limit of 60 requests per hour. Normally such rate limit is enough
  # for production operations. If, for any reason, it's not enough, you could increase the rate limit to 5000
  # requests per hour by specifying the GitHub access token. For more details on GitHub rate limiting please consult
  # https://docs.github.com/rest/overview/resources-in-the-rest-api#rate-limiting
  #
  # You can create a GitHub token by following the instructions in
  # https://help.github.com/en/github/authenticating-to-github/creating-a-personal-access-token-for-the-command-line
  #
  # github_token: xxx

jobservice:
  # Maximum number of job workers in job service
  max_job_workers: 10
  # Maximum hours of task duration in job service, default 24
  max_job_duration_hours: 24
  # The jobLoggers backend name, only support "STD_OUTPUT", "FILE" and/or "DB"
  job_loggers:
    - STD_OUTPUT
    - FILE
    # - DB
  # The jobLogger sweeper duration (ignored if `jobLogger` is `stdout`)
  logger_sweeper_duration: 1 #days

notification:
  # Maximum retry count for webhook job
  webhook_job_max_retry: 3
  # HTTP client timeout for webhook job
  webhook_job_http_client_timeout: 3 #seconds

# Log configurations
log:
  # options are debug, info, warning, error, fatal
  level: info
  # configs for logs in local storage
  local:
    # Log files are rotated log_rotate_count times before being removed. If count is 0, old versions are removed rather than rotated.
    rotate_count: 50
    # Log files are rotated only if they grow bigger than log_rotate_size bytes. If size is followed by k, the size is assumed to be in kilobytes.
    # If the M is used, the size is in megabytes, and if G is used, the size is in gigabytes. So size 100, size 100k, size 100M and size 100G
    # are all valid.
    rotate_size: 200M
    # The directory on your host that store log
    location: /var/log/harbor

  # Uncomment following lines to enable external syslog endpoint.
  # external_endpoint:
  #   # protocol used to transmit log to external endpoint, options is tcp or udp
  #   protocol: tcp
  #   # The host of external endpoint
  #   host: localhost
  #   # Port of external endpoint
  #   port: 5140

#This attribute is for migrator to detect the version of the .cfg file, DO NOT MODIFY!
_version: 2.14.0

# Uncomment external_database if using external database.
# external_database:
#   harbor:
#     host: harbor_db_host
#     port: harbor_db_port
#     db_name: harbor_db_name
#     username: harbor_db_username
#     password: <HARBOR_DB_PASSWORD>
#     ssl_mode: disable
#     max_idle_conns: 2
#     max_open_conns: 0

# Uncomment redis if need to customize redis db
# redis:
#   # db_index 0 is for core, it's unchangeable
#   # registry_db_index: 1
#   # jobservice_db_index: 2
#   # trivy_db_index: 5
#   # it's optional, the db for harbor business misc, by default is 0, uncomment it if you want to change it.
#   # harbor_db_index: 6
#   # it's optional, the db for harbor cache layer, by default is 0, uncomment it if you want to change it.
#   # cache_layer_db_index: 7

# Uncomment external_redis if using external Redis server
# external_redis:
#   # support redis, redis+sentinel
#   # host for redis: <host_redis>:<port_redis>
#   # host for redis+sentinel:
#   #  <host_sentinel1>:<port_sentinel1>,<host_sentinel2>:<port_sentinel2>,<host_sentinel3>:<port_sentinel3>
#   host: redis:6379
#   password:
#   # Redis AUTH command was extended in Redis 6, it is possible to use it in the two-arguments AUTH <username> <password> form.
#   # there's a known issue when using external redis username ref:https://github.com/goharbor/harbor/issues/18892
#   # if you care about the image pull/push performance, please refer to this https://github.com/goharbor/harbor/wiki/Harbor-FAQs#external-redis-username-password-usage
#   # username:
#   # sentinel_master_set must be set to support redis+sentinel
#   #sentinel_master_set:
#   # tls configuration for redis connection
#   # only server-authentication is supported
#   # mtls for redis connection is not supported
#   # tls connection will be disable by default
#   tlsOptions:
#     enable: false
#   # if it is a self-signed ca, please set the ca path specifically.
#     rootCA:
#   # db_index 0 is for core, it's unchangeable
#   registry_db_index: 1
#   jobservice_db_index: 2
#   trivy_db_index: 5
#   idle_timeout_seconds: 30
#   # it's optional, the db for harbor business misc, by default is 0, uncomment it if you want to change it.
#   # harbor_db_index: 6
#   # it's optional, the db for harbor cache layer, by default is 0, uncomment it if you want to change it.
#   # cache_layer_db_index: 7

# Uncomment uaa for trusting the certificate of uaa instance that is hosted via self-signed cert.
# uaa:
#   ca_file: /path/to/ca

# Global proxy
# Config http proxy for components, e.g. http://my.proxy.com:3128
# Components doesn't need to connect to each others via http proxy.
# Remove component from `components` array if want disable proxy
# for it. If you want use proxy for replication, MUST enable proxy
# for core and jobservice, and set `http_proxy` and `https_proxy`.
# Add domain to the `no_proxy` field, when you want disable proxy
# for some special registry.
proxy:
  http_proxy:
  https_proxy:
  no_proxy:
  components:
    - core
    - jobservice
    - trivy

# metric:
#   enabled: false
#   port: 9090
#   path: /metrics

# Trace related config
# only can enable one trace provider(jaeger or otel) at the same time,
# and when using jaeger as provider, can only enable it with agent mode or collector mode.
# if using jaeger collector mode, uncomment endpoint and uncomment username, password if needed
# if using jaeger agetn mode uncomment agent_host and agent_port
# trace:
#   enabled: true
#   # set sample_rate to 1 if you wanna sampling 100% of trace data; set 0.5 if you wanna sampling 50% of trace data, and so forth
#   sample_rate: 1
#   # # namespace used to differentiate different harbor services
#   # namespace:
#   # # attributes is a key value dict contains user defined attributes used to initialize trace provider
#   # attributes:
#   #   application: harbor
#   # # jaeger should be 1.26 or newer.
#   # jaeger:
#   #   endpoint: http://hostname:14268/api/traces
#   #   username:
#   #   password:
#   #   agent_host: hostname
#   #   # export trace data by jaeger.thrift in compact mode
#   #   agent_port: 6831
#   # otel:
#   #   endpoint: hostname:4318
#   #   url_path: /v1/traces
#   #   compression: false
#   #   insecure: true
#   #   # timeout is in seconds
#   #   timeout: 10

# Enable purge _upload directories
upload_purging:
  enabled: true
  # remove files in _upload directories which exist for a period of time, default is one week.
  age: 168h
  # the interval of the purge operations
  interval: 24h
  dryrun: false

# Cache layer configurations
# If this feature enabled, harbor will cache the resource
# `project/project_metadata/repository/artifact/manifest` in the redis
# which can especially help to improve the performance of high concurrent
# manifest pulling.
# NOTICE
# If you are deploying Harbor in HA mode, make sure that all the harbor
# instances have the same behaviour, all with caching enabled or disabled,
# otherwise it can lead to potential data inconsistency.
cache:
  # not enabled by default
  enabled: false
  # keep cache for one day by default
  expire_hours: 24

# Harbor core configurations
# Uncomment to enable the following harbor core related configuration items.
# core:
#   # The provider for updating project quota(usage), there are 2 options, redis or db,
#   # by default is implemented by db but you can switch the updation via redis which
#   # can improve the performance of high concurrent pushing to the same project,
#   # and reduce the database connections spike and occupies.
#   # By redis will bring up some delay for quota usage updation for display, so only
#   # suggest switch provider to redis if you were ran into the db connections spike around
#   # the scenario of high concurrent pushing to same project, no improvement for other scenes.
#   quota_update_provider: redis # Or db
```

{% endofftopic %}

Run the installation script:

```bash
./install.sh
```

Harbor installation will start: the required images will be prepared and the containers will be started.

{% offtopic title="Successful installation log..." %}

```console
...
[Step 5]: starting Harbor ...
[+] up 10/10
 ✔ Network harbor_harbor       Created 0.0s 
 ✔ Container harbor-log        Created 0.1s 
 ✔ Container registry          Created 0.1s 
 ✔ Container harbor-portal     Created 0.2s 
 ✔ Container redis             Created 0.1s 
 ✔ Container harbor-db         Created 0.1s 
 ✔ Container registryctl       Created 0.2s 
 ✔ Container harbor-core       Created 0.1s 
 ✔ Container nginx             Created 0.1s 
 ✔ Container harbor-jobservice Created 0.1s 
✔ ----Harbor has been installed and started successfully.----

```

{% endofftopic %}

Verify that Harbor is running successfully:

```bash
docker ps
```

{% offtopic title="Example command output..." %}

<!-- markdownlint-disable MD031 -->
```console
CONTAINER ID   IMAGE                                 COMMAND                  CREATED         STATUS                   PORTS                                                                                NAMES
df1636bd1295   goharbor/nginx-photon:v2.14.1         "nginx -g 'daemon of…"   3 minutes ago   Up 3 minutes (healthy)   0.0.0.0:80->8080/tcp, [::]:80->8080/tcp, 0.0.0.0:443->8443/tcp, [::]:443->8443/tcp   nginx
15fe1abdf9b1   goharbor/harbor-jobservice:v2.14.1    "/harbor/entrypoint.…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        harbor-jobservice
9b006f03821e   goharbor/harbor-core:v2.14.1          "/harbor/entrypoint.…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        harbor-core
fbd35346573e   goharbor/registry-photon:v2.14.1      "/home/harbor/entryp…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        registry
c199a232fdb6   goharbor/harbor-registryctl:v2.14.1   "/home/harbor/start.…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        registryctl
a78d9a1a5b0b   goharbor/harbor-db:v2.14.1            "/docker-entrypoint.…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        harbor-db
89d6c922b78a   goharbor/harbor-portal:v2.14.1        "nginx -g 'daemon of…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        harbor-portal
ef18d7f24777   goharbor/redis-photon:v2.14.1         "redis-server /etc/r…"   3 minutes ago   Up 3 minutes (healthy)                                                                                        redis
9330bcce48be   goharbor/harbor-log:v2.14.1           "/bin/sh -c /usr/loc…"   3 minutes ago   Up 3 minutes (healthy)   127.0.0.1:1514->10514/tcp                                                            harbor-log
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

{% endofftopic %}

On the Harbor VM, add an entry to `/etc/hosts` that maps the `registry.local` domain name to `localhost` so you can open Harbor by that name from the same machine:

```text
127.0.0.1 localhost registry.local
```

{% alert level="warning" %}
In some [cloud providers](../glossary.html#cloud-provider) (for example, Yandex Cloud), changes to `/etc/hosts` may be reverted after a virtual machine reboot. A note about this is typically shown at the beginning of the `/etc/hosts` file.

```text
# Your system has configured 'manage_etc_hosts' as True.
# As a result, if you wish for changes to this file to persist
# then you will need to either
# a.) make changes to the master file in /etc/cloud/templates/hosts.debian.tmpl
# b.) change or remove the value of 'manage_etc_hosts' in
#     /etc/cloud/cloud.cfg or cloud-config from user-data
```

If your provider uses the same mechanism, apply the corresponding changes to the template file referenced in the comment so that the settings persist after reboot.
{% endalert %}

Harbor installation is now complete.

#### Configuring Harbor

Create a project and credentials used to work with it.

Open the Harbor web UI at `registry.local`. Access to this UI from the public Internet is intentionally blocked; connect only from a host that has access to the internal network.

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_main_page.png" alt="Harbor main page...">
</div>

{% alert level="info" %}
To open Harbor by the `registry.local` domain name from your workstation, add a matching entry to `/etc/hosts` pointing to the Harbor VM’s internal IP address.
{% endalert %}

Sign in with the username and password from `harbor.yml`.

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_main_dashboard.png" alt="Harbor dashboard...">
</div>

{% alert level="info" %}
Your browser may warn about the self-signed certificate and mark the connection as “not secure”. In a private environment this is expected and acceptable. If needed, add the certificate to your browser or OS trust store to suppress the warning.
{% endalert %}

Create a new project: click **New Project**, set the name to `deckhouse`, and leave the other settings unchanged.

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_new_project.png" alt="Creating a project in Harbor...">
</div>

Create a [robot account](https://goharbor.io/docs/1.10/working-with-projects/project-configuration/create-robot-accounts/) for this project. Robot accounts are tied to a project and meant for automation. They cannot use the web UI and are intended for Docker CLI or Helm CLI only.

Open the `deckhouse` project and go to the **Robot Accounts** tab. Click **New Robot Account**:

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_robot_account.png" alt="Harbor robot accounts...">
</div>

Set the account name, optional description, and expiration (days or never expire):

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_create_robot_account.png" alt="Creating a Harbor robot account...">
</div>

For correct operation, grant full access under **Repository**. Adjust other permissions as needed or per your security policy.

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_robot_permissions.png" alt="Harbor robot account permissions...">
</div>

After creation, Harbor shows the robot account secret (token).

{% alert level="warning" %}
Save the secret immediately. Harbor will not show it again, and it cannot be retrieved later.
{% endalert %}

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_robot_created.png" alt="Harbor robot account created...">
</div>

Harbor configuration is now complete.

{% endtab %}
{% endtabs %}
<br>

## Copying Deckhouse Platform images to a private container registry

The next step is to copy Deckhouse Platform component images from the public Deckhouse Platform registry to Harbor.

{% alert level="info" %}
The steps in this section require the [Deckhouse CLI](../glossary.html#deckhouse-cli). Install it on the host from which you will mirror images to the private registry — in this guide, the [bastion host](../glossary.html#bastion-host). For installation instructions, see  [the Deckhouse CLI documentation](../cli/d8/).
{% endalert %}

{% alert level="warning" %}
Downloading images takes a significant amount of time. To avoid losing progress if the SSH connection is interrupted, run the commands in a `tmux` or `screen` session. If the connection drops, you can reattach to the session and continue without starting over. Both utilities are typically available in Linux distribution repositories and can be installed using the package manager.

{% offtopic title="How to use tmux..." %}
* Start a session with `tmux`.
* Detach from the session by pressing `Ctrl + b`, then `d`. The session will keep running, and the processes started in it will continue to run. To exit the session, use `Ctrl + d`.
* List running sessions with `tmux ls`:

  ```console
  $ tmux ls
  0: 1 windows (created Thu Dec 11 13:52:41 2025)
  ```

* Reattach to a running session: `tmux attach -t <SESSION_ID>`. In the example above, the `<SESSION_ID>` is `0`.
{% endofftopic %}

{% offtopic title="How to use screen..." %}
* Start a session with `screen`.
* Detach from the session by pressing `Ctrl + a`, then `d` (while holding `Ctrl`). The session will keep running, and the processes started in it will continue to run. To exit the session, use `Ctrl + d`.
* List running sessions with `screen -r`:

  ```console
  $ screen -r
  There are several suitable screens on:
          1166154.pts-0.guide-bastion     (12/11/25 14:00:26)     (Detached)
          1165806.pts-0.guide-bastion     (12/11/25 13:59:35)     (Detached)
          1165731.pts-0.guide-bastion     (12/11/25 13:59:24)     (Detached)
          1165253.pts-0.guide-bastion     (12/11/25 13:58:16)     (Detached)
  Type "screen [-d] -r [pid.]tty.host" to resume one of them.
  ```

* Reattach to a running session: `screen -r <SESSION_ID>`. In the example above, the `<SESSION_ID>` is `166154.pts-0.guide-bastion`.
{% endofftopic %}
{% endalert %}

Download Deckhouse Platform images into a dedicated directory using `d8 mirror pull`.

By default, `d8 mirror pull` downloads current [Deckhouse Platform releases](../glossary.html#dp-release), vulnerability scanner databases (if included in your [edition](../glossary.html#edition)), and officially shipped modules. When mirroring platform images, `d8` also selects compatible versions of the `package` and `system` plugins if they are available in the source registry.

Run the following command to download current image versions. Replace the placeholders with your values: `<EDITION>`, `<LICENSE_KEY>`, and optionally the target directory path:

```shell
d8 mirror pull --source='registry.deckhouse.io/deckhouse/<EDITION>' --license='<LICENSE_KEY>' /home/ubuntu/d8-bundle
```

where:

- `--source` — Deckhouse Platform image registry address
- `<EDITION>` — Deckhouse Platform edition code (for example, `ee`, `se`, `se-plus`). The default is `ee` (Enterprise Edition), so `--source` may be omitted
- `--license` — Deckhouse Platform [license key](../glossary.html#license-key) for authentication to the official registry
- `<LICENSE_KEY>` — your license key
- `/home/ubuntu/d8-bundle` — directory for downloaded [image bundles](../glossary.html#mirror-image-bundle) (created automatically if missing).

To include a specific plugin version in the bundle, add `--include-plugin='system@=<TAG>'` to the command and replace `<TAG>` with the published version tag. With `--proxy-registry`, specify exact tags for each plugin you need and its mandatory plugin dependencies.

If the download is interrupted, run the command again to resume, as long as no more than 24 hours have passed since it stopped.

Depending on your Internet connection, the process may take 30 to 40 minutes.

{% offtopic title="Example of a successful image download completion..." %}

Example log when all platform components are pulled:

<!-- markdownlint-disable MD031 -->
```text
Feb 26 17:49:04.520 INFO  ║║ [822 / 824] Pulling registry.deckhouse.io/deckhouse/ee@sha256:4e5c17098d2a884cc971676fa9a7980f0d784a787d21e113d28a72da96ea8b2b 
Feb 26 17:49:05.099 INFO  ║║ [823 / 824] Pulling registry.deckhouse.io/deckhouse/ee@sha256:d229564f423a1ca7a59e0be28a71218e362cc8f07d979ce63a15bb505c6ccb40 
Feb 26 17:49:05.555 INFO  ║║ [824 / 824] Pulling registry.deckhouse.io/deckhouse/ee@sha256:eb5ed1a71783f941addf75a29e9bca9328f9dcca41d70b24b70efd4995eb1ca1 
Feb 26 17:49:06.447 INFO  ║║ All required Deckhouse images are pulled!

```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Example log when modules are packed:

```text
Feb 26 18:30:18.263 INFO  ║║ Deckhouse modules pulled!
Feb 26 18:30:18.263 INFO  ║╚ Pull images succeeded in 29m58.691782336s
Feb 26 18:30:18.265 INFO  ║ Processing image indexes
Feb 26 18:30:18.313 INFO  ║ Packing module-csi-hpe.tar
Feb 26 18:30:19.205 INFO  ║ Packing module-csi-netapp.tar
Feb 26 18:30:19.342 INFO  ║ Packing module-csi-nfs.tar
Feb 26 18:30:19.496 INFO  ║ Packing module-operator-argo.tar
Feb 26 18:30:19.666 INFO  ║ Packing module-runtime-audit-engine.tar
Feb 26 18:30:21.419 INFO  ║ Packing module-managed-memcached.tar
Feb 26 18:30:21.708 INFO  ║ Packing module-commander.tar
Feb 26 18:30:23.829 INFO  ║ Packing module-csi-s3.tar
Feb 26 18:30:25.199 INFO  ║ Packing module-csi-yadro-tatlin-unified.tar
Feb 26 18:30:25.889 INFO  ║ Packing module-operator-ceph.tar
Feb 26 18:30:27.075 INFO  ║ Packing module-operator-postgres.tar
Feb 26 18:30:28.901 INFO  ║ Packing module-pod-reloader.tar
Feb 26 18:30:28.929 INFO  ║ Packing module-sds-replicated-volume.tar
Feb 26 18:30:35.771 INFO  ║ Packing module-secrets-store-integration.tar
Feb 26 18:30:36.376 INFO  ║ Packing module-snapshot-controller.tar
Feb 26 18:30:36.458 INFO  ║ Packing module-payload-registry.tar
Feb 26 18:30:36.550 INFO  ║ Packing module-prompp.tar
Feb 26 18:30:37.318 INFO  ║ Packing module-code.tar
Feb 26 18:30:49.954 INFO  ║ Packing module-console.tar
Feb 26 18:30:50.489 INFO  ║ Packing module-csi-huawei.tar
Feb 26 18:30:53.224 INFO  ║ Packing module-storage-volume-data-manager.tar
Feb 26 18:30:53.280 INFO  ║ Packing module-operator-trivy.tar
Feb 26 18:30:54.042 INFO  ║ Packing module-sds-node-configurator.tar
Feb 26 18:30:54.249 INFO  ║ Packing module-virtualization.tar
Feb 26 18:30:58.367 INFO  ║ Packing module-commander-agent.tar
Feb 26 18:30:58.401 INFO  ║ Packing module-csi-scsi-generic.tar
Feb 26 18:31:00.045 INFO  ║ Packing module-development-platform.tar
Feb 26 18:31:00.120 INFO  ║ Packing module-sdn.tar
Feb 26 18:31:00.201 INFO  ║ Packing module-static-routing-manager.tar
Feb 26 18:31:00.228 INFO  ║ Packing module-stronghold.tar
Feb 26 18:31:01.160 INFO  ║ Packing module-sds-local-volume.tar
Feb 26 18:31:01.397 INFO  ║ Packing module-observability.tar
Feb 26 18:31:02.749 INFO  ║ Packing module-csi-ceph.tar
Feb 26 18:31:03.565 INFO  ║ Packing module-managed-postgres.tar
Feb 26 18:31:05.368 INFO  ║ Packing module-managed-valkey.tar
Feb 26 18:31:05.595 INFO  ║ Packing module-neuvector.tar
Feb 26 18:31:08.441 INFO  ║ Packing module-observability-platform.tar
Feb 26 18:31:17.443 INFO  ║ Packing module-state-snapshotter.tar
Feb 26 18:31:17.510 INFO  ╚ Pull Modules succeeded in 40m8.735435676s
```

{% endofftopic %}

Verify that the bundles were created (you should see `platform.tar`, `security.tar`, `deckhousereleases.yaml`, and multiple `module-*.tar` files):

```console
$ ls -lh /home/ubuntu/d8-bundle
total 51G
-rw-rw-r-- 1 user user 4.8K Feb 26 17:19 deckhousereleases.yaml
-rw-rw-r-- 1 user user 4.9G Feb 26 18:30 module-code.tar
-rw-rw-r-- 1 user user  26G Feb 26 17:50 platform.tar
-rw-rw-r-- 1 user user 1.3G Feb 26 17:51 security.tar
```

Push the downloaded images to the private registry. Substitute the Deckhouse Platform edition and Harbor robot account credentials:

- `<ROBOT_ACCOUNT_NAME>` — robot account name
- `<PASSWORD>` — token issued when the robot account was created.

```bash
d8 mirror push $(pwd)/d8-bundle 'registry.local:443/deckhouse/<EDITION>' --registry-login='robot$<ROBOT_ACCOUNT_NAME>' --registry-password='<PASSWORD>' --tls-skip-verify
```

> The `--tls-skip-verify` flag tells the CLI to trust the registry certificate and skip verification.

Images are read from the local bundles and pushed to the registry. This step is usually faster than download and often takes about 15 minutes.

{% offtopic title="Example of a successful image push completion..." %}

```text
Dec 11 18:25:32.350 INFO  ║ Pushing registry.local:443/deckhouse/ee/modules/virtualization/release
Dec 11 18:25:32.351 INFO  ║ [1 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:alpha
Dec 11 18:25:32.617 INFO  ║ [2 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:beta
Dec 11 18:25:32.760 INFO  ║ [3 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:early-access
Dec 11 18:25:32.895 INFO  ║ [4 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:rock-solid
Dec 11 18:25:33.081 INFO  ║ [5 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:stable
Dec 11 18:25:33.142 INFO  ║ [6 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:v1.1.3
Dec 11 18:25:33.213 INFO  ║ [7 / 7] Pushing image registry.local:443/deckhouse/ee/modules/virtualization/release:v1.2.2
Dec 11 18:25:33.414 INFO  ║ Pushing module tag for virtualization
Dec 11 18:25:33.837 INFO  ╚ Push module: virtualization succeeded in 43.313801312s
Dec 11 18:25:33.837 INFO   Modules pushed: code, commander-agent, commander, console, csi-ceph, csi-hpe, csi-huawei, csi-netapp, csi-nfs, csi-s3, csi-scsi-generic, csi-yadro-tatlin-unified, development-platform, managed-postgres, neuvector, observability-platform, observability, operator-argo, operator-ceph, operator-postgres,
 payload-registry, pod-reloader, prompp, runtime-audit-engine, sdn, sds-local-volume, sds-node-configurator, sds-replicated-volume, secrets-store-integration, snapshot-controller, state-snapshotter, static-routing-manager, storage-volume-data-manager, stronghold, virtualization
```

{% endofftopic %}

To verify the push, open the `deckhouse` project in the Harbor web UI.

<div style="text-align: center;">
<img src="../images/guides/install_to_private_environment/harbor_state_with_images.png" alt="Harbor project page...">
</div>

The images are now available in the private container registry.

## Signing in to the registry to run the installer

Use the host from which you will run the [installer](../glossary.html#installer) (in this guide, the [bastion host](../glossary.html#bastion-host)). On that host, `registry.local` must resolve to the Harbor VM (via `/etc/hosts` or DNS).
Configure Docker to trust the TLS registry the same way as on the Harbor host: create `/etc/docker/certs.d/registry.local/` and place the required certificates there (copy them from the Harbor VM or generate again).

Sign in to Harbor so Docker can pull the [dhctl](../installing/) installer image:

```bash
docker login registry.local
```

{% offtopic title="Example of a successful command execution..." %}

```text
$ docker login registry.local
Username: deckhouse
Password: 

WARNING! Your credentials are stored unencrypted in '/home/ubuntu/.docker/config.json'.
Configure a credential helper to remove this warning. See
https://docs.docker.com/go/credential-store/

Login Succeeded
```

{% endofftopic %}

## Preparing VMs for the future nodes

### VM requirements

{% alert level="warning" %}
The example configuration in this guide sets the `ContainerdV2` container runtime (`defaultCRI: ContainerdV2`). To use it, the nodes must meet the following requirements:

- `CgroupsV2` support;
- systemd version `244` or newer;
- Linux kernel version `5.8` or newer, except for versions 6.12.0–6.12.28 and 6.14.0–6.14.6;
- support for the `erofs` kernel module.

Some distributions (for example, Astra Linux 1.7.4) do not meet these requirements. Bring the node OS into compliance before installing Deckhouse Platform. For details, see the [defaultCRI parameter description](../reference/api/cr.html#clusterconfiguration-defaultcri).
{% endalert %}

Servers intended for future cluster nodes must meet the following requirements:

- at least 4 CPU cores;
- at least 8 GB RAM;
- at least 60 GB of disk space on fast storage (400+ IOPS);
- a [supported OS](../reference/supported_versions.html#linux);
- Linux kernel version `5.8` or later;
- a **unique hostname** across all cluster servers (physical servers and virtual machines);
- one of the package managers available (`apt`/`apt-get`, `yum`, or `rpm`).

- Python installed;
- access to the proxying registry or to the private container registry that holds Deckhouse Platform images;
- access to the standard OS package repositories for your distribution (via a proxy or an internal package mirror);
- SSH access from the bastion host using a key;
- network access from the bastion host on port `22/TCP`;
- no container runtime packages installed on the node (for example, no containerd or Docker).

{% alert level="warning" %}
For proper resource sizing, read [the production preparation guide](production.html) and [the system requirements](../requirements/) for deployment options, node types, and sizing based on workload and operations.
{% endalert %}

### Mapping registry.local to the Harbor VM

On the servers where the master and [worker nodes](../glossary.html#worker-node) will run, make the `registry.local` hostname resolve to the Harbor VM’s internal IP address in the private network.

Connect to each server in turn and add a line to `/etc/hosts` (and, if your [cloud provider](../glossary.html#cloud-provider) manages the file, update the cloud template as well).

{% offtopic title="How to connect to a server without external access..." %}
To connect via SSH to a server without external access, you can use the [Bastion host](../glossary.html#bastion-host) as a jump host.

There are two ways to connect:

1. _Connect via a jump host._ Run the command:

   ```bash
   ssh -J ubuntu@<BASTION_IP> ubuntu@<NODE_IP>
   ```

   In this mode, you first connect to the Bastion host, and then connect through it to the target server using the same SSH key.
1. _Connect with agent forwarding._ Connect to the Bastion host using:

   ```bash
   ssh -A ubuntu@<BASTION_IP>
   ```

   > Note: for this to work, you may need to start ssh-agent and add your key with `ssh-add` on the workstation from which you run the command.

   Then connect to the target servers:

   ```bash
   ssh ubuntu@<NODE_IP>
   ```

{% endofftopic %}

```text
<INTERNAL_IP_ADDRESS> registry.local proxy.local
```

> Replace `<INTERNAL_IP_ADDRESS>` with the Harbor VM’s actual internal IP address.

### Configuring SSH access to the master node

To install Deckhouse Platform, add the public part of your SSH key to `.ssh/authorized_keys` for the user on the future [master node](../glossary.html#master-node) that will be used to install the platform.

Run the commands as `root` (substitute the public part of your SSH key):

```bash
mkdir /home/<USER>/.ssh
export KEY='ssh-rsa AAAAB3NzaC1yc2EAAAADA...'
echo $KEY >> /home/<USER>/.ssh/authorized_keys
chmod 700 /home/<USER>/.ssh
chmod 600 /home/<USER>/.ssh/authorized_keys
echo '<USER> ALL=(ALL) NOPASSWD: ALL' | sudo EDITOR='tee -a' visudo
```

Here `<USER>` is the username on the master node.

{% offtopic title="How to obtain the public part of the key..." %}
Run `cat ~/.ssh/id_rsa.pub` to print the public key (or use the path to your key’s `.pub` file).
{% endofftopic %}

These commands add the public SSH key so you can log in to the server as `<USER>`, and configure passwordless privilege escalation for this user.

Verify that you can connect as the user:

```bash
ssh -J ubuntu@<BASTION_IP> <USER>@<NODE_IP>
```

### Creating a user for the worker node

{% alert level="info" %}
The following prepares the node for [Cluster API Provider Static](../glossary.html#caps) (CAPS). If you prefer to add [static nodes](../glossary.html#static-node) manually with the [bootstrap script](../glossary.html#bootstrap-script), you can skip this subsection and the later CAPS steps: create a `Static` NodeGroup, take the script from the Secret, and run it on the server as described in [the documentation (manual method)](../admin/configuration/platform-scaling/node/bare-metal-node.html).
{% endalert %}

On the **master node**, generate an SSH key with an empty passphrase:

```bash
ssh-keygen -t rsa -f /dev/shm/caps-id -C "" -N ""
```

On the worker node server, create the `caps` user. Run the following commands and set the public key from the previous step:

```bash
# Set the user’s public SSH key.
export KEY='<SSH_PUBLIC_KEY>'
useradd -m -s /bin/bash caps
usermod -aG sudo caps
echo 'caps ALL=(ALL) NOPASSWD: ALL' | sudo EDITOR='tee -a' visudo
mkdir /home/caps/.ssh
echo $KEY >> /home/caps/.ssh/authorized_keys
chown -R caps:caps /home/caps
chmod 700 /home/caps/.ssh
chmod 600 /home/caps/.ssh/authorized_keys
```

{% offtopic title="If you are using CentOS, Rocky Linux, ALT Linux, ROSA Server, RED OS, or MOS OS..." %}
On RHEL-based operating systems, add the `caps` user to the `wheel` group. Run the following commands and set the public key from the previous step:

```bash
# Set the user’s public SSH key.
export KEY='<SSH_PUBLIC_KEY>'
useradd -m -s /bin/bash caps
usermod -aG wheel caps
echo 'caps ALL=(ALL) NOPASSWD: ALL' | sudo EDITOR='tee -a' visudo
mkdir /home/caps/.ssh
echo $KEY >> /home/caps/.ssh/authorized_keys
chown -R caps:caps /home/caps
chmod 700 /home/caps/.ssh
chmod 600 /home/caps/.ssh/authorized_keys
```

{% endofftopic %}

{% offtopic title="If you are using an Astra Linux family OS..." %}
On Astra Linux systems that use the Parsec mandatory [integrity control](../glossary.html#integrity-control) module, set the maximum integrity level for the `caps` user:

```bash
pdpl-user -i 63 caps
```

{% endofftopic %}

## Preparing the configuration file

The configuration file for a [private environment](../glossary.html#private-environment) differs from [bare metal](/products/kubernetes-platform/gs/bm/step2.html) in several ways. Take `config.yml` from [step 4](/products/kubernetes-platform/gs/bm/step4.html) of the bare metal guide and apply the changes below.

If cluster nodes need outbound access via a proxy, deploy the proxy ahead of time—preferably on a dedicated machine with Internet access.

{% offtopic title="Example: Squid proxy in a container..." %}

A proxy may be required for traffic such as pulling images from the public Deckhouse Platform registry to the bastion, or for Deckhouse Platform components and nodes to reach external URLs when policy allows. OS packages on nodes can still come from internal mirrors, in which case the proxy is not used for package traffic.

Deploy a proxy on a separate machine if your environment allows external access.

You may use any suitable proxy. This example uses [Squid](https://www.squid-cache.org/):

```bash
docker run -d --name squid -p 3128:3128 ubuntu/squid
```

Example of a successful start:

```text
$ docker run -d --name squid -p 3128:3128 ubuntu/squid
Unable to find image 'ubuntu/squid:latest' locally
latest: Pulling from ubuntu/squid
1678e6c91c57: Pull complete 
040467b888ae: Pull complete 
18b9e99f4452: Pull complete 
Digest: sha256:6a097f68bae708cedbabd6188d68c7e2e7a38cedd05a176e1cc0ba29e3bbe029
Status: Downloaded newer image for ubuntu/squid:latest
059b21fddbd2aba33500920f3f6f0712fa7b23893d512a807397af5eec27fb37
```

Check that the container is running:

```console
059b21fddbd2   ubuntu/squid                          "entrypoint.sh -f /e…"   About a minute ago   Up About a minute     0.0.0.0:3128->3128/tcp, [::]:3128->3128/tcp                                          squid
```

You should see a container named `squid` in the list.

{% endofftopic %}

* In [ClusterConfiguration](../glossary.html#cluster-configuration), set proxy parameters **if** the environment uses a proxy for external access:

  ```yaml
  # Proxy server settings.
  proxy:
    httpProxy: http://proxy.local:3128
    httpsProxy: https://proxy.local:3128
    noProxy: ["registry.local", "proxy.local", "10.128.0.8", "10.128.0.32", "10.128.0.18"]
  ```

  Here you specify:
  * HTTP and HTTPS proxy addresses
  * hostnames and IP addresses that **must not** use the proxy (internal names and internal IPs of your servers).

* In the `deckhouse` ModuleConfig:
  * Set [`releaseChannel`](/modules/deckhouse/configuration.html#parameters-releasechannel) to `Stable` to use the stable [release channel](../reference/release-channels.html).
  * In the `spec.settings.registry` section, specify access settings for the private container registry (Harbor in this guide):

    ```yaml
    # Settings for accessing the container registry with Deckhouse Platform images.
    registry:
      mode: Unmanaged
      unmanaged:
        # Address of the registry.
        imagesRepo: <IMAGES_REPO_URI>
        # Username for authenticating with the registry.
        username: <REGISTRY_USERNAME>
        # Password for authenticating with the registry.
        password: <REGISTRY_PASSWORD>
        scheme: HTTPS
        # Root CA certificate in PEM format used to verify the registry server certificate.
        ca: <REGISTRY_CA>
    ```

* In the [global](../reference/api/global.html) ModuleConfig, enable self-signed certificates for modules and set `publicDomainTemplate` for system application hostnames:

  ```yaml
  settings:
    modules:
      # Template for system application URLs in the cluster.
      # With %s.test.local, Grafana is served at grafana.test.local.
      # MUST NOT match network.clusterDomain of the control-plane-manager module.
      # You may change this now or after installation.
      publicDomainTemplate: "%s.test.local"
      # How Deckhouse Platform modules terminate HTTPS.
      https:
        certManager:
          clusterIssuerName: selfsigned
  ```

  The `settings.modules.https` block in ModuleConfig/global supports several [modes](../reference/api/global.html): `CertManager` (certificate from the chosen `ClusterIssuer`— not necessarily `selfsigned`; can be corporate CA, HashiCorp Vault, Venafi, etc., see [the certificate overview](../admin/configuration/security/certificates.html)); `CustomCertificate` (TLS Secret in `d8-system`); with an external TLS terminator, `OnlyInURI` is possible. Using `selfsigned` together with disabling Let's Encrypt below is a simple pattern for isolated environments without ACME.

* In the `user-authn` ModuleConfig, set [dexCAMode](/modules/user-authn/configuration.html#parameters-controlplaneconfigurator-dexcamode) to `FromIngressSecret`:

  ```yaml
  settings:
    controlPlaneConfigurator:
      dexCAMode: FromIngressSecret
  ```

* Enable [`cert-manager`](/modules/cert-manager/) and disable Let's Encrypt:

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: ModuleConfig
  metadata:
    name: cert-manager
  spec:
    version: 1
    enabled: true
    settings:
      disableLetsencrypt: true
  ```

* In StaticClusterConfiguration, set [`internalNetworkCIDRs`](../reference/api/cr.html#staticclusterconfiguration-internalnetworkcidrs) to the subnet of the nodes’ internal IPs. For example:

  ```yaml
  internalNetworkCIDRs:
    - 10.128.0.0/24
  ```

{% offtopic title="Full configuration file example..." %}

```yaml
# Cluster-wide settings.
# https://deckhouse.io/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
# The default container runtime type used on cluster nodes (in NodeGroups).
defaultCRI: "ContainerdV2"
# Proxy server settings.
proxy:
  httpProxy: http://proxy.local:3128
  httpsProxy: https://proxy.local:3128
  noProxy: ["registry.local", "proxy.local", "10.128.0.8", "10.128.0.32", "10.128.0.18"]
---
# control-plane-manager module settings.
# https://deckhouse.io/modules/control-plane-manager/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    kubernetesVersion: "Default"
    network:
      # Cluster Pod address space.
      # You may want to change this. Make sure it does not overlap with serviceSubnetCIDR and internalNetworkCIDRs.
      podSubnetCIDR: 10.111.0.0/16
      # Cluster Service address space.
      # You may want to change this. Make sure it does not overlap with podSubnetCIDR and internalNetworkCIDRs.
      serviceSubnetCIDR: 10.222.0.0/16
      # Cluster domain.
      clusterDomain: "cluster.local"
    apiserver:
      # Enable access to the Kubernetes API server via Ingress.
      # https://deckhouse.io/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi
      publishAPI:
        ingress:
          enabled: true
          https:
            mode: Global
            global:
              kubeconfigGeneratorMasterCA: ""
---
# deckhouse module settings.
# https://deckhouse.io/modules/deckhouse/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  enabled: true
  settings:
    bundle: Default
    releaseChannel: Stable
    logLevel: Info
    # Settings for accessing the container registry with Deckhouse Platform images.
    registry:
      mode: Unmanaged
      unmanaged:
        # Address of the Docker registry where the Deckhouse Platform images are located.
        imagesRepo: <IMAGES_REPO_URI>
        # The username for authenticating with the container registry.
        username: <USERNAME>
        # The password for authenticating with the container image repository.
        password: <PASSWORD>
        scheme: HTTPS
        # The root CA certificate (in PEM format) for validating the container registry’s server certificate.
        ca: |
          -----BEGIN CERTIFICATE-----
          ...
          -----END CERTIFICATE-----
---
# Global Deckhouse Platform settings.
# https://deckhouse.io/products/kubernetes-platform/documentation/v1/reference/api/global.html#%D0%BF%D0%B0%D1%80%D0%B0%D0%BC%D0%B5%D1%82%D1%80%D1%8B
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: global
spec:
  version: 2
  settings:
    modules:
      # A template used to construct the addresses of system applications in the cluster.
      # For example, with %s.test.local, Grafana will be available at 'grafana.test.local'.
      # The domain MUST NOT match the value specified in the network.clusterDomain parameter of the control-plane-manager module.
      # You can set your own value right away, or follow the guide and change it after installation.
      publicDomainTemplate: "%s.test.local"
      # The HTTPS implementation method used by Deckhouse Platform modules.
      https:
        certManager:
          # Use self-signed certificates for Deckhouse Platform modules.
          clusterIssuerName: selfsigned
---
# user-authn module settings.
# https://deckhouse.io/modules/user-authn/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: user-authn
spec:
  version: 2
  enabled: true
  settings:
    controlPlaneConfigurator:
      dexCAMode: FromIngressSecret
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cert-manager
spec:
  version: 1
  enabled: true
  settings:
    disableLetsencrypt: true
---
# cni-cilium module settings.
# https://deckhouse.io/modules/cni-cilium/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cni-cilium
spec:
  version: 1
  # Enable the cni-cilium module.
  enabled: true
  settings:
    # cni-cilium module settings.
    # https://deckhouse.io/modules/cni-cilium/configuration.html
    tunnelMode: VXLAN
---
# Static cluster settings.
# https://deckhouse.io/products/kubernetes-platform/documentation/v1/reference/api/cr.html#staticclusterconfiguration
apiVersion: deckhouse.io/v1
kind: StaticClusterConfiguration
# A list of internal node networks (for example, '10.0.4.0/24') used for communication between Kubernetes components
# (kube-apiserver, kubelet, etc.).
# Specify this if you use the virtualization module or if cluster nodes have more than one network interface.
# If cluster nodes use only one interface, you can omit the StaticClusterConfiguration resource.
internalNetworkCIDRs:
  - 10.128.0.0/24
```

{% endofftopic %}

The [installation configuration file](../glossary.html#installation-config) is ready.

## Installing Deckhouse Platform

Copy the prepared configuration file to the host from which you run the installation (for example, `~/deckhouse` on the bastion). Go to that directory and start the [installer](../glossary.html#installer):

```bash
docker run --pull=always -it -v "$PWD/config.yml:/config.yml" -v "$HOME/.ssh/:/tmp/.ssh/" --network=host -v "$PWD/dhctl-tmp:/tmp/dhctl" registry.local/deckhouse/<EDITION>/install:stable bash
```

{% offtopic title="If you get the `509: certificate signed by unknown authority` error..." %}
Even if the certificates are present in `/etc/docker/certs.d/registry.local/`, Docker may still report that the certificate is signed by an unknown certificate authority (which is typical for self-signed certificates). In most cases, adding `ca.crt` to the system trusted certificate store and restarting Docker resolves the issue.
{% endofftopic %}

{% alert level="info" %}
If there is no internal DNS server and hostnames are only in `/etc/hosts` on the machine where you start the installer, use `--network=host` so Docker can resolve those names.
{% endalert %}

After the image is pulled and the container starts successfully, you will see a shell prompt inside the container:

```console
[deckhouse] root@guide-bastion / #
```

Start the Deckhouse Platform installation with the following command (specify the [master node](../glossary.html#master-node)’s internal IP address):

```bash
dhctl bootstrap --ssh-user=<USER> --ssh-host=<MASTER_IP> --ssh-agent-private-keys=/tmp/.ssh/id_rsa --config=/config.yml
```

Here:

* `<USER>`: User on the master node for whom you configured SSH access and passwordless `sudo`.
* `<MASTER_IP>`: Internal IP address of the master node.

Replace `id_rsa` with the name of your private key file if it differs.

The installation process may take up to 30 minutes depending on the network speed.

If the installation completes successfully, you will see the following message:

```console
┌ ⛵ ~ Bootstrap: Run post bootstrap actions
│ ┌ Set release channel to deckhouse module config
│ │ 🎉 Succeeded!
│ └ Set release channel to deckhouse module config (0.09 seconds)
└ ⛵ ~ Bootstrap: Run post bootstrap actions (0.09 seconds)

┌ ⛵ ~ Bootstrap: Clear cache
│ ❗ ~ Next run of "dhctl bootstrap" will create a new Kubernetes cluster.
└ ⛵ ~ Bootstrap: Clear cache (0.00 seconds)

🎉 Deckhouse cluster was created successfully!
```

Once Deckhouse Platform is installed, check which versions of the `system` plugin the cluster proxy can serve. Use a kubeconfig with [permission to download plugins](/modules/registry-packages-proxy/#rbac-roles-provided-by-the-module).

```shell
d8 dist plugins versions system
```

## Adding nodes to the cluster

Add a [worker node](../glossary.html#worker-node) to the cluster.

Perform the following steps:

* Configure a StorageClass for [local storage](/modules/local-path-provisioner/cr.html#localpathprovisioner) by running the following command on the master node:

  ```bash
  sudo -i d8 k create -f - << EOF
  apiVersion: deckhouse.io/v1alpha1
  kind: LocalPathProvisioner
  metadata:
    name: localpath
  spec:
    path: "/opt/local-path-provisioner"
    reclaimPolicy: Delete
  EOF
  ```

* Set the created StorageClass as the default StorageClass. To do this, run the following command on the master node:

  ```bash
  sudo -i d8 k patch mc global --type merge -p "{\"spec\": {\"settings\":{\"defaultClusterStorageClass\":\"localpath\"}}}"
  ```

* Create the `worker` NodeGroup and add a node using [Cluster API Provider Static](../glossary.html#caps) (CAPS):

  ```bash
  sudo -i d8 k create -f - <<EOF
  apiVersion: deckhouse.io/v1
  kind: NodeGroup
  metadata:
    name: worker
  spec:
    nodeType: Static
    staticInstances:
      count: 1
      labelSelector:
        matchLabels:
          role: worker
  EOF
  ```

* Create an [SSHCredentials](/modules/node-manager/cr.html#sshcredentials) resource in the cluster. Run on the master node:

  ```bash
  sudo -i d8 k create -f - <<EOF
  apiVersion: deckhouse.io/v1alpha2
  kind: SSHCredentials
  metadata:
    name: caps
  spec:
    user: caps
    privateSSHKey: "`cat /dev/shm/caps-id | base64 -w0`"
  EOF
  ```

* Print the public SSH key (needed for verification). On the master node:

  ```bash
  cat /dev/shm/caps-id.pub
  ```

* Create a [StaticInstance](/modules/node-manager/cr.html#staticinstance) for the node to add. On the master node, set the node IP and apply:

  ```bash
  # Specify the IP address of the node to be added to the cluster.
  export NODE=<NODE_IP_ADDRESS>
  sudo -i d8 k create -f - <<EOF
  apiVersion: deckhouse.io/v1alpha2
  kind: StaticInstance
  metadata:
    name: d8cluster-worker
    labels:
      role: worker
  spec:
    address: "$NODE"
    credentialsRef:
      kind: SSHCredentials
      name: caps
  EOF
  ```

* Make sure all cluster nodes are in the `Ready` status:

  ```console
  $ sudo -i d8 k get no
  NAME               STATUS   ROLES                  AGE    VERSION
  d8cluster          Ready    control-plane,master   30m   v1.34.10
  d8cluster-worker   Ready    worker                 10m   v1.34.10
  ```

  It may take some time for all Deckhouse Platform components to start after the installation completes.

## Configuring the Ingress controller and creating a user

### Installing the ingress controller

Make sure the Kruise controller manager Pod of the [ingress-nginx](/modules/ingress-nginx/) module is running and in the `Running` status. To do this, run the following command on the master node:

```console
$ sudo -i d8 k -n d8-ingress-nginx get po -l app=kruise
NAME                                         READY   STATUS    RESTARTS    AGE
kruise-controller-manager-7dfcbdc549-b4wk7   3/3     Running   0           15m
```

Create the `ingress-nginx-controller.yml` file on the master node containing the Ingress controller configuration:

```yaml
# Ingress NGINX controller parameters.
# https://deckhouse.io/modules/ingress-nginx/cr.html
apiVersion: deckhouse.io/v1
kind: IngressNginxController
metadata:
  name: nginx
spec:
  # The name of the IngressClass served by the Ingress NGINX controller.
  ingressClass: nginx
  # How traffic enters from outside the cluster.
  inlet: HostPort
  hostPort:
    httpPort: 80
    httpsPort: 443
  # Defines which nodes will run the component.
  # You may want to adjust this.
  nodeSelector:
    node-role.kubernetes.io/control-plane: ""
  tolerations:
    - effect: NoSchedule
      key: node-role.kubernetes.io/control-plane
      operator: Exists
```

Apply it by running the following command on the master node:

```bash
sudo -i d8 k create -f $PWD/ingress-nginx-controller.yml
```

Starting the Ingress controller after Deckhouse Platform installation may take some time. Before you proceed, make sure the Ingress controller is running (run the following command on the master node):

<!-- markdownlint-disable MD031 -->
```console
$ sudo -i d8 k -n d8-ingress-nginx get po -l app=controller
NAME                                       READY   STATUS    RESTARTS   AGE
controller-nginx-r6hxc                     3/3     Running   0          5m
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

### Creating a user to access the cluster web-interface

Create the `user.yml` file on the [master node](../glossary.html#master-node) containing the user account, group, and access rights:

```yaml
# Static user data.
# https://deckhouse.io/modules/user-authn/cr.html#user
apiVersion: deckhouse.io/v1
kind: User
metadata:
  name: admin
spec:
  # User email.
  email: admin@deckhouse.io
  # Generate password hash using the following command and replace <PASSWORD_HASH> with the output:
  # echo -n '<PASSWORD>' | htpasswd -BinC 10 "" | cut -d: -f2 | tr -d '\n' | base64 -w0; echo
  password: '<PASSWORD_HASH>'
---
# User group.
# https://deckhouse.io/modules/user-authn/cr.html#group
apiVersion: deckhouse.io/v1alpha1
kind: Group
metadata:
  name: admins
spec:
  name: admins
  members:
  - kind: User
    name: admin
---
# RBAC and authorization settings.
# https://deckhouse.io/modules/user-authz/cr.html#clusterauthorizationrule
apiVersion: deckhouse.io/v1
kind: ClusterAuthorizationRule
metadata:
  name: admin
spec:
  # List of Kubernetes RBAC subjects.
  subjects:
  - kind: Group
    name: admins
  # A predefined access level template.
  accessLevel: SuperAdmin
  # Allow the user to use kubectl port-forward.
  portForwarding: true
```

Apply it by running the following command on the master node:

```bash
sudo -i d8 k create -f $PWD/user.yml
```

## Configuring DNS records

To reach the cluster web UIs, make the hostnames below resolve to the master node’s internal IP address. Names must follow the [`publicDomainTemplate`](../reference/api/global.html#parameters-modules-publicdomaintemplate) you configured (here, `%s.test.local`). Replace `<MASTER_IP>` with the master’s internal IP before running:

```bash
export PUBLIC_IP="<MASTER_IP>"
sudo -E bash -c "cat <<EOF >> /etc/hosts
$PUBLIC_IP api.test.local
$PUBLIC_IP code.test.local
$PUBLIC_IP commander.test.local
$PUBLIC_IP registry.test.local
$PUBLIC_IP console.test.local
$PUBLIC_IP dex.test.local
$PUBLIC_IP documentation.test.local
$PUBLIC_IP grafana.test.local
$PUBLIC_IP hubble.test.local
$PUBLIC_IP istio.test.local
$PUBLIC_IP istio-api-proxy.test.local
$PUBLIC_IP kubeconfig.test.local
$PUBLIC_IP openvpn-admin.test.local
$PUBLIC_IP prometheus.test.local
$PUBLIC_IP status.test.local
$PUBLIC_IP upmeter.test.local
EOF
"
```

To confirm the cluster is healthy, open Grafana (built from `publicDomainTemplate`, e.g. `grafana.test.local` for `%s.test.local`) and sign in with the user you created earlier.

## Next steps

Deckhouse Platform is installed and running. You can use the web UIs to manage the cluster:

* **Deckhouse Console** — cluster and core component management. URL: **console.test.local**. You can download the `d8` CLI from this UI.
* **Documentation** — documentation for the Deckhouse Platform version running in the cluster. URL: **documentation.test.local**.
* **Monitoring** — Grafana [dashboards](../glossary.html#dashboard) shipped with Deckhouse Platform. URL: **grafana.test.local** (Prometheus UI path: **/prometheus/**). More in the [monitoring documentation](../admin/configuration/monitoring/).
* **Status page** — overall Deckhouse Platform and component status. URL: **status.test.local**.
* **Upmeter** — SLA tracking by component and period. URL: **upmeter.test.local**.
* **Production readiness** — follow the [production preparation guide](production.html) before taking real traffic.

### Deploying your first application

* **CI/CD access** — create a ServiceAccount for deployments and grant RBAC to obtain a kubeconfig for automation. See [CI/CD access](../admin/configuration/access/authorization/ci_cd.html) section. URL: **kubeconfig.test.local**.
* **Routing traffic to an app** — create a Service and Ingress. See [Ingress and incoming traffic](../user/network/ingress/) section.
* **Application monitoring** — add annotations `prometheus.deckhouse.io/custom-target: "my-app"` and `prometheus.deckhouse.io/port: "80"` to the Service. See [Application and infrastructure monitoring](../user/monitoring/) section.

### Learn more

More about Deckhouse Platform is in the [documentation](../). For questions, join the community on [Telegram](https://t.me/deckhouse).
