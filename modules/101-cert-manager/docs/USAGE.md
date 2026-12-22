---
title: "The cert-manager module: usage"
---


## An example of provisioning a certificate

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: example-com                          # the name of the certificate; you can use it to view the cert's status
  namespace: default
spec:
  secretName: example-com-tls                # the name of the secret to store a private key and a certificate
  issuerRef:
    kind: ClusterIssuer                      # the link to the certificate "issuer", see more below
    name: letsencrypt
  commonName: example.com                    # the main certificate domain
  dnsNames:                                  # additional domains (At least one DNS Name or IP address is required)
  - www.example.com
  - admin.example.com
```

Here:
* a separate Ingress resource is created for the duration of the challenge (thus, authentication and whitelist of the primary Ingress will not interfere with the process),
* you can issue a single certificate for several Ingress resources (the deletion of the resource based on the `tls-acme` annotation won't affect it in any way),
* you can issue a certificate with multiple DNS names (as in the example above),
* you can validate different domains that are part of the same certificate using different Ingress controllers.

Read more in the [cert-manager documentation](https://cert-manager.io/docs/tutorials/acme/http-validation/).

## Choosing an IngressClass for HTTP-01

If a [ClusterResourceGrantPolicy](/modules/multitenancy-manager/cr.html#clusterresourcegrantpolicy) restricts the choice of IngressClass, select a class available to the project.

For each HTTP-01 solver in a namespaced Issuer, Deckhouse Platform checks `spec.acme.solvers[*].http01.ingress`.
It checks the `ingressClassName` field, the legacy `class` field, and the `kubernetes.io/ingress.class` annotation in `ingressTemplate.metadata.annotations` independently.
This check does not apply to ClusterIssuers.

On creation, Deckhouse Platform rejects an Issuer that references a disallowed class.
On update, you can keep an existing reference unchanged. Moving the same class name to another field or annotation triggers a new check.

Deckhouse Platform leaves omitted fields in the Issuer unset. An empty `http01.ingress` passes the Issuer check.
When cert-manager creates an Ingress for the HTTP-01 Challenge, the Kubernetes API server assigns the cluster default IngressClass if it is configured. If the Ingress has no class, the access check uses `nginx`.
If the project policy disallows that class, Ingress creation and certificate issuance fail.

## Issuing a DNS wildcard certificate using Cloudflare

1. Get the `Global API Key` and `Email Address`:
   * Go to <https://dash.cloudflare.com/profile>.
   * You can find an active `Email Address` at the very top of the page.
   * Click the `View` button at the bottom of the page next to the `Global API Key`.

   You will see the key for interacting with the Cloudflare API (as well as the account email).

2. Edit the [cert-manager module configuration](configuration.html) and add the following parameters:

   ```yaml
   settings:
     cloudflareGlobalAPIKey: APIkey
     cloudflareEmail: some@mail.somedomain
   ```

   or

   ```yaml
   settings:
     cloudflareAPIToken: some-token
     cloudflareEmail: some@mail.somedomain
   ```

   After that, Deckhouse will automatically create ClusterIssuer and Secret for Cloudflare in the `d8-cert-manager` namespace.

   * Configuration with [APIToken](https://cert-manager.io/docs/configuration/acme/dns01/cloudflare/#api-tokens) is more secure and recommended for use.

3. Create a Certificate with validation via Cloudflare. Note that you must specify `cloudflareGlobalAPIKey` and `cloudflareEmail` in Deckhouse beforehand:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: cloudflare
       kind: ClusterIssuer
     commonName: "*.domain.com"
     dnsNames:
     - "*.domain.com"
   ```

4. Create an Ingress:

   ```yaml
   apiVersion: networking.k8s.io/v1
   kind: Ingress
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     ingressClassName: nginx
     rules:
     - host: "*.domain.com"
       http:
         paths:
         - backend:
             service:
               name: svc-web
               port:
                 number: 80
           path: /
     tls:
     - hosts:
       - "*.domain.com"
       secretName: tls-wildcard
   ```

## Issuing a DNS wildcard certificate using Route53

