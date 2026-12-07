/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RegistryStorageSpec tells the storage how to operate.
//
// Written by the controller, read by the syncer sidecar, which reconfigures
// distribution on the fly. This is the path that makes a credential or
// certificate change work while the Deckhouse operator is down: it never goes
// through a helm re-render.
//
// It is a real spec rather than a status-only mirror because distribution needs
// to be told what to do, not merely observed.
type RegistryStorageSpec struct {
	// Upstream is the primary upstream projected by the controller. Set means a
	// pass-through cache. Absent means the cache is authoritative (air-gap).
	//
	// The controller removes this only once the leader is full, so nodes are
	// never left without a source of images.
	// +optional
	Upstream *Upstream `json:"upstream,omitempty"`

	// Source is the image set that must end up in the storage.
	// +optional
	Source *StorageSource `json:"source,omitempty"`

	// Store is where distribution keeps its blobs.
	// +optional
	Store StorageStore `json:"store,omitempty"`

	// Publish exposes an authenticated write endpoint (Ingress) for
	// `d8 mirror push`. Write credentials are separate from read credentials.
	// +optional
	Publish bool `json:"publish,omitempty"`

	// AirGapRequested says the configuration asked to run without an upstream, whether or not the
	// upstream has actually been dropped yet.
	//
	// Its own field because `Publish` used to carry this meaning as a side effect and the two have
	// come apart: the write endpoint now exists on every managed cluster, while THIS is the
	// transition window — air-gap asked for, the upstream still held so the cluster keeps working,
	// images arriving through `d8 mirror push` that the syncer never sees.
	//
	// What depends on it is how completeness is measured: reading the catalogue is honest only while
	// nothing else can put images in the store, and a pass-through cache fills its own on every miss,
	// so completeness would arrive by accident. See StoreIsAuthority in the syncer.
	// +optional
	AirGapRequested bool `json:"airGapRequested,omitempty"`

	// Auth is the bearer token guarding the storage. Authentication is never
	// disabled, not even in air-gap where the cache only serves reads.
	// +optional
	Auth string `json:"auth,omitempty"`

	// NeedSync is how the controller hands the syncers a fill or replication task. It is up while
	// any replica is short of the set: the leader filling from the upstream, or a follower that has
	// not caught up with the leader. It drops once every replica holds the set, and nothing is
	// copied until the set changes again.
	// +optional
	NeedSync bool `json:"needSync,omitempty"`

	// GarbageCollection is when and whether a replica reclaims the disk taken by releases
	// the cluster has moved past.
	//
	// Needed because nothing else ever removes anything: every release adds a slice of the
	// repository, and a cluster that lives for years fills its store and then stops being
	// able to pull.
	// +optional
	GarbageCollection *GarbageCollection `json:"garbageCollection,omitempty"`
}

// StorageStore is the on-disk location of the blobs.
type StorageStore struct {
	// Path on the node. A module constant, not user input.
	// +optional
	Path string `json:"path,omitempty"`

	// Size is the budget of each replica's store, taken from ModuleConfig: how much its blobs
	// and uploads in progress may take. Unset means no budget; the reserve applies either way.
	// +optional
	Size string `json:"size,omitempty"`
}

// GarbageCollection is when a replica reclaims its disk.
type GarbageCollection struct {
	// Enabled is whether the controller creates garbage collections on its own: on the schedule,
	// after a new image set, and when the store refuses writes. Off leaves the store to grow, which is what a cluster with a
	// very large disk and a very cautious operator may want; a RegistryOperation created by hand
	// runs either way.
	//
	// Serialized even when false, which is why it carries no `omitempty`: collection is on
	// unless it was explicitly turned off, so an absent key and `false` mean opposite things
	// to a reader while looking identical. An operator who has just turned it off would see a
	// `garbageCollection` block with only a schedule in it, and no way to tell their decision
	// from a default — which is the same reading that made two air-gap gates in the status look
	// unimplemented when they were merely false.
	Enabled bool `json:"enabled"`

	// Schedule is a five-field cron expression, in UTC: the controller reads it.
	//
	// A schedule and not an interval, because collecting pauses the replica's own fill for the
	// duration and can fail a `d8 mirror push` started meanwhile. It keeps serving every image
	// it holds, so neither is an outage, but both belong at an hour the operator chose.
	// +optional
	Schedule string `json:"schedule,omitempty"`
}

