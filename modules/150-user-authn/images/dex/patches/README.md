## Patches

### 001-client-filters.patch

With this patch, Dex can authorize requests for specific `OAuth2Client`s based on username and user's groups.
We use it in Dex authenticators to make `allowedUsers` and `allowedGroups` option to work.

This problem is not solved in upstream, and our patch will not be accepted.

### 002-gitlab-refresh-context.patch

Refresh can be called only one. By propagating a context of the user request, refresh can accidentally canceled.

To avoid this, this patch makes refresh requests to declare and utilize their own contexts.

### 003-static-user-groups.patch

Adding group entity to kubernetes authentication.

### 004-2fa.patch

This patch adds support for two-factor authentication (2FA) in Dex.
It allows users to enable 2FA for their accounts, enhancing security by requiring a second form of verification during the login process.

Upstream PR: <https://github.com/dexidp/dex/pull/3712>

### 005-password-policy.patch

This patch implements password strength requirements and rotation rules
for local user accounts. The following features are added:

1. Configurable minimum password strength (using complexity checks)
2. Password expiration and forced rotation
3. Password reuse prevention
4. Account lockout after failed attempts

Password complexity supports both predefined levels (`None`, `Low`, `Fair`,
`Good`, `Excellent`) and a `Custom` level. When `Custom` is selected, the
individual checks (`minLength`, `specialCharacters`, `numbers`, `capitalized`,
`repeatedChars`) are wired through the new `WithCustomComplexity`
`PasswordPolicy` option. The login handler enforces the policy via
`Complexity.Validate(password)` so the same code path works for both predefined
and custom levels.

### 006-fix-render-error.patch

This patch changes the Internal Error message to a human-readable 'Access Denied' when login with a local user is restricted by group or email.

### 007-ipv6-host.patch

In the latest go versions (1.25.2, 1.24.8) the bug was fixed, and without this patch Dex fails with an error

Upstream PR: <https://github.com/dexidp/dex/pull/4363>

### 008-hide-internal-500-error-details.patch

This patch prevents internal server error details from being exposed to end users in HTTP responses.
It replaces detailed error messages (including stack traces, database errors, and internal implementation details)
with safe, user-friendly messages while ensuring all error details are properly logged server-side.

Key changes:

- Centralized safe error messages in `server/errors.go`
- Replaced `err.Error()` calls in HTTP responses with generic messages
- Added proper logging for all internal errors
- Added comprehensive tests to prevent future regressions
- Maintained OAuth2/OIDC protocol compliance

### 009-kerberos-ldap-spnego.patch

Adds optional Kerberos (SPNEGO) SSO to the LDAP connector with an opt-in SPNEGOAware hook in the password handler. Server-side validation uses `gokrb5` and a keytab only (no `krb5.conf` required). Includes principal mapping strategies and preserves the existing LDAP identity building and groups logic. Backward compatible when disabled.

### 010-provide-custom-CA-to-gitlab-connector.patch

This patch allows Gitlab connector to use custom CA for HTTPS connections.

### 011-forced-password-change.patch

This patch adds a forced password change flag (`requireResetHashOnNextSuccLogin`) for local users.
The flag can be set externally (e.g. by a controller). After a successful login, the user is redirected to the password change page.
The flag is reset on successful password change.

### 012-saml-support.patch

Adds refresh token support to the SAML connector. The SAML connector now implements `RefreshConnector` by caching the user identity in `ConnectorData` during initial authentication and returning it on refresh. Also persists `ConnectorData` in `OfflineSessions` for proper session management. Includes comprehensive tests.

### 013-build-id-cache-invalidation.patch

Added cache get parameter to main CSS file URL that gets opaque dex build identifier assigned to it. This prevents stale caches from breaking the login page.

### 015-ratelimit-lock-unlock-users.patch

Adds per-IP rate limiting on Dex password endpoints (`/auth/{conn}/login`, `/token`)
and extends the existing local-user account-lockout to all password connectors
(`local`, `ldap`, `atlassian-crowd`).

Key changes:

- Token-bucket per-IP `IPRateLimiter` middleware, configurable via the new `rateLimit`
  section in Dex config.
