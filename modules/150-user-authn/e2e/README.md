# End-to-end tests of the user-authn module

The suite checks the `user-authn` module on a live cluster with [Chainsaw](https://kyverno.github.io/chainsaw/).
It signs local users in to Dex the way a browser does, calls kube-apiserver with the issued tokens
and checks what the module controller, webhooks and Dex do with users, groups and clients.

## Prerequisites

The suite runs as root on a master node with a cluster-admin kubeconfig.
It needs `chainsaw`, `task`, `kubectl`, `jq`, `curl`, `openssl`, `base32` and `perl`.
Password hashes are computed by `d8 iam user create --dry-run`,
or by glibc `crypt()` through `perl` when `d8` is absent.

The cluster must meet the following conditions:

- `ModuleConfig/global` sets `modules.publicDomainTemplate` and an HTTPS mode other than `Disabled`.
  Without them the module cannot be enabled, and the prerequisite step fails with this reason.
- The `dex-authenticator-app` and `dex-authenticator-required-permission` cases and the destructive
  `access-check-unavailable` case need the `ingress-nginx` module with at least one `IngressNginxController`.
  Without a controller they fail with an explicit message.
- The workloads of these cases use the image `registry.k8s.io/e2e-test-images/agnhost:2.53`,
  so the cluster must be able to pull from `registry.k8s.io`.
- `requiredAccess` is checked only where `user-authz` serves the `NamespaceAccessReview` API of permission-browser
  (BE and EE with `enableMultiTenancy`). The suite does not change the settings of `user-authz`:
  `dex-authenticator-required-permission` checks the branch the cluster offers and logs it (`BRANCH: ...`).
- The project scenarios of `requiredAccess` (`scope: Project` and `scope: Projects`) also need the `multitenancy-manager` module
  and, for the additional namespace of a project, an edition that creates a `ProjectNamespace`.
  The suite does not enable the module: without it, or without `ProjectNamespace`, the scenarios log `SKIP: ...` and pass.
- The HA variant of the destructive suite needs two nodes on which the module may place its pods
  (nodes with the `system` role or, when there are none, any nodes).
  With one such node the case checks a single replica instead and says so in the log.

The master reaches Dex, `user-api` and the authenticator through the ClusterIP of their Services
and an ingress-nginx controller through the IP address of its pod.
`curl --resolve` keeps the public host names, so neither DNS records nor certificates are required.

## How the suite treats the cluster

Each test enables the module if needed with `testing/e2e/lib/module-enabled.sh ensure`.
Then it waits until the Module is `Ready`, the Deckhouse queue is empty and Dex answers.
`restore-modules.sh` puts back `spec.enabled` of `ModuleConfig/user-authn` after the suite with `module-enabled.sh restore`.

Tests that change module settings save the whole original `spec` of `ModuleConfig/user-authn`,
merge only their keys and replace the `spec` with the saved one in `cleanup`, even when the test fails.
After every change they wait until Dex runs with the new configuration.

The suite changes one ModuleConfig of another module.
The `dexclient-kubernetes-audience` case sets `apiserver.publishAPI.ingress.enabled` to `false`
in `ModuleConfig/control-plane-manager` when API publication through Ingress is enabled there.
The case restores the saved `spec` in `cleanup`, and `restore-modules.sh` restores it after a killed run.
While the case runs, the Kubernetes API is not published through Ingress.

All tests share the `e2e-authn` namespace.
The `dex-authenticator-required-permission` case also creates the `e2e-authn-rp-other` namespace
for a permission outside the namespace of its DexAuthenticator, the namespaces `e2e-authn-rp-a` and `e2e-authn-rp-b`
and the projects `e2e-authn-rp-pa` and `e2e-authn-rp-pb` (each with an additional `extra` namespace) for its `requiredAccess` scenarios,
and deletes them all in its cleanup;
the Taskfile deletes it before and after the functional suite, should a killed run leave it.
The Taskfile creates it before Chainsaw and deletes it afterwards with `testing/e2e/lib/delete-namespace.sh`,
which deletes the Project of the same name when `multitenancy-manager` adopted the namespace.
Chainsaw ephemeral namespaces are not used, because `multitenancy-manager` refuses their deletion.
The namespace, ModuleConfig and Deckhouse queue helpers are shared by the module suites and live in `testing/e2e/lib`.
The Taskfile finds them through `E2E_LIB_DIR`: the CI bundle sets it, in a checkout it defaults to that directory.
Cluster-scoped objects are named with the `e2e-authn-` prefix.
`restore-modules.sh` runs before and after each suite.
It restores settings a killed run left changed, starts `user-authn-controller` again if the run left it scaled to zero,
creates again the access-reviews ClusterRoleBinding of the shared dex-authenticator if the run left it deleted
(see [Destructive cases](#destructive-cases)),
and deletes leftover Users, Groups, UserOperations,
DexProviders, TokenExchangeProviders, DexProviderChecks, ClusterRoleBindings and ClusterRoles with this prefix
and the checks of those TokenExchangeProviders (`tokenexchangeprovider.e2e-authn-...`),
as well as the UserOperations that `user-api` created for users of the suite.
Before Chainsaw starts, the Taskfile also deletes and recreates the `e2e-authn` namespace.

Passwords are generated at runtime and kept in `/tmp/e2e-authn-state`, readable by root only.
Cookies, tokens and temporary files also stay there, and the directory is removed after the suite.
When a restore fails, only the records of the directory are kept for a repeated run, and the secrets are removed.
The scripts pass secrets to `curl` through files and never print passwords, hashes or tokens.

## Functional cases

The `tests` directory contains the following cases:

| Case | What it asserts |
| --- | --- |
| `static-user-login` | A User in a Group signs in with the password form and gets an ID token with its email, the group and the `kubernetes` audience. `kubectl auth whoami` with the token shows the email and the group. Without a binding listing pods is forbidden, with a ClusterRoleBinding to the group it is allowed. A wrong password gets HTTP 401. User status, the Dex Password and the UserAccount carry the group. |
| `user-lockout` | With `passwordPolicy.lockout.maxAttempts: 3` the third wrong password locks the account (HTTP 429 "Account temporarily locked"), and the right password is refused too. User `status.lock` reports `PasswordPolicyLockout`, the UserAccount is locked. `Unlock` lifts the lock; `Lock` sets `LockedByAdministrator`. |
| `useroperation-reset-password` | `ResetPassword` succeeds, wipes the hash from its spec, deletes the refresh tokens of the user and sets `requireResetHashOnNextSuccLogin`. The old password and refresh token stop working; the new password leads to the forced change page; the changed password signs in. A hash that is not bcrypt and an unknown user end in `Failed` with the reason. |
| `user-expire` | `spec.ttl: 2m` sets `status.expireAt` about two minutes after creation. Then the User is deleted and removed from the Group, together with its Password and UserAccount. A User without `ttl` stays. |
| `webhooks-validation` | The API server refuses with the exact messages: duplicate email (also in another case), uppercase or `system:` email, deprecated `spec.groups`, a change of the password hash, a duplicate Group name, a `system:` Group name, membership cycles, a zero lock duration, `ResetPassword` for an external target, a DexAuthenticator with an IP domain, without a publishing method, with a dot in the name or with a domain another DexAuthenticator serves. |
| `dex-authenticator-app` | An agnhost application behind ingress-nginx and a DexAuthenticator: an anonymous request is redirected to sign in; after the password form the session cookie gives HTTP 200 and the application receives `X-Auth-Request-Email`. The shared dex-authenticator of the module serves the DexAuthenticator: the object gets the `Served` condition, its Service points at the instance, and its namespace holds neither pods nor secrets of an authenticator. A request with a forged `X-Forwarded-Host` is logged by the instance with the host of the application. The Redis of the instance is of the version line its image pins. |
| `dex-client-flow` | A DexClient gets the Secret with the labels and annotations from `secretMetadata` and both OAuth2Client objects. The ID token is issued for the client. A client with `allowedGroups` refuses a user outside them (HTTP 401 "Access denied"); a wrong client secret gets `invalid_client`. |
| `dexclient-kubernetes-access` | A DexClient with the annotation `dexclient.deckhouse.io/allow-access-to-kubernetes: "true"` becomes a trusted peer of the `kubernetes` client, and kube-apiserver accepts its token. An annotated DexAuthenticator also makes the module render the `kubernetes` client. |
| `dexclient-kubernetes-audience` | The annotation on a DexClient alone, without a DexAuthenticator, `publishAPI` or `kubeconfigGenerator`, makes the module render the `kubernetes` client with the DexClient among its trusted peers, and kube-apiserver accepts the token of the DexClient. Before that the case switches off `apiserver.publishAPI.ingress` of `control-plane-manager` and `kubeconfigGenerator` for its duration. When an annotated DexAuthenticator or DexClient of another module keeps the client rendered, the run logs `NOT PROVEN` and checks the end-to-end path only; `template_tests/kubernetes_oauth2client_test.go` is the regression guard of the DexClient-only path. |
| `dex-authenticator-required-permission` | `requiredPermission` and `requiredAccess` (all four scopes) of one DexAuthenticator behind ingress-nginx, see [Access checks of a DexAuthenticator](#access-checks-of-a-dexauthenticator). |
| `conversion` | DexAuthenticator objects stored through v1, v2alpha1 and v1alpha1 read correctly in the other versions; `requiredPermission` with every key and `requiredAccess` (`Namespaces` through v1alpha1, `Projects` through v2alpha1) read intact in the other versions, `group` defaults to the core group. DexProvider `teamNameField` changes case between v1alpha1 and v1. |
| `user-api-password-change` | `POST /api/v1/password/reset` of `user-api` is gone (404). `POST /api/v1/self/password-change` refuses a request without a token (401) and the token of a device signed in less than `devices.trustedAfter` ago (403), and creates no UserOperation then. |
| `two-factor-auth` | With `staticUsers2FA` the first sign-in shows the enrollment QR code, refuses a wrong TOTP code and accepts the right one, computed from the key Dex stores. The next sign-in asks for a code only. `Reset2FA` deletes the key, so the user enrolls again. |
| `dex-provider-check` | The controller deletes a check whose provider does not exist (a check is named after its provider); it keeps no check of a disabled provider, and a check created for one fails at `providerEnabled` without probing it. The controller creates and runs the System check of a TokenExchangeProvider with pinned keys, lets the "Check connection" action of the web UI delete the check and create its own, creates its check again later and deletes it with the provider. |
| `nested-groups` | A member of a Group nested in another Group belongs to both in User status, the Dex Password and the groups claim; after the parent Group is deleted only the direct group remains. |
| `refresh-token` | Each refresh returns a new ID token; a refresh after the reuse interval of 2 minutes rotates the refresh token. An administrator `Lock` deletes the refresh tokens of the user, so refresh fails with HTTP 400 even after `Unlock`, while a new sign-in works. |
| `rate-limit` | With `rateLimit` (1 request per minute, burst 2) seven successful sign-ins in a row from one address pass without a retry, because successful responses do not spend the budget; repeated failed sign-ins from one address get HTTP 429 "Too many requests" with `Retry-After`. |

## Access checks of a DexAuthenticator

The `dex-authenticator-required-permission` case changes the spec of one DexAuthenticator, `e2e-authn-rp`, from scenario
to scenario and checks what a browser meets.
Before every assertion that depends on a change of the spec it waits until the `Served` condition is `True`
and its `observedGeneration` equals the generation of the object:
the fields take effect only once every pod of the shared dex-authenticator has loaded the record.
The answer of `/dex-authenticator/auth` to the auth subrequest of ingress-nginx never reaches a browser,
so the case requests it through the Ingress of the DexAuthenticator with the session cookie and reads
`X-Auth-Request-Result`.

| Scenario | What it asserts |
| --- | --- |
| Without the fields | A user of `allowedGroups` without any right gets HTTP 200 from `/auth` and the application, which receives `X-Auth-Request-Email`. |
| Schema | `kubectl create --dry-run=server` refuses `requiredPermission` without `verb` and with an unknown key `namespace`, and takes a complete one. |
| No permission | `/auth` answers 401 with `X-Auth-Request-Result: Denied`, the application redirects to `/dex-authenticator/sign_in`, the sign-in page answers 403 `text/html` "No access to this application" and, with `Accept-Language: ru`, the Russian title. |
| Another namespace, the namespace of the object | A RoleBinding in `e2e-authn-rp-other` keeps the deny for the deny TTL plus the margin; a RoleBinding in the namespace of the object lets the user in within that time, and the sign-in page sends the browser back to the checked `rd`. |
| Revoke and grant | A deleted RoleBinding denies within the allow TTL plus the margin; created again, it allows within the deny TTL plus the margin. The log prints how long each change took. |
| Name and subresource | With `name`, a Role with another `resourceNames` denies and a Role without `resourceNames` allows. With `subresource: log`, a Role on `pods` denies and a Role on `pods/log` allows. |
| ClusterRoleBinding | A ClusterRoleBinding of the user grants the permission. |
| Group outside `allowedGroups` | The user is in `e2e-authn-rp-allowed` (in `allowedGroups`) and `e2e-authn-rp-granted` (not); a RoleBinding of the second group lets the user in. The application gets no `X-Auth-Request-Groups`, and the ID token in `Authorization` (`sendAuthorizationHeader: true`) has the groups `["e2e-authn-rp-allowed"]` and no `deckhouse_groups`. A user in the granted group only is refused by Dex (HTTP 401 "Access denied"). |
| `system:authenticated` | A RoleBinding of `system:authenticated` lets in a user without bindings of their own. |
| `allowedEmails` | A user in `allowedEmails` without the permission is denied; a user with the permission outside `allowedEmails` is refused by Dex. |
| `requiredAccess` (scope `Namespace`) with permission-browser | No access denies; access only through a RoleBinding of `system:authenticated` keeps denying; a RoleBinding of the user lets in. With both fields, a user who has the permission (through `system:authenticated`) and no access to the namespace is denied, and allowed once a RoleBinding of their own gives the access. |
| `requiredAccess` (scope `Namespace`) without permission-browser | The object gets `Served=False` with the reason `NamespaceAccessUnavailable` and keeps its record with the namespace check; the shared dex-authenticator answers 4xx for its host without a session, and the application never answers 200 to the signed-in user. |
| `requiredAccess` scope `Namespaces` | The list holds two namespaces and one that does not exist. `status.requiredAccess.namespaces` lists the two, `status.requiredAccess.unresolved` names the missing one. A user without access to any of them is denied; a user with a RoleBinding in only the second namespace passes (one namespace is enough); another user passes through a RoleBinding in only the first. Skipped (`SKIP`) without permission-browser. |
| `requiredAccess` scope `Project` | Two projects with a `ProjectNamespace` each are created first. A DexAuthenticator in the main namespace of the first project lists both namespaces in `status.requiredAccess.namespaces` and nothing in `unresolved`. A user with a RoleBinding in one of the two namespaces is denied for the deny TTL plus the margin; a user granted through a `ProjectRoleBinding` of the project passes; after the first user gets a RoleBinding in the second namespace too, the first user passes. Skipped without permission-browser, without `multitenancy-manager` or without `ProjectNamespace`. |
| `requiredAccess` scope `Projects` | A list of the two projects. `status.requiredAccess.namespaces` holds all four namespaces. A user with a RoleBinding in one namespace of the first project and nothing in the second is denied; a user granted through a `ProjectRoleBinding` of the second project (all its namespaces) passes. Same skips as scope `Project`. |
| `scope: Project` outside a project | A server-side dry-run of a DexAuthenticator with `scope: Project` in the namespace `default` (a virtual project or no project) is refused with a message that names `requiredAccess`; the same object with `scope: Namespace` is accepted. Skipped without `multitenancy-manager`. |
| The fields removed | The user without any right is let in again. |

The shared dex-authenticator keeps an allow for 60 seconds and a deny for 10 seconds.
These and the other waits of the access checks are parameters of the environment:

| Variable | Default | Meaning |
| --- | --- | --- |
| `E2E_AUTHN_ALLOW_TTL` | `60` | Seconds an allow is kept. |
| `E2E_AUTHN_DENY_TTL` | `10` | Seconds a deny is kept. |
| `E2E_AUTHN_CACHE_MARGIN` | `30` | Seconds added to a TTL for the delivery of RBAC changes and the requests. |
| `E2E_AUTHN_SERVED_TIMEOUT` | `300` | Seconds to wait for `Served` of a generation. |
| `E2E_AUTHN_UNAVAILABLE_MARGIN` | `10` | `access-check-unavailable`: seconds past the expiry of the kept allow before the check. |
| `E2E_AUTHN_UNAVAILABLE_ATTEMPTS` | `3` | `access-check-unavailable`: how many times the wait starts again when Deckhouse created the binding again. |

The step timeouts of the cases fit the defaults; much larger values need larger step timeouts.
Each scenario asks for a permission of its own, so a decision kept for one scenario never answers for another:
only the revocation waits for an allow to expire.

## Destructive cases

The `tests-destructive` directory contains the `rollout-restart-under-probe` and `access-check-unavailable` cases.

### `rollout-restart-under-probe`

With two nodes for the module the case enables `highAvailability` and waits for two replicas
of Dex, `user-api` and `user-authn-controller`.
With one such node two replicas cannot be placed, so the case keeps one replica of them,
logs this choice and checks the rolling update of a single replica (`maxSurge: 1`) instead.
In this mode the VerticalPodAutoscaler of a component may also evict its only pod to apply new resources,
which makes the component unavailable until the replacement is ready.
A failed request to Dex or `user-api` that follows an `EvictedByVPA` event of a pod of the same component
within 60 seconds is reported in the log but does not fail the case; every other failed request does.
The shared dex-authenticator always runs two replicas, so it has no such excuse.
The case waits until the shared dex-authenticator serves its DexAuthenticator (the `Served` condition).
A probe then requests the following endpoints every 200 ms through the ClusterIPs of their Services:

- the Dex discovery document;
- the auth check `/dex-authenticator/auth` of the `dex-authenticator` Service in `d8-user-authn`,
  sent like an ingress-nginx auth subrequest with the host of the DexAuthenticator in `X-Original-URL`;
- the `user-api` `/healthz`.

Meanwhile Dex, the shared dex-authenticator, `user-api` and `user-authn-controller` are restarted one by one.
The shared dex-authenticator serves every DexAuthenticator outside the `d8-` namespaces,
so its restart touches all the applications behind it for the duration of the case.
Every request to Dex and `user-api` must get HTTP 200, and every auth check HTTP 401
(a served host without a session; 403 would mean the instance lost the DexAuthenticator).
A UserOperation created while no controller replica runs must not be processed
and must complete once the controller is started again.
The original settings are restored afterwards.

### `access-check-unavailable`

The case checks that an access check that cannot be answered never lets a user in.
A user with the permission of `requiredPermission` signs in to an application behind ingress-nginx and is let in.
Where permission-browser serves `NamespaceAccessReview`, the DexAuthenticator also sets `requiredAccess` (scope `Namespace`),
so that the review of permission-browser fails as well.
Then the case deletes the ClusterRoleBinding `d8:user-authn:shared-dex-authenticator:access-reviews:<instance>`,
which lets the instance ask its reviews. The API server answers every review of the instance with 403, an error
the instance never keeps. The case sends no request while the allow kept before expires, then requires:

- `/auth` answers 401 with `X-Auth-Request-Result: Unavailable`, never 200;
- the application redirects to the sign-in page;
- the sign-in page answers 503 `text/html` with `Retry-After: 10`, the title "Access check is temporarily unavailable"
  (and the Russian one) and a refresh back to the application after 10 seconds; a script gets 503 with `Retry-After`.

Then the binding is created again, and the user is let in at once.

The binding carries the heritage label of Deckhouse, which an admission policy protects,
so the case deletes and creates it as `system:sudouser`.
It records the binding in `E2E_STATE_DIR` and creates it again in `finally`; `restore-modules.sh` does the same after a killed run.
Deckhouse also creates the binding again by itself: addon-operator checks the objects of a release every 4.5 to 5.5 minutes.
The case deletes the binding again whenever it reappears during the wait, before any request,
because a review happens only on a request.
If the binding comes back right before a check and the user is let in, the case starts the wait again,
up to `E2E_AUTHN_UNAVAILABLE_ATTEMPTS` times, and then logs `NOT PROVEN` instead of failing.
It also logs `NOT PROVEN` when `kubectl auth can-i` shows that the ServiceAccount of the instance may still create
SubjectAccessReviews without the binding, through another binding of the cluster.
While the binding is gone, every DexAuthenticator with `requiredPermission` or `requiredAccess`
served by the same instance lets nobody in: run the destructive suite on a cluster of its own.

## How to run

Run the suites from this directory:

```shell
task run
task run:destructive
task run:cpu-starvation
task lint
```

The reports are written to `E2E_REPORTS_DIR` or, when it is not set, to `./reports`.
`run` takes about 25 minutes: three cases change the module settings, and each change restarts Dex twice.
`dex-authenticator-required-permission` adds its own waits for `Served` and for the decisions kept by the shared
dex-authenticator, mostly the deny TTL plus the margin; its duration has not been measured yet.
`run:cpu-starvation` runs the scenarios of `cpu-starvation/` on demand only:
they stress a node, so neither `run` nor `run:destructive` includes them.

## Cases that are not automated

The following planned cases are not automated:

- SAML, Kerberos, LDAP and Atlassian Crowd providers need an external identity provider,
  which the e2e cluster does not have.
- A custom logo is a cosmetic option of the login page with nothing measurable beyond a rendered file.
- A DexProviderCheck against an enabled OIDC provider that points at Dex itself is not run.
  An enabled provider enters the Dex configuration,
  and Dex does not start when an OIDC connector cannot discover its issuer at startup.
  The public Dex host is not guaranteed to resolve inside the cluster, so the case could stop Dex for the whole cluster.
- The following parts of `requiredPermission` and `requiredAccess` stay for the lab stand,
  with the unit tests of patch 020 of the dex-authenticator image and of `user-authn-controller` as their guard:
  - the `alb` module (Gateway API routes): the e2e cluster has ingress-nginx only;
  - CE, and BE or EE without multitenancy or without `user-authz`: the suite does not switch editions or `user-authz` settings,
    and checks only the branch the cluster offers;
  - a user locked, logged out or deleted while an allow is kept;
  - a user removed from a group, which takes effect with the next ID token (`idTokenTTL`);
  - permission-browser down (its Deployment scaled to zero): the suite does not stop components of other modules;
    the destructive case covers a failing review of permission-browser through the binding instead;
  - Redis of the shared dex-authenticator down, and two replicas that answer from the shared decisions;
  - a mixed rollout with `RequiredPermissionNotSupported` and the metrics;
  - the load of 20 000 user and object pairs;
  - `additionalApplications`, `whitelistSourceRanges`, `allowedProviders` and a `DexProvider` with `groupPrefix` together with the fields;
  - a cluster-scoped resource in `requiredPermission`.
- Publishing the API with a kubeconfig through Ingress is configured by the `control-plane-manager` module,
  not by `user-authn`.
  The suite does not check the published API.
  It only switches the publication off for the duration of `dexclient-kubernetes-audience`,
  as described in [How the suite treats the cluster](#how-the-suite-treats-the-cluster).