1. Create a user with the appropriate permissions.

   * For this, go to the policy [management page](https://console.aws.amazon.com/iam/home?region=us-east-2#/policies) and create a policy as follows:

     ```json
     {
         "Version": "2012-10-17",
         "Statement": [
             {
                 "Effect": "Allow",
                 "Action": "route53:GetChange",
                 "Resource": "arn:aws:route53:::change/*"
             },
             {
                 "Effect": "Allow",
                 "Action": "route53:ChangeResourceRecordSets",
                 "Resource": "arn:aws:route53:::hostedzone/*"
             },
             {
                 "Effect": "Allow",
                 "Action": "route53:ListHostedZonesByName",
                 "Resource": "*"
             }
         ]
     }
     ```

   * Go to the [user management page](https://console.aws.amazon.com/iam/home?region=us-east-2#/users) and create a user with the above policy.

2. Edit the [cert-manager module configuration](configuration.html) and add the following parameters:

   ```yaml
   settings:
     route53AccessKeyID: <ACCESS_KEY_ID>
     route53SecretAccessKey: <SECRET_ACCESS_KEY>
   ```

   After that, Deckhouse will automatically create ClusterIssuer and Secret for route53 in the `d8-cert-manager` namespace.

3. Create a Certificate with validation via route53. Note that you must specify `route53AccessKeyID` and `route53SecretAccessKey` in Deckhouse beforehand:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: route53
       kind: ClusterIssuer
     commonName: "*.domain.com"
     dnsNames:
     - "*.domain.com"
   ```

## Issuing a DNS wildcard certificate using Google

1. Create a service account with the appropriate role:

   * Go to the [policy management page](https://console.cloud.google.com/iam-admin/serviceaccounts).
   * Select your project.
   * Create a service account with the desired name (e.g., `dns01-solver`).
   * Switch to the service account created.
   * Add a key by clicking the "Add key" button.
   * The `.json` file with the key data will be saved to your computer.
   * Encode the resulting file using the **base64** algorithm:

     ```shell
     base64 project-209317-556c656b81c4.json
     ```

2. Use the resulting **base-64** string for setting the  `cloudDNSServiceAccount` module parameter.

   After that, Deckhouse will automatically create ClusterIssuer and Secret for cloudDNS in the `d8-cert-manager` namespace.

3. Create a Certificate with validation via cloudDNS:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: clouddns
       kind: ClusterIssuer
     dnsNames:
     - "*.domain.com"
   ```

## Issuing a DNS wildcard certificate using Yandex Cloud DNS

To issue a wildcard certificate with DNS-01 validation in Yandex Cloud DNS,
configure the module parameters and create a Certificate that references the `yandex` ClusterIssuer.

{% alert level="warning" %}
If you previously installed the upstream `cert-manager-webhook-yandex` Helm chart manually,
uninstall that chart and delete the cluster-scoped APIService `v1alpha1.acme.cloud.yandex.com`
before enabling the module settings below. The built-in webhook registers the same APIService
name; leaving the manual install in place can break the whole `cert-manager` release or silently
break renewals for an existing custom ClusterIssuer.
{% endalert %}

{% alert level="info" %}
The built-in `yandex` ClusterIssuer uses the production Let's Encrypt directory (same as
Cloudflare, Route53, and CloudDNS issuers in this module). Confirm that the folder ID, service
account role (`dns.editor`), and public DNS zone are correct before creating Certificates, so
failed retries do not consume production rate limits. To validate the setup against staging
first, create a temporary ClusterIssuer that points at
`https://acme-staging-v02.api.letsencrypt.org/directory` and reuses the same webhook solver config.
{% endalert %}

1. Create a [service account](https://yandex.cloud/en/docs/iam/operations/sa/create) in Yandex Cloud and assign the `dns.editor` role (or equivalent) on the folder that contains the public DNS zone.

1. Create an [authorized key](https://yandex.cloud/en/docs/iam/operations/authorized-key/create) for the service account and encode the resulting JSON file with **Base64**:

   ```shell
   base64 authorized_key.json
   ```

1. Set the module parameters:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: cert-manager
   spec:
     version: 1
     enabled: true
     settings:
       yandexFolderID: <FOLDER_ID>
       yandexServiceAccountJSON: <AUTHORIZED_KEY_JSON_BASE64>
   ```

   After that, Deckhouse Kubernetes Platform automatically deploys the Yandex Cloud DNS ACME webhook
   and creates a ClusterIssuer and Secret for Yandex in the `d8-cert-manager` namespace.

   Where:

   - `<FOLDER_ID>`: ID of the Yandex Cloud folder that contains the public DNS zone
   - `<AUTHORIZED_KEY_JSON_BASE64>`: Contents of `authorized_key.json` encoded in Base64

1. Create a Certificate with validation via Yandex Cloud DNS:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: yandex
       kind: ClusterIssuer
     dnsNames:
     - "*.domain.com"
   ```

## Issuing a self-signed certificate

In this case, the entire process is even more straightforward than that of LetsEncrypt. Simply replace the issuer name (`letsencrypt`) with `selfsigned`:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: example-com                          # Name of the certificate; you can use it to view the cert's status.
  namespace: default
spec:
  secretName: example-com-tls                # Name of the secret to store a private key and a certificate.
  issuerRef:
    kind: ClusterIssuer                      # Link to the ClusterIssuer.
    name: selfsigned
  commonName: example.com                    # Main certificate domain.
  dnsNames:                                  # Additional domain certificates. Requires at least a duplicate commonName record.
  - www.example.com
  - admin.example.com
```

{% alert level="info" %}
An example of creating a self-signed certificate manually, without using the `cert-manager`, is available in [FAQ](/products/kubernetes-platform/documentation/v1/user/security/tls.html).
{% endalert %}