- `OfflineSessions` is extended with `Email`, `IncorrectPasswordLoginAttempts`,
  `LockedUntil` (across `storage`, `kubernetes`, `etcd`, `sql` migration, `ent`);
  used as the per-user lockout store for non-local connectors.
- `passwordPolicy.lockout.applyToConnectors` selects which connector types lockout
  applies to.
- LDAP and Atlassian Crowd `Login()` returns a partial `Identity{UserID, Email}` on
  failed auth when the user exists, so the lockout counter can be indexed by a
  stable handle.

  ### 016-fix-error-template-buildid.patch

  Fix error template

### 017-fix-upstream-refresh-token-rotation.patch

This patch fixes broken token refresh with upstream providers that rotate refresh tokens, GitLab
in particular. Such a provider invalidates the presented refresh token as soon as it is used, so a
credential has to have exactly one holder that may spend it. Dex broke that: a login wrote the
credential it obtained into two long-lived objects at once, the offline session shared by all clients
of the user and a private copy inside the issued refresh token, and read the private copy first.
As soon as any other client of the same user refreshed, it spent the shared credential and the
private copy became dead. The refresh of the affected client then failed forever, because a failed
refresh does not replace the copy it presented, and users had to log in again every `idTokenTTL`.

The fix makes every upstream credential belong to exactly one storage object, and writes the rotated
successor back to the object the spent one was read from. A login keeps its credential in the refresh
token it issues and no longer overwrites the credential of the offline session, so the clients of a
user stop sharing one credential. The offline session keeps serving the clients that have none of
their own, which is every token issued before this patch and every provider that issues a single
credential per user.

No storage schema change is involved, and that is deliberate: which object owns a credential is
derived from comparing the copy in the refresh token with the one in the offline session, so old and
new replicas can serve requests side by side during a rolling update, and a rollback keeps working.

Since a login no longer overwrites the credential of the offline session, that credential would be
written once, when the session is created, and afterwards only advanced by the refreshes that spend
it — so a credential that died for good would leave every client relying on it to be authenticated
separately, where a single login used to repair all of them at once. To keep that property, the patch
drops a shared credential once it is established to be dead, after which the existing path that seeds
an empty one applies again and one interactive login of any client restores the rest.

Establishing that requires telling apart the two ways a refresh can fail, which is why the patch also
makes the GitLab, OIDC and Google connectors wrap the error of the upstream token request instead of
flattening it into a string. A credential is treated as dead only when the provider itself answers
that it is invalid, expired or revoked (RFC 6749 `invalid_grant`) and nothing rotated it meanwhile.
A provider that fails to answer — unreachable, timing out, returning a 5xx — says nothing about the
credential, so such a failure costs a single failed request and touches neither the stored credential
nor anything else. An outage therefore cannot turn into a cluster of users logging in again, and a
connector that does not pass the error through simply never has its credentials dropped.

Key changes:

- Credentials are offered to the provider in order, the token's own one first and the shared one as a
  fallback, so a token whose private credential turned out to be spent rejoins the shared credential
  instead of failing forever. This is what heals sessions broken by the old behaviour, without a
  migration.
- A rotated credential is written back to its own object only, and a shared one only if the session
  still holds the credential the request spent, so a request that lost a race cannot overwrite a
  newer credential another client has published.
- A refresh that lost a race for the shared credential continues from the credential the winner
  published instead of failing. The failure path is bounded tightly, because it is walked by every
  client of a user whose credential died: a refresh that nobody overtook costs one extra read of the
  offline session and one short wait, further attempts are only made while the shared credential is
  actually advancing, and a provider that failed to answer costs nothing at all.
- A shared credential the provider itself refused, and that nothing rotated meanwhile, is dropped, so
  that the next interactive login restores it for every client of the user at once.
- The GitLab, OIDC and Google connectors wrap the error of the upstream token request with `%w`, which
  is what makes a refused credential distinguishable from a provider that failed to answer.
- The connector is called at most once per request, so a storage that retries the refresh token
  updater (the Kubernetes storage does that on resource conflicts) cannot spend an already rotated
  upstream refresh token twice.
- A credential rotated upstream is persisted even when the request fails afterwards, so such a
  failure stays a single failed request instead of breaking every further refresh.
