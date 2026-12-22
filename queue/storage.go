package queue

import "time"

// The storage section of a runner's report (DESIGN_packages 16.12 part 5):
// what the runner's own folder holds, by kind, and the free space on its
// disk. The runner walks its folder and reports; control only reads it. No
// path is in it. Nothing is removed or refused because of low: it is a mark
// for the person, not an action.

// Storage kinds, as a runner reports them.
const (
	StorageStore        = "store"
	StorageCopies       = "copies"
	StorageCaches       = "caches"
	StorageTemps        = "temps"
	StorageAgentHomes   = "agent_homes"
	StorageSessionHomes = "session_homes"
	StorageBlobCache    = "blob_cache"
	StorageLogs         = "logs"
	StorageUnrecorded   = "unrecorded"
)

// StorageKinds are the kinds a report lists, in the order it lists them.
var StorageKinds = []string{StorageStore, StorageCopies, StorageCaches, StorageTemps,
	StorageAgentHomes, StorageSessionHomes, StorageBlobCache, StorageLogs, StorageUnrecorded}

// StorageReport is what a runner's folder holds, as its last walk found.
type StorageReport struct {
	MeasuredAt time.Time     `json:"measured_at" doc:"When the runner's walk that found these figures ended, by the runner's clock. The runner walks its folder at start, after each job, and once a probe interval; a walk measures again only what a job touched since, and the rest once every 30 minutes."`
	DiskFree   int64         `json:"disk_free" doc:"Bytes free on the disk that holds the runner's folder, as the runner's user may use them. The true figure: a copy made by clone or reflink shares blocks with the person's folder, which the kinds count in full."`
	DiskTotal  int64         `json:"disk_total" doc:"Bytes the disk that holds the runner's folder has in all."`
	Low        bool          `json:"low" doc:"True when disk_free is under 8 GB. A mark for the person only: the runner removes nothing and refuses nothing for it."`
	Bytes      int64         `json:"bytes" doc:"Bytes the runner's folder takes on disk, whole: every kind, and the rest of its state folder (its identity, outbox, wall files and home records)."`
	Kinds      []StorageKind `json:"kinds" doc:"What the folder holds, one row per kind, always in this order: store, copies, caches, temps, agent_homes, session_homes, blob_cache, logs, unrecorded."`
}

// StorageKind is one kind of what a runner's folder holds.
type StorageKind struct {
	Kind  string `json:"kind" doc:"store: the runner's own record (events.db). copies: each open copy of a folder with its record and checkpoints. caches: the copies' build and package caches. temps: the copies' private temp folders. agent_homes: the homes of agents whose home is their own; the runner never removes one. session_homes: the sessions' homes, removed when their session closes. blob_cache: the blobs it fetched from control. logs: its logs. unrecorded: what is in its work folder that it has no record of, such as a folder made by hand there; the runner never uses it and never removes it."`
	Bytes int64  `json:"bytes" doc:"Bytes the kind takes on disk, as blocks allocated. A file linked twice is counted twice."`
	Count *int   `json:"count,omitempty" doc:"How many there are: copies, agent homes, session homes, and unrecorded top-level names. Absent for the other kinds."`
}

// Bounds of a storage report.
const maxStorageKinds = 16

func (s *StorageReport) check() string {
	if s == nil {
		return ""
	}
	if len(s.Kinds) > maxStorageKinds {
		return "capabilities.storage lists too much"
	}
	if s.DiskFree < 0 || s.DiskTotal < 0 || s.Bytes < 0 {
		return "capabilities.storage counts no negative bytes"
	}
	for _, k := range s.Kinds {
		if len(k.Kind) > 32 || k.Bytes < 0 || (k.Count != nil && *k.Count < 0) {
			return "each capabilities.storage kind has a name of at most 32 bytes and no negative bytes or count"
		}
	}
	return ""
}

// Kind is the row of kind k, and whether the report has one.
func (s *StorageReport) Kind(k string) (StorageKind, bool) {
	if s == nil {
		return StorageKind{}, false
	}
	for _, r := range s.Kinds {
		if r.Kind == k {
			return r, true
		}
	}
	return StorageKind{}, false
}