// RegistryStorageStatus is the fact, aggregated by the controller from the
// syncer reports.
type RegistryStorageStatus struct {
	// ObservedGeneration is the spec generation the controller last acted on.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Authoritative means the upstream has been dropped and the cache is now the
	// only source of images.
	// +optional
	Authoritative bool `json:"authoritative,omitempty"`

	// Phase is a coarse summary for humans.
	// +optional
	Phase StoragePhase `json:"phase,omitempty"`

	// Fill is the progress of the current fill task.
	// +optional
	Fill *FillProgress `json:"fill,omitempty"`

	// SafeToDropUpstream means the LEADER holds the expected set AND nothing on the platform
	// still names the upstream, which together are the gate for going air-gap. Deliberately
	// the leader alone and not every replica: followers are filled ahead of time and in
	// parallel, so waiting for all of them would delay the transition without adding safety.
	//
	// The second half is UpstreamReferences, and a full cache does not make up for it: an
	// image reference that names the upstream by its own name is not answered by the cache
	// once the upstream is gone, however many of its blobs the cache holds.
	//
	// Serialized even when false, which is why it carries no `omitempty`: on a
	// bool that option erases the answer instead of shortening it, and "no, it is
	// not safe to drop the upstream" is the answer an operator most needs to see.
	// Absent, it reads as a field the implementation does not have, and the
	// question "can this cluster go air-gap yet" then has no visible answer at
	// all, only a missing one.
	SafeToDropUpstream bool `json:"safeToDropUpstream"`

	// UpstreamReferences is how many platform workloads still name the upstream the storage
	// is holding, counted while the leader is full and the upstream is still held — the one
	// state in which the count decides anything.
	//
	// Absent means not counted, and that withholds SafeToDropUpstream exactly as a nonzero
	// count does: a count that could not be taken is no evidence that there is nothing to
	// count.
	// +optional
	UpstreamReferences *int32 `json:"upstreamReferences,omitempty"`

	// AllReplicasFull means every replica holds the expected set, so losing the
	// leader costs nothing.
	//
	// Serialized even when false, for the reason above: false here is what says a
	// replica loss is not yet survivable, and that has to be visible rather than
	// inferred from an absence.
	AllReplicasFull bool `json:"allReplicasFull"`

	// Leader is the node currently holding the storage leader lease.
	// +optional
	Leader string `json:"leader,omitempty"`

	// Replicas is the per-replica fill state. This is the ONLY place storage
	// completeness is reported; RegistryNode deliberately carries none of it,
	// since completeness is a property of the storage and not of a node.
	// +optional
	// +listType=map
	// +listMapKey=node
	Replicas []StorageReplicaStatus `json:"replicas,omitempty"`

	// Conditions carry the detailed state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// FillProgress is how much of the expected set is in place.
type FillProgress struct {
	// Filled is the number of digests written so far.
	//
	// Serialized even at zero: this whole struct is a pointer, absent until a fill
	// task exists, so once it is here the numbers are the report. `filled: 0` is
	// what the beginning of a fill looks like, and hiding it turns "started,
	// nothing copied yet" into a progress report with no progress field —
	// indistinguishable, to a reader, from a field that was never implemented.
	Filled int32 `json:"filled"`

	// Total is the number of digests expected, serialized for the same reason.
	Total int32 `json:"total"`
}

// StorageReplicaStatus is one replica's fill state.
type StorageReplicaStatus struct {
	// Node the replica runs on.
	Node string `json:"node"`

	// Role in replication.
	// +optional
	Role ReplicaRole `json:"role,omitempty"`

	// Full means this replica holds the expected set.
	//
	// Derived from what the syncer actually WROTE, never from probing the serve
	// path: on a miss a pass-through cache would fetch the image from the
	// upstream and report success on an empty store. In air-gap self-filling is
	// impossible, so reading the catalogue and comparing against
	// Source.ExpectedDigests is honest there.
	// +optional
	Full bool `json:"full,omitempty"`

	// VerifiedSet is a fingerprint of the set this replica was last found full against: the
	// platform's versions and the modules the cluster keeps, each with its version and source.
	//
	// Full is only as good as the set it was measured against, and the set moves — a module is
	// installed, the platform is updated — while a full leader is not asked to fill again. Every
	// replica reports it with its Full. The leader compares its own with the set the cluster needs
	// now and, when they differ, takes Full back and verifies before anything may rely on it; and a
	// Full for another set counts for nothing when the replicas decide who may lead. Empty when Full
	// is not set.
	// +optional
	VerifiedSet string `json:"verifiedSet,omitempty"`

	// AheadSet is the parts of what is ahead of the set that this replica holds as well — the platform
	// version the cluster updates to next, and each module update it is about to apply — as their keys,
	// sorted and comma-separated.
	//
	// A part is reported once a copy ahead left it whole, and stays while it is pending. Separate from
	// VerifiedSet because it is copied separately — after the set, in the background, best-effort — and
	// so is held separately; by part, so that one module that never arrives does not keep the rest from
	// counting. A follower copies the parts its leader holds and it does not, which is how an update
	// brought to the leader alone reaches the other replicas.
	// +optional
	AheadSet string `json:"aheadSet,omitempty"`

	// VerifiedDigests is how many digests OF THE SET were confirmed present.
	//
	// Of the set, and only of it: the set is what the cluster's releases and kept modules declare —
	// the digests deckhouse-controller knows about — so this number is directly comparable with
	// `Full` and is the one the air-gap gate is derived from. Anything else the store happens to hold
	// is counted in TotalDigests instead.
	// +optional
	VerifiedDigests int32 `json:"verifiedDigests,omitempty"`

	// TotalDigests is how many distinct digests this replica holds ALTOGETHER.
	//
	// A different population from the one above, kept as its own field rather than folded into it,
	// because conflating the two is what made the status unreadable: `333/556` beside `full: true`
	// invited the reading that a transition had been authorised while a third of the images were
	// missing. Nothing is decided from this number — it is there so an operator can see the store's
	// actual size next to the part of it the cluster needs, and so that a bundle pushed with more than
	// this cluster runs looks like what it is rather than like a discrepancy.
	// +optional
	TotalDigests int32 `json:"totalDigests,omitempty"`

	// DeclaredDigests is how big the set IS — the number VerifiedDigests is out of.
	//
	// The third population, and the one nothing else could supply: the set is what the cluster's
	// releases and kept modules declare, and only the replica computing it knows its size. The
	// controller owns this object's status but has no way to count that set, so before this field
	// existed the only denominator available to it was `spec.source.expectedDigests` — which an
	// operator states when declaring air-gap and nobody states otherwise. A cluster with an upstream
	// would therefore report `filled: 0, total: 0` through the whole of its longest phase, while the
	// entire image set was moving.
	//
	// Reported, never decided from. Completeness stays `Full`, derived by the replica from the same
	// reading, and the air-gap gate stays on `expectedDigests` — an operator's declaration is not
	// replaced by a number the cluster computes about itself.
	// +optional
	DeclaredDigests int32 `json:"declaredDigests,omitempty"`

	// Address is where this replica answers, as "host:port".
	//
	// Reported by the replica itself so that a follower can replicate from the
	// leader without having to resolve a node name into an address.
	// +optional
	Address string `json:"address,omitempty"`

	// Source is the replica this one is filled from. Empty for the leader.
	// +optional
	Source string `json:"source,omitempty"`

	// Error is why the last fill or verification task failed, as reported by this
	// replica's syncer. Empty when the last task succeeded. While the last task did
	// not fail, it also carries what HealthError reports.
	//
	// Safety does not depend on this field: a failed replica is simply not Full,
	// and the upstream is only ever dropped once the leader IS full. It exists so
	// that an operator can tell "still filling" from "broken", which the fill
	// counters alone cannot express.
	// +optional
	Error string `json:"error,omitempty"`

	// HealthError is what the syncer's health watch found wrong with this replica's own
	// registry (not answering for five minutes) or store (refusing writes for two). Empty
	// while both work, and written only by the watch.
	//
	// Separate from Error because the two say different things to the other replicas. An
	// error from a pass may be about the copy and not about this replica: a follower whose
	// leader died carries "could not be read from" the dead leader until its next pass. This
	// one says the replica cannot serve what it holds, and is what keeps it from being the
	// one that begins when nobody holds the whole set and nobody leads; an Error without it
	// does not. Nor is a store at its budget or the node's reserve reported here: Store says
	// that, and it keeps the replica from beginning too while another has room.
	// +optional
	HealthError string `json:"healthError,omitempty"`

	// CollectedAt is when this replica last reclaimed its disk.
	//
	// Absent until it has. Reported per replica because each collects its own store, one at
	// a time: a cluster where one replica has not collected for a month while the others
	// have is a different problem from one where none has.
	// +optional
	CollectedAt *metav1.Time `json:"collectedAt,omitempty"`

	// CollectionError is why the last attempt did not finish, empty when it did.
	//
	// Separate from Error, which is about filling. A store that cannot be reclaimed still
	// serves every image it holds, so the two say different things about how worried to be.
	// +optional
	CollectionError string `json:"collectionError,omitempty"`

	// Store is how much of its node's disk this replica's store takes, and whether it still
	// accepts writes. Absent until the replica has measured it.
	// +optional
	Store *StoreUsage `json:"store,omitempty"`

	// SyncerStartedAt is when the syncer process that wrote this entry started, to the second, and
	// only once that process has itself counted, copied into or rechecked its store. Absent before.
	//
	// What it is for is the one decision that cannot be undone. A replica's entry outlives its
	// process: a leader whose pod is recreated on the same node takes its own lease back at once —
	// the identity is the node name — and its entry still says what the previous process found, Full
	// included, until the new one reads its store. A store wiped with the pod is exactly the case
	// where that Full is wrong. So the controller drops the upstream only on an entry stamped no
	// earlier than the start of the syncer container now running on the lease holder's node: one
	// written by the process that is running there, about a store it has read. Both times come from
	// that node's clock, so skew between nodes does not enter.
	// +optional
	SyncerStartedAt *metav1.Time `json:"syncerStartedAt,omitempty"`

	// CorruptedBlobs are the blobs of this replica's store whose content does not match their digest,
	// sorted, at most MaxCorruptedBlobs of them. Usually empty.
	//
	// Found by the background check of the store, by a Verify, or by a Repair that could not finish.
	// Kept here rather than only in the syncer's memory so that a restart does not forget them: a
	// broken blob is not counted as held until a Repair replaces it, and the controller asks for that
	// Repair when this list is not empty.
	//
	// A broken blob that an image of the set references takes Full away, and a leader hands the lease
	// to a replica that holds the set whole.
	// +optional
	CorruptedBlobs []string `json:"corruptedBlobs,omitempty"`

	// Images counts the images this replica holds, by state. Absent until the replica has indexed its
	// store.
	// +optional
	Images *ReplicaImages `json:"images,omitempty"`

	// ScrubbedAt is when the background check last finished reading the whole store. Absent until it
	// has once.
	// +optional
	ScrubbedAt *metav1.Time `json:"scrubbedAt,omitempty"`
}

// MaxCorruptedBlobs is how many broken blobs a replica lists in its status.
const MaxCorruptedBlobs = 100

// ReplicaImages counts one replica's images by state. The images themselves are listed by the
// RegistryImage resource of registry.deckhouse.io, which is not stored.
type ReplicaImages struct {
	// Present is how many images of the set the replica holds whole.
	Present int32 `json:"present"`

	// Missing is how many images of the set the replica does not hold at all.
	Missing int32 `json:"missing"`

	// Incomplete is how many images of the set the replica cannot serve whole from their own repository:
	// some blobs are not in the store, or are linked only into another repository.
	Incomplete int32 `json:"incomplete"`

	// Corrupted is how many images, of the set or not, reference a broken blob.
	Corrupted int32 `json:"corrupted"`

	// OutOfSet is how many images the replica holds that no release or module of the cluster
	// declares: pulled through the cache, or left by an older release.
	OutOfSet int32 `json:"outOfSet"`
}

// StoreRefusal names what a store refuses writes on: one of its two limits, or a directory the
// registry cannot write to.
// +kubebuilder:validation:Enum=BudgetExhausted;ReserveExhausted;NotWritable
type StoreRefusal string

const (
	// StoreBudgetExhausted: the store holds as much as `storage.size` allows.
	StoreBudgetExhausted StoreRefusal = "BudgetExhausted"

	// StoreReserveExhausted: the filesystem under the store is down to the space kept free — the
	// kubelet's eviction threshold plus a margin on a filesystem shared with the node, the margin
	// alone on one of the store's own.
	StoreReserveExhausted StoreRefusal = "ReserveExhausted"

	// StoreNotWritable: the registry cannot create files in its tree in the store — docker/registry/v2
	// and the directories under it, or the store's directory while that tree is not there yet: their
	// owner or mode, the immutable attribute, a read-only mount or a security module. No
	// limit is involved, and neither a collection nor a larger `storage.size` helps; the replica's error
	// names the directory and what to run. It wins over either limit: only the operator's fix lets the
	// store take a write, whatever room it has.
	StoreNotWritable StoreRefusal = "NotWritable"
)

// StoreUsage is one replica's store against its two limits.
//
// The registry itself enforces both, on every write; this is the syncer's account of the same
// figures, measured beside it, for the status and the alerts. Sizes are rounded to 16 MiB — used
// up, free and capacity down — so that a filesystem shared with the rest of the node does not
// rewrite the status on every pass.
type StoreUsage struct {
	// UsedBytes is what the store's blobs and uploads in progress take.
	UsedBytes int64 `json:"usedBytes"`

	// BudgetBytes is `storage.size`. Absent when none is set, and then only the reserve applies.
	// +optional
	BudgetBytes int64 `json:"budgetBytes,omitempty"`

	// ReserveBytes is how much of the filesystem the store leaves free, taken of its size as
	// measured now: the kubelet's eviction threshold plus a margin on a filesystem shared with the
	// node, the margin alone on one of the store's own — see DedicatedFilesystem.
	ReserveBytes int64 `json:"reserveBytes"`

	// FilesystemFreeBytes and FilesystemCapacityBytes describe the filesystem the store is on,
	// which on a node without a dedicated disk is the one the kubelet and containerd use too. Both
	// are measured on every pass, so a filesystem grown under a running store shows its new size.
	FilesystemFreeBytes     int64 `json:"filesystemFreeBytes"`
	FilesystemCapacityBytes int64 `json:"filesystemCapacityBytes"`

	// DedicatedFilesystem is true when the store has a filesystem of its own, as the replica found
	// from its mounts: then the reserve leaves out the kubelet's eviction threshold, which guards a
	// filesystem the store is not on. Absent means the store shares a filesystem with the node, or
	// that the replica could not tell — every doubt counts as shared.
	// +optional
	DedicatedFilesystem bool `json:"dedicatedFilesystem,omitempty"`

	// Writable is false while the store refuses new writes. Reads are never refused: a full
	// store serves everything it holds, and a pull it cannot keep is streamed from the upstream —
	// except on a store that is NotWritable, whose registry fails such a pull, refused by the
	// directory before any limit is asked.
	Writable bool `json:"writable"`

	// Reason is what writes are refused on, when they are: a limit, or a store the registry cannot
	// write to — see StoreNotWritable.
	// +optional
	Reason StoreRefusal `json:"reason,omitempty"`
}

// LeaderReplica returns the leader's status, or nil when no leader is reported.
func (s *RegistryStorageStatus) LeaderReplica() *StorageReplicaStatus {
	for i := range s.Replicas {
		if s.Replicas[i].Role == ReplicaRoleLeader {
			return &s.Replicas[i]
		}
	}
	return nil
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,path=registrystorages,singular=registrystorage,shortName=rstor

// RegistryStorage is how the in-cluster registry storage operates and what
// state it is actually in.
type RegistryStorage struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   RegistryStorageSpec   `json:"spec,omitempty"`
	Status RegistryStorageStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// RegistryStorageList is a list of RegistryStorage.
type RegistryStorageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []RegistryStorage `json:"items"`
}