- Refreshes served from the reuse interval no longer clear the stored credential, which would have
  thrown away the only copy of a credential nothing had rotated.
- An upstream rejection is no longer reported as a failure to update the refresh token.
- Upstream credentials are no longer written to the logs.
- `updateOfflineSession` no longer dereferences a missing refresh token reference.
- Regression tests for every scenario above; all of them fail without the patch.

Upstream is affected as well, including `master`: an upstream PR is to be opened on top of this
patch.

### 018-admin-lock-without-lockout-policy.patch

Honor an administrator lock (`LockedUntil` on Password / OfflineSessions) even
when `passwordPolicy` is unset or `passwordPolicy.lockout` is not configured.

The lock is checked on the password login form, on `grant_type=password`
(ROPC / basic-auth-proxy), on refresh-token requests, and on token exchange.
`passwordPolicy.lockout` still owns automatic lockout after consecutive
failed attempts; that path now also runs on ROPC (local `Password` counters
and, when `applyToConnectors` matches, `OfflineSessions`). UserOperation
`Lock` / `d8 iam user lock` no longer depend on that section.

For a non-local connector (LDAP, Crowd, …) the login-form path now reads
`OfflineSessions` on every attempt so an administrator lock is visible even
when no password policy is configured. That is one extra storage GET on the
authentication hot path. A storage error on that read fails closed (HTTP 500),
same as the token and refresh paths.

The lock check is connector-scoped: local users read `Password` only, everyone
else reads `OfflineSessions` only. A local `UserOperation` Lock therefore does
not block an LDAP login with the same email, and the reverse.

### 019-refresh-refusals-invalid-grant.patch

Answer a refresh token that cannot be used with 400 `invalid_grant`, as RFC
6749 §5.2 has it, Dex v2.46 does and the Deckhouse Dex of 1.78 does, instead of
400 `invalid_request`, 429 `access_denied` or 500. Clients end the session on
`invalid_grant`; a Dex that refreshes through this one took 429 and 500 for a
provider that did not answer and kept the user signed in.

