---
title: "Accessing the Kubernetes API via load balancer"
permalink: en/admin/configuration/access/authentication/k8s-api-lb.html
description: "Configure authenticated access to Kubernetes API through load balancer in Deckhouse Platform. Secure kubectl access via Ingress controller with authentication."
---

Deckhouse Platform allows using authentication when accessing the Kubernetes API. In this case, a user can generate a `kubectl` configuration via the [Deckhouse web UI](../../../../glossary.html#web-ui) to securely access the Kubernetes API through a traffic balancer ([Ingress controller](../../../../glossary.html#ingress-controller)).

Before configuring access, enable the [`user-authn`](/modules/user-authn/) and [`ingress-nginx`](/modules/ingress-nginx/) modules, configure an Ingress controller, and set the [service domain template](../../../../reference/api/global.html#parameters-modules-publicdomaintemplate).

To configure access, follow these steps:

1. Enable Kubernetes API publishing by setting the [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) parameter of the `control-plane-manager` module to `true`.

   Example module configuration:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: control-plane-manager
   spec:
     enabled: true
     version: 3
     settings:
       apiserver:
         publishAPI:
           ingress:
             enabled: true
   ```

1. Open the [Deckhouse web UI](../../../../user/web/ui.html). The `user-authn` module adds the published API endpoint to the kubeconfig connection options when the [`apiserver.publishAPI.ingress.addKubeconfigGeneratorEntry`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-addkubeconfiggeneratorentry) parameter of the `control-plane-manager` module is set to `true`. This parameter is enabled by default.

1. Generate the `kubectl` configuration.  
   The web UI provides a set of commands to configure `kubectl`.  
   These commands can be copied and pasted into the terminal.  
   Authentication will be performed using an OIDC token issued by Dex.  
   If the provider supports session renewal, the configuration will include a `refresh token`, allowing access to be extended without re-authentication.

1. Configure additional API access points.  
   In the [`user-authn` module configuration](/modules/user-authn/configuration.html#parameters-kubeconfiggenerator), you can specify additional connection points (kube-apiserver), each with its own description and CA certificates.  
   This may be useful if the cluster is accessible through different networks — for example, via VPN or public IP:

   ```yaml
   settings:
     kubeconfigGenerator:
     - id: direct
       masterURI: https://159.89.5.247:6443
       description: "Direct access to kubernetes API"
     - id: second
       masterURI: https://5.6.7.8:6443
       description: "Second access to kubernetes API"
   ```

## How API access protection works in Kubernetes

In Deckhouse Platform, you can safely expose the Kubernetes API externally using an Ingress controller or Gateway API while maintaining access control (for more information on how to expose the Kubernetes API, see [the `control-plane-manager` module documentation](/modules/control-plane-manager/#exposing-the-kubernetes-api)).
API exposure is configured via the [`control-plane-manager`](/modules/control-plane-manager/) module, while authentication is handled via the [`user-authn`](/modules/user-authn/) module. You can configure:

- A list of trusted IP addresses or networks allowed to access the API.
- The Ingress controller through which access will be provided.

To configure:

1. Enable API publishing as shown in the example above.
1. Configure access restrictions. In the [`control-plane-manager` module configuration](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress), you can specify:
   - A list of IP addresses or networks allowed to access ([`apiserver.publishAPI.ingress.whitelistSourceRanges`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-whitelistsourceranges)).
   - The Ingress controller to be used for publishing ([`apiserver.publishAPI.ingress.ingressClass`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-ingressclass)).
1. Use the [Deckhouse web UI](../../../../user/web/ui.html).  
   Users will be able to securely access the API using the kubeconfig generated there.  
   This kubeconfig will include the OIDC token and the Ingress connection settings.

Certificates for the published API are configured with the [`apiserver.publishAPI.ingress.https`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-https) parameter of the `control-plane-manager` module. The default mode is `SelfSigned`.

The JWT authenticator for Dex does not depend on API publishing. It is enabled together with the [`user-authn`](/modules/user-authn/) module: using the [`control-plane-manager`](/modules/control-plane-manager/) module, Deckhouse Platform passes kube-apiserver an AuthenticationConfiguration with a JWT authenticator for Dex.

## Access using Basic Authentication (LDAP)

In addition to OIDC, you can configure direct access to the API using Basic Authentication (username and password). In this case, credentials are verified against LDAP-compatible directory service.

To configure:

1. Enable API publishing (the [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) parameter of the `control-plane-manager` module).
1. Configure an LDAP provider in the `user-authn` module and enable the [`enableBasicAuth: true`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-enablebasicauth) option.

{% alert level="warning" %}
Only one provider in the cluster can have [`enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-enablebasicauth) enabled.
{% endalert %}

Basic Authentication is also available for Crowd and OIDC providers. Enable it with [`crowd.enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-crowd-enablebasicauth) or [`oidc.enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-oidc-enablebasicauth). Through an LDAP provider, Basic Authentication goes through Dex and keeps the [identity limits of the provider](external-authentication-providers.html#limiting-the-identities-of-a-provider). Through a Crowd or OIDC provider, it bypasses these limits, so only a SuperAdmin can enable it.

After this, users can configure their `kubeconfig` by specifying their LDAP username and password:

```yaml
apiVersion: v1
kind: Config
clusters:
- name: my-cluster
  cluster:
    server: https://api.example.com
    # Path to CA certificate or insecure-skip-tls-verify: true
    certificate-authority: /path/to/ca.crt
users:
- name: ldap-user
  user:
    username: janedoe@example.com
    password: userpassword
contexts:
- name: default
  context:
    cluster: my-cluster
    user: ldap-user
current-context: default
```

## Kerberos (SPNEGO) SSO for LDAP

Dex supports passwordless Kerberos (SPNEGO) flow for the LDAP connector. The mechanism works as follows:

1. The browser, trusting the Dex host, sends `Authorization: Negotiate …`.
1. Dex validates the Kerberos ticket against the keytab and skips the login/password input form.
1. Dex matches the principal with the LDAP name, retrieves the groups, and completes the OIDC flow.

{% alert level="info" %}
To configure Kerberos (SPNEGO) SSO, LDAP must have an account with read-only privileges (service account). For more information on configuration, see the section [LDAP Integration](external-authentication-providers.html#ldap-integration).
{% endalert %}

Enabling Kerberos (SPNEGO) SSO for LDAP:

1. In AD/KDC, create/provision an SPN `HTTP/<DEX_FQDN>` for a service account and generate a keytab.
1. In the cluster, create a Secret in the `d8-user-authn` namespace with the `krb5.keytab` data key.
1. In the LDAP DexProvider resource, enable `spec.ldap.kerberos`:
   - `enabled: true`
   - `keytabSecretName: <secret name>`
   - optional: `expectedRealm`, `usernameFromPrincipal`, `fallbackToPassword`

Dex will mount the keytab automatically and start accepting SPNEGO. A server‑side `krb5.conf` is not required — tickets are validated using the keytab.

The principal mapped to the username is compared against all attributes in `userSearch.usernames`, or against `userSearch.username` if that parameter is set.
With `usernameFromPrincipal: UserPrincipalName`, the compared value is `user@REALM`; with `Localpart` or `SAMAccountName`, it is the part before `@`.
List only attributes whose values are unique in the directory and match the `usernameFromPrincipal` setting.
If the value matches multiple entries, SSO fails with `multiple results`.
If the value matches only another user's entry, the sign-in uses that user's identity: Kerberos authentication does not check a password.
For the configuration procedure, see [Signing in with multiple LDAP attributes](external-authentication-providers.html#signing-in-with-multiple-ldap-attributes).

Example of configuring SSO via Kerberos (SPNEGO) for LDAP (extension of the LDAP provider specification):

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: active-directory
spec:
  type: LDAP
  displayName: Active Directory
  ldap:
    host: ad.example.com:636
    bindDN: cn=dex-readonly,cn=users,dc=example,dc=com
    bindPW: <PASSWORD>
    userSearch:
      baseDN: cn=Users,dc=example,dc=com
      username: sAMAccountName
      idAttr: uid
      emailAttr: mail
      nameAttr: cn
    groupSearch:
      baseDN: cn=Users,dc=example,dc=com
      nameAttr: cn
      userMatchers:
      - userAttr: uid
        groupAttr: memberUid
    kerberos:
      enabled: true
      keytabSecretName: dex-kerberos-keytab   # Secret in d8-user-authn with key 'krb5.keytab'.
      expectedRealm: EXAMPLE.COM              # Optional, case-insensitive match.
      usernameFromPrincipal: SAMAccountName   # Localpart|SAMAccountName|UserPrincipalName.
      fallbackToPassword: false               # The default is false; if true, a login/password form is rendered when the `Authorization: Negotiate` header is missing or invalid.
```

Notes:

- The Secret `dex-kerberos-keytab` must exist in the `d8-user-authn` namespace and have a data key named exactly `krb5.keytab`.
- A single Dex Pod can serve multiple LDAP+Kerberos providers. Each provider mounts its own keytab; a shared `krb5.conf` is not required (Dex validates tickets offline using the keytab).
- A DexProvider with `enabled: true` in `spec.ldap.kerberos` must have `keytabSecretName` set, otherwise the object is rejected when saved. To turn Kerberos off and keep its settings, set `enabled: false`.
