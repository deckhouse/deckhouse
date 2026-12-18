---
title: "Configuring authentication for applications"
description: "Configuring authentication for user applications in Deckhouse Platform. Integration with external authentication providers LDAP, GitLab, GitHub..."
permalink: en/user/access/authentication.html
---

## Overview

Authentication is the process of verifying a user's identity. In Deckhouse Platform, [end-to-end authentication](../../glossary.html#end-to-end-authentication) is implemented, allowing user verification when accessing any Deckhouse Platform interface or cluster resources. Cluster users can also use Deckhouse Platform to enable authentication for their applications.

Depending on the Deckhouse Platform configuration, authentication can use either an internal user database or external authentication providers. Connecting an external provider allows the use of existing credentials (e.g., LDAP, GitLab, GitHub, etc.) for access. It also enables using the same credentials to authenticate in multiple Deckhouse Platform clusters.

From the perspective of a cluster user or an application developer, it does not matter how the Deckhouse Platform administrator configured authentication — the user interface and authentication methods for applications will be the same.

{% alert level="info" %}
To use authentication in Deckhouse Platform, [configuration is required](../../admin/configuration/access/authentication/).
{% endalert %}

## Interface

The authentication interface appears upon the first request to a resource for which authentication is enabled — Deckhouse Platform redirects the user to the authentication page. If the user is already authenticated (e.g., via an external identity provider), Deckhouse Platform will redirect the request back to the original resource, enriched with authentication data. If authentication has not yet occurred, the user will see the authentication interface.

Example of Deckhouse Platform authentication interface:

![Example authentication interface](../../images/user/access/authentication/web-auth-example.png)

The authentication interface allows users to choose an authentication method if multiple methods are configured. If only one external provider is configured, the user is redirected directly to that provider's login page. If [local users](../../admin/configuration/access/authentication/local.html) are defined in Deckhouse Platform, the user will be prompted to enter a username and password.

Example of Deckhouse Platform authentication interface with username and password input:

![Example login/password interface](../../images/user/access/authentication/web-auth-example2.png)

### Sign-in timeout

The system stores temporary sign-in state (a one-time authentication request) for 10 minutes.
If the sign-in does not complete within this time, start again. For example, this can happen if entering credentials at the external provider, waiting for an MFA code, or recovering a forgotten password takes too long.

### Confirming sign-in with a second factor

If an administrator has enabled two-factor authentication (2FA), Dex asks for a code from an authenticator application (TOTP), a security key (WebAuthn), or both after checking the password.
This applies to local users and users of LDAP and Atlassian Crowd. For other providers, the second factor is configured in the identity provider.

Enroll the offered method at your first sign-in. For WebAuthn, use a security key or Touch ID or Windows Hello supported by your browser.
If you can choose a method, select a code or a key. At subsequent sign-ins, Dex offers the last used method first.
If you have enrolled both methods, you can choose the other one. If both are required, enter the code first, then confirm the sign-in with the key.

To add a backup key, confirm the sign-in with an already registered key and click "Add a key" on the sign-in confirmation page.
The administrator limits the number of keys; the default is up to three keys.
If you lose a key, ask the administrator to reset the WebAuthn method: the reset removes all keys from your account.
Enroll a key again at your next sign-in. To switch methods when you have enrolled only one of the offered methods, also contact the administrator.

## Changing and resetting a local user's password

If [local authentication](../../admin/configuration/access/authentication/local.html) is configured in the cluster, a user can change their password on their own.

### Password change required by policy or administrator

During login, Deckhouse Platform may redirect a local user to the password change form if:

