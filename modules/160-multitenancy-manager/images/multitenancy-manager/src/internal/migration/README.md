# ProjectQuota migration

The leader removes automatic ProjectQuota objects left by earlier versions of
multitenancy-manager after the switch to ProjectQuotaStatus. Their limits are already
stored in `Project.spec.quota`. Removing the old objects releases their
`projects.deckhouse.io/project-quota` finalizer and the dependency that can hold a
foreground deletion of Project.

## Running the transition

The migration follows the leader runnable pattern of
`user-authn-controller/internal/migration`. It starts alongside the normal reconcilers
after the previous-pod wait. It reads directly from the API server and retries incomplete
passes every 30 seconds. Each leader start checks the old API again.

The pass selects old objects with the label `projects.deckhouse.io/managed-by: controller`.
For each selected automatic object, it proceeds in order.

1. Read its Project. While the Project is alive and has `spec.quota`, wait for the normal
   project reconciler to create a ProjectQuotaStatus controlled by that Project, with the
   same limits and without a deletion timestamp. A deleted or deleting Project, or one
   whose quota was cleared, can proceed directly to cleanup.
1. Remove owner references to the old object's exact API version, kind and UID from
   ResourceQuota objects across all namespaces. Preserve their limits, UID and other owners.
   The new quota reconciler restores the namespace quotas from ProjectQuotaStatus.
1. Request background deletion of the old ProjectQuota with a UID precondition. Read it
   again and remove only `projects.deckhouse.io/project-quota`, using an optimistic
   resource-version check. Other finalizers keep the pass pending until their owners finish.

The pass succeeds once the selected automatic objects have disappeared. Errors on one object
allow the other objects in the pass to progress. A restart resumes from the API objects after any
completed step. An object replaced under the same name is checked again on the next pass.

The normal quota reconciler may temporarily release namespace quotas before the replacement
status is created. The migration waits for the replacement object before retiring the old
object. It also runs when an old object is already terminating, so its finalizer can finish
after the previous controller has stopped.

## Keeping the old CRD

The old `projectquotas.deckhouse.io` CustomResourceDefinition (CRD) remains installed
after its automatic objects are removed. Module CRDs are installed outside the module's Helm
release, and removing their file from `crds/` leaves the installed schema in place. Explicit CRD deletion is a separate
operation in the CRD installer. This migration cleans its automatic objects and leaves schema
cleanup to that lifecycle.

When the old API is absent, a missing mapping or an API `NotFound` completes the migration.
Permission errors and API failures are retried. The old kind uses uncached requests, so an
absent CRD does not keep an informer waiting for synchronization.

## Removing this package

Remove the package and its registration together after the following conditions have been
verified for every supported upgrade source, including development clusters running main.

- The source version cannot create automatic ProjectQuota objects.
- Existing installations have completed cleanup, with no automatic ProjectQuota objects or
  ResourceQuota owner references to those objects remaining. For installations where the old
  CRD was removed separately, verify the ResourceQuota owner references as well.
- Every live Project with `spec.quota` has its replacement ProjectQuotaStatus and namespace
  quotas. Deleting a Project with foreground propagation completes.
- The supported upgrade paths and restore procedures cannot reintroduce objects from a
  version that created automatic ProjectQuota.

The migration tests cover replacement checks, terminating projects and old objects,
owner-reference cleanup, partial failures, repeated runs, selection of automatic objects
and an absent old API.
Cluster upgrade and foreground-deletion checks complete the verification.

# Projects managed through their namespaces

An earlier version managed a project it made for an existing namespace through that namespace: the
namespace could be deleted directly, which deleted the project, and the template parameters set on the
namespace went into the project. This version manages every project through the Project only.

- **Code:** `ExitNamespaceMode` in `namespacemode.go`, called by the project reconcile
  (`internal/manager/project`) before it writes anything to the namespace.
- **From:** the `projects.deckhouse.io/managed-through-namespace` label on a Project and on its main
  namespace, and the `projects.deckhouse.io/adopted-generation` annotation on the Project.
- **To:** a Project and a namespace without them; the spec of the Project holds what the namespace said.
- **Why:** the render of the spec writes the template parameters to the namespace. A change made on the
  namespace that the earlier version had not taken into the project yet would be overwritten by the
  first reconcile after the update.
- **How it applies:** on every reconcile of a project:
  1. a project still in the mode -- its namespace labelled, `metadata.generation` equal to the recorded
     one, no ProjectNamespace -- takes the template and the parameters its namespace gives into its
     spec, the way the adoption derives them;
  2. the label leaves the namespace first and the Project second, with the annotation.

  A namespace labelled while its Project is not, left by a mode that ended halfway, loses the label. A
  project without either mark costs one read of the cache.
- **A namespace deleted through the mode before the update:** a project in the mode whose spec the
  controller last wrote (`metadata.generation` not above the recorded one) and whose namespace is gone,
  terminating or created again with another UID, as read past the cache, is deleted on its UID, as the
  earlier version would have done on its next reconcile, whatever ProjectNamespaces it has. A namespace
  created again under the name is adopted as a project of its own once the project is gone: the
  namespace controller watches Projects, and the Project that goes wakes the namespace of its name. A project whose
  spec was changed after the controller wrote it had left the mode: it only loses the marks, and the
  reconcile creates its namespace or takes over the one created again, as for any project.
- **Running again:** every step is checked against the objects as read: a spec that already says what
  the namespace gives is not written, and a mark that is gone is not removed again. A write on a stale
  resourceVersion fails, and the next reconcile starts over.
- **Admission:** the namespace-ownership admission policy and the project webhook refuse setting or
  changing either mark by hand, a CREATE included; taking them off is allowed. Set by hand, a mark would
  put the project back into the mode on a return to the earlier version.
- **Introduced in:** !2079.
