---
title: "Integration with external authentication providers"
permalink: en/admin/configuration/access/authentication/external-authentication-providers.html
description: "Integrate Deckhouse Platform with external authentication providers including LDAP, OIDC, GitHub, GitLab, Atlassian Crowd, and Bitbucket. Step-by-step configuration guide."
---

Connecting an external authentication provider allows you to use a single set of credentials to access multiple clusters and simultaneously work with multiple providers.

Deckhouse Platform supports integration with the following external authentication providers and protocols:

- [LDAP (for example, Active Directory)](#ldap-integration);
- [OIDC (for example, Okta, Keycloak, Gluu, Blitz Identity Provider)](#oidc-openid-connect-integration);
- [SAML 2.0](#saml-20-integration);
- [GitHub integration](#github-integration);
- [GitLab integration](#gitlab-integration);
- [Atlassian Crowd integration](#atlassiancrowd-integration);
- [Bitbucket Cloud integration](#bitbucketcloud-integration).

{% alert level="info" %}
Configure the password policy for external users in the identity provider.
For LDAP and Atlassian Crowd users, Deckhouse Platform also supports [two-factor authentication](local.html#configuring-two-factor-authentication-2fa) through Dex.
{% endalert %}

## General integration workflow

{% alert level="info" %}
The [`allowedGroups`](/modules/user-authn/cr.html#dexprovider-v1-spec-oidc-allowedgroups) parameter in the DexProvider resource allows you to restrict login access to users who belong to specific groups.  
If the `allowedGroups` list is specified, the user **must** be a member of at least one of these groups — otherwise, authentication will be considered unsuccessful.  
If the parameter is not specified, no group-based filtering will be applied.
{% endalert %}

1. Create an OAuth application in the authentication provider:
   - Set the redirect URI to `https://dex.<publicDomainTemplate>/callback`.
   - Obtain the `clientID` and `clientSecret`.

   > **Important**: When specifying the redirect URI, substitute the actual value of `publicDomainTemplate` without `%s`.  
   > For example, if `publicDomainTemplate: '%s.sandbox1.deckhouse-docs.flant.com'`, the actual URI would be:  
   > `https://dex.sandbox1.deckhouse-docs.flant.com/callback`.
   >
   > To retrieve the Dex address (URI), run:
   >
   > ```console
   > d8 k -n d8-user-authn get ingress dex -o jsonpath="{.spec.rules[*].host}"
   > ```

1. Create a [DexProvider](/modules/user-authn/cr.html#dexprovider) resource tailored to the specifics of your selected identity provider.

1. Enable the [`user-authn`](/modules/user-authn/) module (if it is currently disabled).

   This can be done either via the Deckhouse admin web interface or through the CLI.  
   Below is an example using the [Deckhouse CLI](/products/kubernetes-platform/documentation/v1/cli/d8/) (requires kubectl context configured to access the cluster):

   Check the module status:

   ```shell
   d8 k get module user-authn
   ```

   Example output:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME         STAGE   SOURCE     PHASE       ENABLED   READY
   user-authn           Embedded   Available   True      True
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Enable the module via CL:

   ```shell
   d8 system module enable user-authn
   ```

1. Configure the [`user-authn`](/modules/user-authn/) module.

   - Open the `user-authn` module settings (create a ModuleConfig resource named `user-authn` if it doesn't exist):

     ```shell
     d8 k edit mc user-authn
     ```

   - Specify the required module parameters in the `spec.settings` section.
     For more details about the `user-authn` module settings, refer to the [module reference](/modules/user-authn/).

     Example `user-authn` configuration:

     ```yaml
     apiVersion: deckhouse.io/v1alpha1
     kind: ModuleConfig
     metadata:
       name: user-authn
     spec:
       version: 3
       enabled: true
       settings:
         kubeconfigGenerator:
         - id: direct
           masterURI: https://159.89.5.247:6443
           description: "Direct access to kubernetes API"
     ```

   - To publish the Kubernetes API via an [Ingress controller](../../../../glossary.html#ingress-controller) or Gateway API, enable the [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) parameter in the `control-plane-manager` module settings:

     ```yaml
     apiVersion: deckhouse.io/v1alpha1
     kind: ModuleConfig
     metadata:
       name: control-plane-manager
     spec:
       version: 3
       enabled: true
       settings:
         apiserver:
           publishAPI:
             ingress:
               enabled: true
     ```

   For more information on how to expose the Kubernetes API, see [the `control-plane-manager` module documentation](/modules/control-plane-manager/#exposing-the-kubernetes-api).

After setting up integration in the cluster with an external authentication provider, authentication through it will become possible in the platform's web interfaces. Information on setting up authentication for user applications can be found in the section [Usage → IAM → Authentication](../../../../user/access/authentication.html).

### Limiting the identities of a provider

A user who signs in through a DexProvider gets the email and the groups that the identity provider reports. The email is the Kubernetes username. As a result, users of the provider receive all permissions already granted in the cluster to those email addresses and groups.

To restrict the identities a provider can assert, use the [`spec.allowedIdentities`](/modules/user-authn/cr.html#dexprovider-v1-spec-allowedidentities) parameter:

- `emails` and `emailDomains` describe the emails that the provider may assert. Dex refuses sign-in for any other email.
- `groups` describes the group names that the provider may assert. Dex keeps only the listed groups in the token and refuses sign-in if none is left.

The limits apply to every provider type, in addition to the group filters of the type, such as `oidc.allowedGroups`, `gitlab.groups` or `crowd.groups`. Group names are compared exactly. Nesting of Group objects does not extend the list.

Dex checks the limits at sign-in, at every refresh-token request and at Basic Authentication to the API server through an LDAP provider. Dex revokes refresh tokens for identities that no longer satisfy the limits, so narrowing the limits ends the existing sessions of the excluded users. For a Crowd or OIDC provider, basic-auth-proxy checks the credentials with the provider directly, so the limits do not apply to Basic Authentication.

The same limits define who can create or change the provider: you must be able to assign every role already granted to the emails and groups that the provider can report. Only a SuperAdmin can create or change a provider without an email limit. A Crowd or OIDC provider with `enableBasicAuth: true` counts as a provider without an email limit, so only a SuperAdmin can create it or turn on `enableBasicAuth` in it.

Example of a provider limited by an email domain and a group:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: contractors
spec:
  type: OIDC
  displayName: Contractors
  oidc:
    issuer: https://idp.contractor.example
    clientID: dex
    clientSecret: secret
  allowedIdentities:
    emailDomains: [contractor.example]
    groups: [contractors]
```

The following changes are not checked: changing `clientSecret` or `bindPW`, changing `displayName`, disabling the provider, narrowing the limits, reapplying the same manifest, and deleting the provider. Any other change is checked as connecting a new provider, including enabling a disabled provider.

If the check fails, the error lists the roles that the provider could receive, for example:

```text
dexproviders.deckhouse.io "corp": the provider can assert identities that already carry roles [user-authz:super-admin]; the requester's can-assign range is basic<=ClusterAdmin and does not cover them. Narrow spec.allowedIdentities (emails, emailDomains, groups) or ask a SuperAdmin
```

### Prefixing provider groups

The cluster determines the groups a provider reports by their names, so a rule for the group `admins` applies to every member of any group with that name. When two providers report a group of the same name, for example an LDAP directory and GitLab, the members of both get the rights of the rule.

The [`spec.groupPrefix`](/modules/user-authn/cr.html#dexprovider-v1-spec-groupprefix) field of a DexProvider puts a prefix in front of every group the provider asserts, regardless of its type. With `groupPrefix: corp-ldap:`, the group `admins` of the directory is `corp-ldap:admins` in the tokens, in the rules (the subjects of the AuthorizationRule objects) and in the `allowedGroups` of DexClient and DexAuthenticator.
A prefix keeps the groups of the providers apart only when every provider that can emit such names has its own prefix. A provider without a prefix passes the group names as they are (OIDC, a GitHub team named `org:team`, GitLab, SAML and the local groups) and can emit a name that starts with the prefix. When the rules rely on prefixed groups, set a prefix on every provider.

The following provider prefixes the groups of an LDAP directory with `corp-ldap:`:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: corp-ldap
spec:
  type: LDAP
  displayName: Corp
  groupPrefix: "corp-ldap:"
  allowedIdentities:
    groups:
      - "corp-ldap:admins"
      - "corp-ldap:developers"
  ldap:
    host: ldap.example.com:636
    userSearch:
      baseDN: ou=people,dc=example,dc=com
      username: mail
      idAttr: DN
      emailAttr: mail
```

When configuring a prefix, observe the following rules:

* There is no prefix by default. The prefix renames the groups, and the rules written for the old names stop applying to the users of the provider and so would lock them out. An existing provider takes the prefix only when you set it. Rewrite the rules first, then set the prefix.
* Rewrite the subjects of ClusterAuthorizationRule and AuthorizationRule, the groups of ClusterRoleBinding and RoleBinding, `auth.allowedUserGroups` in the ModuleConfig of `openvpn`, `documentation`, `istio`, `cilium-hubble` and `deckhouse-tools` (those modules render a DexAuthenticator from the setting), `allowedIdentities.groups` of the DexProvider and `allowedGroups` of DexAuthenticator and DexClient.
* After the prefix is set or changed, the users of the provider sign in again, and the new tokens carry the prefix.
* The access and ID tokens already issued keep the old names only until they expire. A rule that still names a group without the prefix, including a `cluster-admin` rule, stops matching as soon as those tokens are gone.
* A token that a Dex pod still running the old configuration issues later than 30 minutes after the change can keep the old names. The rules rewritten for the prefix do not match them.
* The lists that name the groups of Dex take the names with the prefix: `allowedIdentities.groups` of the provider, and `allowedGroups` of a DexClient or a DexAuthenticator. Every name in `allowedIdentities.groups` must start with `groupPrefix`, otherwise the API refuses the manifest, because Dex adds the prefix before it compares.
* The group settings of the provider type (for example, `oidc.allowedGroups`, `gitlab.groups`, `crowd.groups` and `ldap.groupSearch`) are about the groups of the identity provider and take its names, without the prefix.
* A group that already starts with the prefix keeps its name.
* The prefix ends with a colon, as in `corp-ldap:`, and differs from the prefix of every other DexProvider and from the group prefixes of every TokenExchangeProvider. Neither of two prefixes may start with the other. The admission webhooks refuse a prefix that breaks this, whichever of the objects is created or changed last.
* The prefix cannot start with `system:`, which the Kubernetes API server reserves, or with `peering:`, which is reserved for the ServiceAccounts of the `d8-peering` namespace. It cannot be set together with `enableBasicAuth` of an `OIDC` or `Crowd` provider, because basic-auth-proxy checks the credentials with such a provider directly and passes its groups as they are, so the prefix would not apply to them. Basic Authentication of an `LDAP` provider goes through Dex and gets the prefix.
* With a prefix, the provider can assert only groups that start with it. When checking who can create or modify the provider, only roles granted to groups with this prefix are considered among group-based grants. See [Limiting the identities of a provider](#limiting-the-identities-of-a-provider).

### Users of a deleted provider

If you delete a DexProvider and recreate it with the same name within 30 days, its users retain their second factors and locks.
If you recreate the provider later, a user who has not signed in for 30 days and whose data has been deleted must enroll a second factor again.
An account with an active lock retains the lock and its second factor until the lock expires.

### Checking provider connectivity

The `user-authn` controller checks the connectivity of every enabled [DexProvider](/modules/user-authn/cr.html#dexprovider) and every [TokenExchangeProvider](/modules/user-authn/cr.html#tokenexchangeprovider). For each DexProvider and TokenExchangeProvider check, it creates a [DexProviderCheck](/modules/user-authn/cr.html#dexprovidercheck) and writes the result to its `status`. The check runs again every hour and after every change of the provider. The provider page in the [Deckhouse Platform web UI](../../../../glossary.html#web-ui) shows the result, and its "Check connection" action runs the check again.

The DexProvider check is performed to verify that:

- the DexProvider exists and is enabled;
- the Dex discovery endpoint inside the cluster is reachable;
- the external provider endpoint is reachable.

For OIDC providers, the discovery document and JWKS are also read. For LDAP providers, TCP/TLS/StartTLS reachability is checked and, if Kerberos is enabled, the presence of the keytab Secret. The check also verifies that the provider accepts the client or service account credentials (GitHub, GitLab, Bitbucket Cloud, Crowd, OIDC, bind in LDAP) and warns about disabled TLS verification and certificates that expire soon. The check does not perform a full sign-in flow and does not check the password of a test user.

The TokenExchangeProvider check is performed to verify that the provider is ready (its `Ready` condition) and that Dex is reachable. If the keys are read from the discovery document, it also verifies that:

- the discovery document can be read over TLS with the certificate authority (CA) certificate from `spec.keys.discovery.caData` and the system roots;
- the issuer in the document equals `spec.issuer`;
- the key set (`jwks_uri`) is served over HTTPS and holds at least one key.

The DexProviderCheck containing the results of a DexProvider check has the same name as the provider. To view the results, run:

```shell
d8 k get dexproviderchecks github -o yaml
```

The DexProviderCheck containing the results of a TokenExchangeProvider check is named `tokenexchangeprovider.<NAME>`, where `<NAME>` is the provider name. To view the results, run:

```shell
d8 k get dexproviderchecks tokenexchangeprovider.gitlab-ci -o yaml
```

To run the check again, delete the DexProviderCheck. The controller creates it again in 30 seconds and runs it. To run the check at once, create the DexProviderCheck yourself within these 30 seconds, under the same name:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProviderCheck
metadata:
  name: github
spec:
  providerName: github
  initiatorType: Admin
```

For a TokenExchangeProvider, also set `providerKind: TokenExchangeProvider`:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProviderCheck
metadata:
  name: tokenexchangeprovider.gitlab-ci
spec:
  providerName: gitlab-ci
  providerKind: TokenExchangeProvider
  initiatorType: Admin
```

Changing a DexProviderCheck that exists, for example with `d8 k apply`, does not run the check again. The controller deletes a check with another name. It does not check a disabled DexProvider.

### Diagnosing expired sign-in requests

In the Dex log, `reason: login_expired` means that a sign-in request has expired, has already completed, or cannot be found, including when `state` is submitted again.
Instead of the client and user, this entry contains the request path in `path` and the provider ID in `connector_id` if the path includes it.
A sign-in must complete within 10 minutes. Ask the user to [start signing in again](../../../../user/access/authentication.html#sign-in-timeout).

### OIDC (OpenID Connect) integration

Authentication via an OIDC provider requires registering a client (or creating an application). Follow your provider's documentation to do this (e.g., [Okta](https://help.okta.com/en-us/Content/Topics/Apps/Apps_App_Integration_Wizard_OIDC.htm), [Keycloak](https://www.keycloak.org/docs/latest/server_admin/index.html#proc-creating-oidc-client_server_administration_guide), [Gluu](https://gluu.org/docs/gluu-server/4.4/admin-guide/openid-connect/#manual-client-registration), or [Blitz](https://docs.identityblitz.ru/latest/integration-guide/oidc-app-enrollment.html)).

Specify the `clientID` and `clientSecret` obtained during setup in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource.

{% alert level="info" %}
When registering an application with any OIDC provider, you must specify a redirect URI.  
For integration with DexProvider, use the following format: `https://dex.<publicDomainTemplate>/callback`, where [`publicDomainTemplate`](../../../../reference/api/global.html#parameters-modules-publicdomaintemplate) is the [DNS name template](../../../../glossary.html#public-domain-template) of your cluster as defined in the `global` module.
{% endalert %}

{% alert level="info" %}
To ensure proper token revocation on logout and to force re-authentication, set the `promptType` parameter to `login`.  
This guarantees that the user will be prompted to re-enter credentials during subsequent logins.
{% endalert %}

To configure fine-grained access control for users in applications:

- Add the `allowedUserGroups` parameter to the ModuleConfig of the target application.
- Assign the appropriate groups to the user, using identical group names on both the provider and Deckhouse sides.

#### Keycloak

During Keycloak configuration, select the appropriate `realm`, add a user in the [Users](https://www.keycloak.org/docs/latest/server_admin/index.html#assembly-managing-users_server_administration_guide) section, and create a client in the [Clients](https://www.keycloak.org/docs/latest/server_admin/index.html#proc-creating-oidc-client_server_administration_guide) section with [authentication](https://www.keycloak.org/docs/latest/server_admin/index.html#capability-config) enabled, which is required to generate a `clientSecret`. Then follow these steps:

1. In the [Client scopes](https://www.keycloak.org/docs/latest/server_admin/#_client_scopes) section, create a `scope` named `groups` and assign it a mapper `Group Membership` ("Client scopes" → "Client scope details" → "Mappers" → "Configure a new mapper"). Set values of "Name" and "Token Claim Name" as `groups` and turn off "Full group path".
1. In the previously created client, add this `scope` in the [Client scopes tab](https://www.keycloak.org/docs/latest/server_admin/#_client_scopes_linking) ("Clients" → "Client details" → "Client Scopes" → "Add client scope").
1. In the "Valid redirect URIs", "Valid post logout redirect URIs", and "Web origins" fields in the [client configuration](https://www.keycloak.org/docs/latest/server_admin/#general-settings), specify `https://dex.<publicDomainTemplate>/*`, where `publicDomainTemplate` is the [cluster DNS name template](../../../../reference/api/global.html#parameters-modules-publicdomaintemplate) defined in the `global` module.

Example provider configuration for Keycloak integration:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: keycloak
spec:
  type: OIDC
  displayName: My Company Keycloak
  oidc:
    issuer: https://keycloak.my-company.com/realms/myrealm # Use your realm name
    clientID: plainstring
    clientSecret: plainstring
    insecureSkipEmailVerified: true
    getUserInfo: true
    scopes:
      - openid
      - profile
      - email
      - groups
```

If email verification is not enabled in Keycloak, to properly use it as an identity provider, adjust the [`Client Scopes`](https://www.keycloak.org/docs/latest/server_admin/#_client_scopes_linking) settings in one of the following ways:

- Delete the `Email verified` mapping ("Client Scopes" → "Email" → "Mappers").
  This is required for proper processing of the [`insecureSkipEmailVerified`](/modules/user-authn/cr.html#dexprovider-v1-spec-oidc-insecureskipemailverified) field when it's set to `true` and for correct permission assignment to users with unverified emails.

- If you can't modify or delete the `Email verified` mapping, create a new Client Scope named `email_dkp` (or any other name) and add two mappings:
  - `email`: "Client Scopes" → `email_dkp` → "Add mapper" → "From predefined mappers" → `email`.
  - `email verified`: "Client Scopes" → `email_dkp` → "Add mapper" → "By configuration" → "Hardcoded claim". Specify the following fields:
    - "Name": `email verified`
    - "Token Claim Name": `emailVerified`
    - "Claim value": `true`
    - "Claim JSON Type": `boolean`

  After that, in the client registered for the Deckhouse Platform cluster in "Clients", change `Client scopes` from `email` to `email_dkp`.

  In the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource, specify `insecureSkipEmailVerified: true` and in the `.spec.oidc.scopes` field, change the Client Scope name to `email_dkp` following the example:
  
  ```yaml
  scopes:
   - openid
   - profile
   - email_dkp
   - groups
  ```

{% alert level="warning" %}
With `insecureSkipEmailVerified: true`, Dex accepts unverified email addresses. Permissions are granted by email, so use this parameter only if the identity provider does not let users set an arbitrary email address.
{% endalert %}

#### Blitz Identity Provider

Example configuration of a provider for integration with Blitz Identity Provider:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: blitz
spec:
  displayName: Blitz Identity Provider
  oidc:
    basicAuthUnsupported: false
    claimMapping:
      email: email
      groups: your_claim # Claim for obtaining user groups; groups are configured on the Blitz Identity Provider side.
    clientID: clientID
    clientSecret: clientSecret
    getUserInfo: true
    insecureSkipVerify: false
    issuer: https://yourdomain.idblitz.ru/blitz
    promptType: consent 
    scopes:
    - profile
    - openid
    userIDKey: sub
    userNameKey: email
  type: OIDC
```

#### Okta

Example configuration of a provider for integration with Okta:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: okta
spec:
  type: OIDC
  displayName: My Company Okta
  oidc:
    issuer: https://my-company.okta.com
    clientID: plainstring
    clientSecret: plainstring
    getUserInfo: true
```

After enabling integration with Okta, you can use Okta user groups to manage access rights.
For example, you can specify a list of groups whose members are allowed to access [Grafana](../../../../user/web/grafana.html).

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: prometheus
spec:
  version: 2
  settings:
    auth:
      allowedUserGroups:
        - adm-grafana-access
        - grafana-access
```

### SAML 2.0 integration

The example shows the provider's settings for integration with a SAML 2.0 Identity Provider (e.g., [AD FS](https://learn.microsoft.com/en-us/windows-server/identity/ad-fs/ad-fs-overview), [Okta](https://help.okta.com/en-us/content/topics/apps/apps_app_integration_wizard_saml.htm), [Keycloak](https://www.keycloak.org/docs/latest/server_admin/index.html#_client-saml-configuration)).

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: saml-provider
spec:
  type: SAML
  displayName: Corporate SAML
  saml:
    ssoURL: https://saml-idp.example.com/saml/sso
    rootCAData: |
      -----BEGIN CERTIFICATE-----
      MIIFaDC...
      -----END CERTIFICATE-----
    entityIssuer: https://dex.example.com/callback
    ssoIssuer: https://saml-idp.example.com
    usernameAttr: name
    emailAttr: email
    groupsAttr: groups
    nameIDPolicyFormat: persistent
```

To configure the SAML Identity Provider:

1. Register Dex as a Service Provider (SP) in your IdP with the following settings:
   - **ACS URL (Assertion Consumer Service)**: `https://dex.<modules.publicDomainTemplate>/callback`
   - **Entity ID**: `https://dex.<modules.publicDomainTemplate>/callback`
   - **NameID format**: `persistent` or `emailAddress`

1. Configure attribute mappings in the IdP to send `email`, `name` (username), and `groups` attributes in the SAML assertion.

1. Export the IdP signing certificate and specify it in the `rootCAData` field of the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource.

{% alert level="info" %}
SAML does not support refresh tokens. Dex caches the user data from the first SAML assertion and returns it on subsequent refresh-token requests. The session lifetime is limited by the [`refreshTokenAbsoluteLifetime`](/modules/user-authn/configuration.html#parameters-refreshtokenabsolutelifetime) parameter of the `user-authn` module.
{% endalert %}

### LDAP integration

To configure authentication, create a read-only account (service account) in your LDAP directory.  
This account will be used to perform search queries in the LDAP catalog.
You can also configure user lockout after failed sign-in attempts for this type of integration. To do this, specify the provider type in the [`passwordPolicy.lockout.applyToConnectors`](/modules/user-authn/configuration.html#parameters-passwordpolicy-lockout-applytoconnectors) parameter of the `user-authn` module.

In the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource, specify the following parameters:

- `bindDN`: Full Distinguished Name (DN) of the created service account. For example: `cn=readonly,dc=example,dc=org`.
- `bindPW`: Password for the specified `bindDN`.

{% alert level="info" %}
If your LDAP server allows anonymous access for search queries, the `bindDN` and `bindPW` parameters can be omitted.  
However, using authenticated access is recommended for improved security.

The `bindPW` parameter must contain the password in plain text. Dex does not support hashed passwords in this field.
{% endalert %}

You can also enable support for:

- Basic Authentication for accessing the Kubernetes API using LDAP credentials. To do this, set the [`enableBasicAuth: true`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-enablebasicauth) parameter in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource. For more information, see [Access using Basic Authentication](k8s-api-lb.html#access-using-basic-authentication-ldap).
- Kerberos SSO (SPNEGO) for LDAP. To do this, enable the `spec.ldap.kerberos` block in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource, specify the keytab Secret in `keytabSecretName` and configure the other parameters in it. For more details, see [Kerberos SSO (SPNEGO) for LDAP](k8s-api-lb.html#kerberos-spnego-sso-for-ldap).

Example configuration for integrating with Active Directory (Basic Authentication):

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
    rootCAData: |
      -----BEGIN CERTIFICATE-----
      MIIFaDC...
      -----END CERTIFICATE-----

    bindDN: cn=dex-readonly,cn=users,dc=example,dc=com
    bindPW: <PASSWORD>

    enableBasicAuth: true

    usernamePrompt: Email Address

    userSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=person)"
      username: userPrincipalName
      idAttr: DN
      emailAttr: userPrincipalName
      nameAttr: cn

    groupSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=group)"
      userMatchers:
      - userAttr: DN
        groupAttr: member
      nameAttr: cn
```

#### Nested LDAP groups

By default, Dex adds to the token only the groups of which the user is a direct member.
A group that contains the user's group is not added.
To add the groups of the higher levels, set [`recursionGroupAttr`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-groupsearch-usermatchers-recursiongroupattr) in `userMatchers` to the attribute of a group that stores its members.
Dex then looks for the groups that contain each found group, level by level, and adds them to the groups of the user.
The search stops when it encounters a cycle of groups.

The following [`groupSearch`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-groupsearch) configuration adds the groups of every level through the `member` attribute:

```yaml
    groupSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=group)"
      userMatchers:
        - userAttr: DN
          groupAttr: member
          recursionGroupAttr: member
      nameAttr: cn
```

Dex performs an additional search for each group at each level on every sign-in and token refresh.
Limit the scope of `groupSearch` using `baseDN` and `filter`. Deep group hierarchies can increase sign-in time.

#### Signing in with multiple LDAP attributes

The `userSearch.username` field names one attribute that the entered username is compared with. To let users sign in with a login or an email, list the attributes in [`userSearch.usernames`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-usersearch-usernames) instead of `username` (set one of the two parameters). Dex searches for an entry in which any of them matches. A sign-in is refused if the username matches more than one entry.

The following [`userSearch`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-usersearch) configuration lets users sign in with `sAMAccountName` or `userPrincipalName`:

```yaml
    userSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=person)"
      usernames: [sAMAccountName, userPrincipalName]
      idAttr: DN
      emailAttr: userPrincipalName
      nameAttr: cn
```

### GitHub integration

You need to create a new application in your GitHub organization.

To do this, follow these steps:

1. Go to "Settings → Developer settings → OAuth Apps → New OAuth App", and set the "Authorization callback URL" to `https://dex.<publicDomainTemplate>/callback`.
1. Use the generated `Client ID` and `Client Secret` in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource.

If the organization restricts third-party applications:

1. Go to "Settings → Applications → Authorized OAuth Apps → `<APPLICATION_NAME>`" and click "Send Request" to submit an approval request.
1. Ask an organization owner to approve the request.

Example configuration for integrating with GitHub:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: github
spec:
  type: Github
  displayName: My Company GitHub
  # Optional: disable the provider without deleting CR
  # enabled: false
  github:
    clientID: plainstring
    clientSecret: plainstring
```

### GitLab integration

You need to create a new application in your GitLab [project](../../../../glossary.html#project).

To do this, follow these steps:

1. For self-hosted GitLab: go to "Admin Area → Applications → New application" and set the "Redirect URI (Callback URL)" to `https://dex.<publicDomainTemplate>/callback`. Also, select the following scopes: `read_user`, `openid`.
1. For GitLab Cloud (gitlab.com): under the main account of the project, go to "User Settings → Applications → Add new application", set the "Redirect URI (Callback URL)" to `https://dex.<publicDomainTemplate>/callback`, and select the **scopes**: `read_user`, `openid`.
1. Use the obtained `Application ID` and secret in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource.

{% alert level="info" %}
For GitLab version 16 and above, enable the "Trusted" option when creating the application.  
This option is available under "Admin Area → Applications". Marking the app as trusted allows skipping the authorization step for users, which can be useful in controlled environments.
{% endalert %}

Example configuration for integrating with GitLab:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: gitlab
spec:
  type: Gitlab
  displayName: Dedicated Gitlab
  gitlab:
    baseURL: https://gitlab.example.com
    clientID: plainstring
    clientSecret: plainstring
    groups:
    - administrators
    - users
```

### Atlassian Crowd integration

In the relevant Atlassian Crowd project, you need to create a new Generic application.

You can also configure user lockout after failed sign-in attempts for this type of integration. To do this, specify the provider type in the [`passwordPolicy.lockout.applyToConnectors`](/modules/user-authn/configuration.html#parameters-passwordpolicy-lockout-applytoconnectors) parameter of the `user-authn` module.

To do this, follow these steps:

1. Go to "Applications → Add application".
1. Specify the obtained "Application Name" and "Password" in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource.
1. When specifying groups in the DexProvider resource, make sure their names are written in lowercase.  
   This is necessary for correct group matching between Crowd and Deckhouse Platform.

Example configuration for integrating with Atlassian Crowd:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: crowd
spec:
  type: Crowd
  displayName: Crowd
  crowd:
    baseURL: https://crowd.example.com/crowd
    clientID: plainstring
    clientSecret: plainstring
    groups:
    - administrators
    - users
```

Basic Authentication to the Kubernetes API through a Crowd provider ([`enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-crowd-enablebasicauth)) bypasses the [identity limits of the provider](#limiting-the-identities-of-a-provider), so only a SuperAdmin can enable it.

### Bitbucket Cloud Integration

To configure authentication, you need to create a new OAuth consumer in the Bitbucket team menu.

Follow these steps:

1. Go to "Personal settings → Access management → OAuth consumers → Add consumer", and specify `https://dex.<publicDomainTemplate>/callback` as the "Callback URL".
1. Grant access:  
   - "Account: Read" → allows retrieval of basic user information (e.g., email, username).
   - "Workspace membership: Read" → allows retrieval of user workspace membership information.
1. Use the obtained `Key` and secret in the [DexProvider](/modules/user-authn/cr.html#dexprovider) resource.

Example configuration for integrating with Bitbucket:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: bitbucket
spec:
  type: BitbucketCloud
  displayName: Bitbucket
  bitbucketCloud:
    clientID: plainstring
    clientSecret: plainstring
    includeTeamGroups: true
    teams:
    - administrators
    - users
```