- Refresh token claimed, unknown or expired: `invalid_grant` with the same
  description ("Refresh token is invalid or has already been claimed by another
  client.", "Refresh token expired."). A garbage refresh token, taken for a raw
  ID that no Kubernetes object can be named after, is unknown too: the
  Kubernetes storage answers `storage.ErrNotFound` for it without asking the
  API server, where it answered 500.
- Refresh of a locked account (018): `invalid_grant` "Account locked" instead
  of 429 `access_denied`. The password grant and the token exchange keep 429
  `access_denied`, the login form its page.
- User gone: `connector.ErrIdentityGone` marks the answer of the local password
  store (user deleted, or replaced by a new user with the same email) and of the
  LDAP connector (user not found, the username now names another entry). The
  refresh gets `invalid_grant` "The identity provider refused to refresh the
  identity." The shared upstream credential of 017 is not touched.
- Stored credential refused by the upstream provider (OAuth2 `invalid_grant`,
  `credentialRefused` of 017, for example another Dex or Keycloak): the same
  `invalid_grant`, as the Deckhouse Dex of 1.78 answers it. Whether 017 tries
  another credential or drops the dead shared one is decided as before, by
  `credentialRefused` alone.
- Refusal of a locked account by an upstream Deckhouse Dex (`invalid_grant`
  "Account locked" or "Account locked by an administrator", 1.77 with this
  patch and 1.78): `invalid_grant` for the client too, but it is no credential
  refusal (`lockRefusal`): 017 keeps the shared credential and waits for no
  rotation, so the refresh goes on once the lock ends, without a login. Only
  the exact descriptions of Dex count.
- Any other failure of a connector stays 500, a provider that did not answer
  among them. So does the refresh of a pair whose shared credential 017
  dropped, until the next login: the connector gets no credential to refresh
  with (the Dex of 1.78 answers it with `invalid_grant`).

### 020-storage-garbage-collection.patch

**Zone:** the garbage collection of expired objects (`AuthRequest`,
`AuthCode`, `DeviceRequest`, `DeviceToken`): the pass of the kubernetes
storage (`storage/kubernetes/garbagecollect.go`) and its schedule in the
server (`server/garbage_collection.go`).

Upstream lists the first 500 objects of each kind by name and deletes the
expired ones among them, once every 5 minutes. Names are random, so the live
objects of that page take the place of expired ones further on: under a
stream of `/auth` requests that nobody finishes (7 a second through one
DexAuthenticator, each request an `AuthRequest` that lives 10 minutes) a pass
deleted 200 to 450 objects, the 10000 objects of `authrequest-quota` filled
up, and sign-in failed for every application of the cluster. The two replicas
of Dex listed the same page at the same time and sent every delete twice; in
Dex 2.44 the 404 of the second delete ended the pass with an error.

- A pass reads every object of a kind in pages of 500 (`limit` and
  `continue`) and deletes the expired objects of each page before it reads
  the next one. With fewer objects than a page it sends one list per kind, as
  upstream. It reads only the name and the expiry of each object.
- The deletes of a page go out 4 at a time, beside the requests of the
  logins.
- An object another replica deleted first (404) is neither counted nor an
  error, as upstream fixed it later (dexidp/dex `785a6068`, Dex 2.46). A
  failed list or delete of one kind does not stop the pages after it nor the
  other kinds; the pass returns every such error, and the server logs it
  once. A continue token the API server no longer has (410 Gone, the revision
  of the list compacted during a long pass) starts the list of that kind over
  once.
- The schedule follows the AuthRequests: a pass reports when the 300th of the
  live AuthRequests it saw expires (`storage.GCResult.Due`), and the next pass
  starts by then, but no sooner than 30 seconds (`Config.GCBusyFrequency`) and
  no later than 5 minutes (`GCFrequency`). Under a stream of `/auth` requests
  nobody finishes, the passes run every 30 seconds from the time its first
  objects expire. Only AuthRequests count: anyone creates them without
  signing in, and the quota caps them; the expired ones whose delete failed
  do not count, so a failing pass does not repeat every 30 seconds. With
  fewer than 300 live AuthRequests, a Dex at rest keeps one pass in 5
  minutes. Every delay is spread by up to a fifth either way, so replicas
  started together do not keep collecting the same objects at the same time.
- `storage.GCResult.Lag`: how long the earliest expired object of the pass had
  been expired (kubernetes storage only, as `Due`).
- Metrics: `dex_garbage_collection_duration_seconds` (a pass),
  `dex_garbage_collection_lag_seconds` (the `Lag` of the last pass),
  `dex_garbage_collection_deleted_total{kind}` (objects this replica deleted),
  `dex_garbage_collection_failures_total` (passes that failed to list or
  delete).

**Consumer in Deckhouse:** `templates/dex/resource-quota.yaml` (the quota of
`AuthRequest` objects the pass keeps free).

**Upstream status:** Deckhouse only. dexidp/dex#4979 describes the first page
problem; its fix dexidp/dex#4990 (open) follows `continue` but stops at the
first failed delete. The same patch is `160-storage-garbage-collection.patch`
of Deckhouse 1.78 and later.

### 998-fix-cve.patch

#### Fix CVEs

- CVE-2025-47914
- CVE-2025-58181
- CVE-2026-25680
- CVE-2026-25681
- CVE-2026-26958
- CVE-2026-27136
- CVE-2026-29181
- CVE-2026-32952
- CVE-2026-33186
- CVE-2026-33487
- CVE-2026-33814
- CVE-2026-34986
- CVE-2026-39821
- CVE-2026-39824
- CVE-2026-42502
- CVE-2026-42506
- CVE-2026-46600
- CVE-2026-56852
- CVE-2026-56854
- CVE-2026-56855
- CVE-2026-56864
- CVE-2026-56865
- CVE-2026-73500
- CVE-2026-78662
- CVE-2026-84303
- CVE-2026-84304
- CVE-2026-84445

#### GHSA

- GHSA-hrxh-6v49-42gf

### 999-fuzz-handlers.patch

Go native fuzz tests for every Dex HTTP handler that accepts user-controlled
input (query, form, headers, cookies, tokens, path parameters). Applied last
so the tests always compile against the fully patched tree.

Targets: `handleToken`, `handlePublicKeys`, `handleUserInfo`,
`handleAuthorization`, `handleConnectorLogin`, `handleConnectorCallback`,
`handlePasswordLogin`, `handleApproval`, `handleDeviceToken`,
`handleDeviceTokenDeprecated`, `handleDeviceExchange`, `verifyUserCode`,
`handleDeviceCode`, `handleDeviceCallback`, `handleIntrospect`,
`handleTOTPVerify`, `handlePasswordChange`, plus `ServeHTTP` (discovery,
healthz, static) and `FuzzAllHandlers`.

`*_test.go` is not compiled into the Dex image. Run from a patched source tree:

```
go test -vet=off -run=^$ -fuzz=FuzzAllHandlers -fuzztime=12h ./server
```

<!-- cvefix:begin -->
### Dependency overrides

`cvefix` from modules-ci maintains this section from `998-fix-cve.patch`. Do not edit it by hand.
It lists the `go.mod` requirements that the patch set changes over the upstream release.

| Module | Upstream | Patched |
|---|---|---|
| `cloud.google.com/go/auth` | v0.16.5 | v0.18.2 |
| `cloud.google.com/go/compute/metadata` | v0.8.0 | v0.9.0 |
| `filippo.io/edwards25519` | v1.1.0 | v1.1.1 |
| `github.com/Azure/go-ntlmssp` | v0.0.0-20221128193559-754e69321358 | v0.1.1 |
| `github.com/go-jose/go-jose/v4` | v4.1.2 | v4.1.6 |
| `github.com/go-logr/logr` | v1.4.3 | v1.4.4 |
| `github.com/googleapis/enterprise-certificate-proxy` | v0.3.6 | v0.3.11 |
| `github.com/googleapis/gax-go/v2` | v2.15.0 | v2.17.0 |
| `github.com/grpc-ecosystem/grpc-gateway/v2` | v2.26.3 | v2.29.0 |
| `github.com/russellhaering/goxmldsig` | v1.5.0 | v1.6.0 |
| `github.com/stretchr/testify` | v1.11.1 | v1.12.1 |
| `go.etcd.io/etcd/api/v3` | v3.6.4 | v3.6.14 |
| `go.etcd.io/etcd/client/pkg/v3` | v3.6.4 | v3.6.14 |
| `go.etcd.io/etcd/client/v3` | v3.6.4 | v3.6.14 |
| `go.opentelemetry.io/auto/sdk` | v1.1.0 | v1.2.1 |
| `go.opentelemetry.io/otel/log` | — | v1.47.0 |
| `go.opentelemetry.io/otel/metric` | v1.37.0 | v1.47.0 |
| `go.opentelemetry.io/otel/trace` | v1.37.0 | v1.47.0 |
| `go.opentelemetry.io/otel` | v1.37.0 | v1.47.0 |
| `go.yaml.in/yaml/v3` | — | v3.0.5 |
| `golang.org/x/crypto` | v0.41.0 | v0.60.0 |
| `golang.org/x/mod` | v0.26.0 | v0.42.0 |
| `golang.org/x/net` | v0.43.0 | v0.64.0 |
| `golang.org/x/oauth2` | v0.30.0 | v0.36.0 |
| `golang.org/x/sync` | v0.16.0 | v0.25.0 |
| `golang.org/x/sys` | v0.35.0 | v0.50.0 |
| `golang.org/x/text` | v0.28.0 | v0.44.0 |
| `golang.org/x/tools` | v0.35.0 | v0.52.0 |
| `google.golang.org/api` | v0.248.0 | v0.264.0 |
| `google.golang.org/genproto/googleapis/api` | v0.0.0-20250707201910-8d1bb00bc6a7 | v0.0.0-20260526163538-3dc84a4a5aaa |
| `google.golang.org/genproto/googleapis/rpc` | v0.0.0-20250818200422-3122310a409c | v0.0.0-20260526163538-3dc84a4a5aaa |
| `google.golang.org/grpc` | v1.75.0 | v1.83.2 |
| `google.golang.org/protobuf` | v1.36.8 | v1.36.11 |

The `go` directive of `go.mod` is raised from 1.25.0 to 1.26.0: the patched dependencies require it.
<!-- cvefix:end -->
