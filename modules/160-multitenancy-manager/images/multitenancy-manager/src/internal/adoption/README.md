# Adoption by multitenancy-manager

Adoption hands an object that the Helm release of a project held over to the controller. The object
keeps its name, UID, labels and content, so the workloads in it and the users of it notice nothing; the
release lets go of it, and from then on the controller writes it like any object it applies. For each
adoption this file says what is taken over and from whom, why, how the controller recognises the
objects, what happens when it runs again, and which merge request introduced it.

State that an earlier version left in a form the module no longer uses is migrated, not adopted: see
[`internal/migration`](../migration/README.md).

## The main namespace of a project

- **Code:** `TakeNamespaceOutOfRelease` in `namespace.go`, called by the project reconcile
  (`internal/manager/project`) when the release of the project returns `helm.ErrNamespaceInRelease`.
- **Taken over:** the main namespace of a project from the stored revisions of the Helm release of the
  project.
- **Why:** the main namespace of a project marked with `projects.deckhouse.io/namespace-outside-release`
  stays out of its release: the controller applies its labels and annotations itself. A revision that
  still holds the namespace -- written by an older controller during a rollout, or after a rollback to it
  -- would make the next upgrade delete the namespace as an object that left the release, and the
  rollback of a pending revision would apply it again.
- **How it is recognised:** the release of a project without the mark exists -- an earlier version
  installed it with the namespace in it -- or a stored revision of the release of a marked project has a
  Namespace object. Until the steps are done the release renders nothing (`helm.ErrNamespaceInRelease`).
  A project without a release is only marked (`helm.ErrNoRelease`). A project being deleted is not
  adopted: its deletion takes the namespace out of the release.
- **Steps**, each idempotent:
  1. the namespace gets `helm.sh/resource-policy: keep` under the field manager
     `multitenancy-manager/keep`, confirmed by a read past the cache: an upgrade that finds the namespace
     gone from the release reads it from the cluster and does not delete an object with the annotation;
  2. the Helm ownership metadata the release stamped (`app.kubernetes.io/managed-by: Helm` and the
     `meta.helm.sh/*` annotations naming this release) goes, when all of it is this release's, and the
     labels and annotations the stored revisions applied pass from the field manager of the release
     (`multitenancy-manager`, an Update entry) to the one of the namespace apply
     (`multitenancy-manager/namespace`), in the same write. Without that the apply never removes a key
     the template stops rendering: a server-side apply removes only what no other manager owns. Of a
     namespace a revision renders as unmanaged only the keys of the module pass, as the apply of every
     reconcile carries only those and the labels of the template stay as they were created; any revision
     counts, as an upgrade of 1.78.4 or older replaced such a namespace with the bare one in the later
     revisions. An entry
     that does not decode is logged and left as it is;
  3. every stored revision of the release lets go of the namespace;
  4. a project without the mark gets it, on the resourceVersion it was read at, last: a marked project is
     one whose namespace the release no longer holds, and a failure before the mark only repeats the
     steps above on the next reconcile.

  The upgrade then runs without the namespace, and the controller applies it. The release hash does not
  change by the mark (it is taken over the template and the values, or over the rendered manifests
  before the post-renderer), so a project whose release is up to date is not upgraded again for it.
- **Running again:** a restart or a new leader in between repeats a step that changes nothing. A
  namespace that is gone needs no annotation: the revisions let go of it, and the reconcile creates it.
  A controller of an earlier version that leads during a rollout may write the namespace into a revision
  again and stamp it; the next reconcile of this version takes it out again, and keep stops that
  version's upgrade from deleting the namespace.
- **Rate:** once per project, the steps cost a read of the namespace past the cache, an apply of keep
  and a read to confirm it, a read and an update of the namespace, three more reads of the release
  history (the namespace in the revisions, `ForgetNamespace`, and the upgrade after the mark), and one
  write of each stored revision that held the namespace, at most the history limit of the release. A
  project that is marked costs one read of the history per reconcile, as before. Not measured on a
  cluster yet. The writes of the revisions go through the shared request ceiling of the Helm client,
  which backs off on throttling, and the projects are migrated by the upgrades of the reconcile, behind
  new and changed projects in the queue. There is no rate of its own.
- **What a project keeps or loses:** the Helm ownership metadata the earlier version stamped goes, also
  where it had overwritten the `app.kubernetes.io/managed-by` label of the creator of an adopted
  namespace: the value of the creator is not recorded anywhere. A project made by hand whose namespace
  names another Helm release is refused (`HelmOwnership`) only until the namespace carries the label of
  the project; a project left in `HelmOwnership` on a namespace it had taken starts working.
- **Introduced in:** !2076 for the projects marked to keep the namespace out of the release; !2083 for every project, with the hand-over of the fields of the release.