- The password complexity does not meet the [configured policy](../../admin/configuration/access/authentication/local.html#configuring-password-policy).
- The password has expired according to the [configured policy](../../admin/configuration/access/authentication/local.html#configuring-password-policy).
- An administrator initiated a forced password change.

The form asks for a new password and its confirmation, and states why the password must be changed. The new password must comply with the cluster password policy.

### Changing the password in the web interface

A local user can change their password in the Deckhouse Platform web interface. At the next sign-in, enter the current password in the sign-in form. Then the password change form opens. Enter a new password and its confirmation. The new password must comply with the cluster password policy. Changing the password does not end your sessions.

The password change is available only for local accounts. If you sign in through LDAP, GitHub, or another external provider, change the password in that system.

### Signing out on all devices

In the Deckhouse Platform web interface, you can sign out on all devices. This ends every session of your account, including the sessions in other applications and the kubeconfig files issued to you. Sign in again to continue working.

## Enabling Authentication in a Web Application

> To enable authentication in an application, authentication must first be configured at the Deckhouse Platform level.

Deckhouse Platform supports two ways of enabling authentication for an application, depending on whether the application is capable of handling authentication requests (i.e., acting as an OIDC client) or not. Both approaches are described below.

### Authentication via proxy (for applications without OIDC support)

Authentication for applications that cannot independently handle authentication requests is implemented via a special proxy server. This proxy handles both authentication and authorization, hiding the details of these processes from the application.

To enable authentication for an application deployed in Deckhouse Platform, follow these steps:

1. Create a [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator) object in the application's namespace.

   After the DexAuthenticator object is created, Deckhouse Platform will automatically deploy a set of components required for authentication:

   - A Deployment with containers running the authentication/authorization proxy and a Redis data store;
   - A Service pointing to the authentication/authorization proxy;
   - If `applicationIngressClassName` is set, an Ingress resource that handles requests at `https://<applicationDomain>/dex-authenticator` and forwards them to the proxy Service;
   - If `gatewayAPI` is set, an HTTPRoute;
   - Secrets required for integration with the Deckhouse Platform authentication system.

   The DexAuthenticator name must be a DNS-1035 label of at most 63 characters: it starts with a lowercase letter and contains only lowercase letters, digits and hyphens. The name is a part of the name of its Service, so a DexAuthenticator with another name cannot be created.

   Example DexAuthenticator manifest:

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: DexAuthenticator
   metadata:
     # Prefix for Dex authenticator pod names.
     # For example, if the name prefix is `app-name`, pods will be named like `app-name-dex-authenticator-7f698684c8-c5cjg`.
     name: app-name
     # Namespace where Dex authenticator will be deployed.
     namespace: app-ns
   spec:
     # Domain name of your application. Requests to this domain will be redirected to Dex for authentication.
     applicationDomain: "app-name.kube.my-domain.com"
     # Whether to send an `Authorization: Bearer` header to the application. Useful with NGINX's auth_request.
     # If sendAuthorizationHeader is true, add Authorization to the nginx.ingress.kubernetes.io/auth-response-headers annotation of the application's Ingress or to the alb.network.deckhouse.io/auth-response-headers annotation of its HTTPRoute.
     sendAuthorizationHeader: false
     # Name of the Secret containing the TLS certificate.
     applicationIngressCertificateSecretName: "ingress-tls"
     # Name of the Ingress class to use for the Ingress resource created for the Dex authenticator.
     applicationIngressClassName: "nginx"
     # Duration for which the user session remains active.
     keepUsersLoggedInFor: "720h"
     # List of groups whose users are allowed to authenticate.
     allowedGroups:
     - everyone
     - admins
     # List of IP addresses and CIDRs allowed to authenticate.
     whitelistSourceRanges:
     - 1.1.1.1/32
     - 192.168.0.0/24
   ```

   Note the following capabilities when configuring authentication:

   - The `applicationDomain` parameter in the DexAuthenticator defines the main domain of the application. Additional domains can be specified via the `additionalApplications.domain` parameter.
   - The `whitelistSourceRanges` and `additionalApplications.whitelistSourceRanges` parameters allow you to restrict authentication access to a specific list of IP addresses. The limit applies to the `/dex-authenticator` endpoints. To restrict access to the application itself, or to let some networks in without authentication, use the `nginx.ingress.kubernetes.io/whitelist-source-range` and `nginx.ingress.kubernetes.io/satisfy` annotations of the application's Ingress.

     Refer to the [Authorization](../../admin/configuration/access/authorization/) section for information about configuring authorization.

1. Add the following annotations to the application's Ingress resource:

   - `nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in`
   - `nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email`
   - `nginx.ingress.kubernetes.io/auth-url: https://<NAME>-dex-authenticator.<NS>.svc.<CLUSTER_DOMAIN>/dex-authenticator/auth`

     Where:

     - `<NAME>` is the value of `metadata.name` from the DexAuthenticator;
     - `<NS>` is the value of `metadata.namespace` from the DexAuthenticator;
     - `<CLUSTER_DOMAIN>` is the cluster domain (defined in the [`network.clusterDomain`](/modules/control-plane-manager/configuration.html#parameters-network-clusterdomain) parameter of the `control-plane-manager` module, by default it is `cluster.local`).

        Example (for a DexAuthenticator named `app-name` in namespace `app-ns`):

        ```yaml
        annotations:
          nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in
          nginx.ingress.kubernetes.io/auth-url: https://app-name-dex-authenticator.app-ns.svc.cluster.local/dex-authenticator/auth
          nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email
        ```

{% alert level="warning" %}
When setting `sendAuthorizationHeader: true`, list all necessary headers in the `nginx.ingress.kubernetes.io/auth-response-headers` annotation of the Ingress, since the `Authorization` header is not transmitted by default:

```yaml
nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email,Authorization
```

{% endalert %}

### Authentication for applications with OIDC support

Applications that can handle authentication requests on their own and act as OIDC clients can directly integrate with the Deckhouse Platform authentication system. In this case, the application independently redirects the user to the login page and processes the received OIDC tokens.

To enable authentication for such an application, follow these steps:

1. Create a [DexClient](/modules/user-authn/cr.html#dexclient) object in the application's namespace.

   After the DexClient object is created, Deckhouse will perform the following:

   - An OIDC client will be registered in the Deckhouse Platform authentication system with an identifier (`clientID`) in the format:  
     `dex-client-<NAME>@<NAMESPACE>`  
     where `<NAME>` and `<NAMESPACE>` are `metadata.name` and `metadata.namespace` from the DexClient resource;
   - A `clientSecret` will be automatically generated and saved in a Kubernetes Secret named `dex-client-<NAME>` in the same namespace;
   - You can then use the generated `clientID` and `clientSecret` to configure OIDC support in your application.

1. Specify the allowed redirect URIs.  
   These URIs define where the provider (Dex) can redirect the user after successful authentication.

1. Restrict access by groups or emails, if needed.  
   Use the `allowedGroups` and `allowedEmails` parameters to specify which user groups and users are allowed to authenticate via this client.

1. (Optional) Define trusted peers.  
   Use the `trustedPeers` parameter to allow authentication delegation between applications.

   Example of a DexClient object:

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: DexClient
   metadata:
     name: myname
     namespace: mynamespace
   spec:
     redirectURIs:
     - https://app.example.com/callback
     - https://app.example.com/callback-reserve
     allowedGroups:
     - Everyone
     - admins
     trustedPeers:
     - opendistro-sibling
   ```

1. Retrieve the `clientSecret`.  
   The secret will be automatically created:

   ```yaml
   apiVersion: v1
   kind: Secret
   metadata:
     name: dex-client-myname
     namespace: mynamespace
   type: Opaque
   data:
     clientSecret: c2VjcmV0
   ```

1. Configure your application as an OIDC client.
   Use the `clientID`, `clientSecret`, and `redirectURIs`, along with the Dex provider URL.  
   You can get the Dex URL (`https://dex.<publicDomainTemplate>`) using the following command:

   ```console
   d8 k -n d8-user-authn get ingress dex -o jsonpath="{.spec.rules[*].host}"
   ```

In the authorization code flow, Dex accepts only the `S256` method of Proof Key for Code Exchange (PKCE).
If your application sends `code_challenge`, set `code_challenge_method=S256`.
With `plain` or no `code_challenge_method`, Dex redirects to the application's redirect URI with the `invalid_request` error and the message `Unsupported PKCE challenge method`.
PKCE is optional: an application without `code_challenge` authenticates without it.
This restriction does not apply to the device flow (`/device/code`).

### Limiting application providers

By default, the sign-in page of an application offers every DexProvider of the cluster and the built-in users ([User](/modules/user-authn/cr.html#user)). To offer only some of them, list their names in `spec.allowedProviders` of the [DexClient](/modules/user-authn/cr.html#dexclient-v1-spec-allowedproviders) or the [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator-v1-spec-allowedproviders). The name of a DexProvider is its `metadata.name`. The built-in users are `local`.

The following DexAuthenticator lets users sign in to the application only through the `corp-ldap` provider and as built-in users:

```yaml
apiVersion: deckhouse.io/v1
kind: DexAuthenticator
metadata:
  name: admin-panel
  namespace: team
spec:
  applicationDomain: panel.example.com
  applicationIngressClassName: nginx
  allowedProviders:
    - corp-ldap
    - local
```

Dex hides the other providers on the sign-in page and refuses a sign-in through them even when the user opens the address of the provider directly. If the list holds one provider, the user goes straight to it, without the choice page. Dex also checks the provider at every refresh-token request and token exchange of the application, so a token issued through a provider that is no longer in the list stops refreshing, and its user has to sign in again.

The list works together with the other limits: `allowedEmails` and `allowedGroups` of the application, and `allowedIdentities` of the provider. A user has to pass all of them. An empty or missing list allows every provider.
`trustedPeers` is the exception. A peer client can ask for a token whose audience is this client through a provider the peer itself allows, and this client's `allowedProviders` is not checked for that token. The same exception applies to `allowedEmails` and `allowedGroups`.

The users who signed in to the application through a provider that left the list have to sign in again even if the provider is added back. With [`sessions.enabled`](/modules/user-authn/configuration.html#parameters-sessions-enabled), Dex keeps the browser session of such a user. Once the provider is back in the list, the user can be signed in by that session without entering the credentials until the session ends.

A name that matches no DexProvider is accepted with a warning. Nobody can sign in through it until the provider is created. Therefore a DexAuthenticator or DexClient applied before its provider by a GitOps tool does not fail.
