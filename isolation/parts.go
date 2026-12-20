package isolation

import (
	"os"
	"path/filepath"
	"strings"
)

// What a workdir holds, as this package lays it out, for the runner's size
// report (runner/storage.go). It only reads: nothing is made, moved or
// removed here.

// Kinds of a Part.
const (
	PartCopy     = "copy"     // <workdir>/<id>, a space's copy
	PartRecord   = "record"   // .isolation/<id>, its record and checkpoints
	PartCache    = "cache"    // .caches/<id>
	PartTemp     = "temp"     // .temps/<id>
	PartFiles    = "files"    // .files/<id>, uploaded session files
	PartDiscard  = "discard"  // .discard/<id>, what a discard set aside
	PartRemoving = "removing" // .removing, what a close could not remove yet
	PartShared   = "shared"   // .isolation/.shared, a build before 0.6's shared copies
	PartOther    = "other"    // any other name: this package made none of it
)

// Part is one name in a workdir, or in one of its own folders.
type Part struct {
	Path string
	ID   string // the space's id; empty for removing, shared and other
	Kind string
	// Recorded says the space ID has a record (space.json), so this package
	// made it and a close removes it. Removing and shared are this
	// package's own, and recorded too; other never is.
	Recorded bool
}

// Parts lists what workdir holds, one Part per space's copy, record, cache,
// temp and discard, and one per name this package did not make. A workdir
// that is not there holds nothing.
func Parts(workdir string) []Part {
	top, err := os.ReadDir(workdir)
	if err != nil {
		return nil
	}
	recorded := func(id string) bool {
		fi, err := os.Lstat(RecordPath(workdir, id))
		return err == nil && fi.Mode().IsRegular()
	}
	var out []Part
	for _, e := range top {
		name, p := e.Name(), filepath.Join(workdir, e.Name())
		kind := ""
		switch name {
		case stateFolder:
			kind = PartRecord
		case cachesFolder:
			kind = PartCache
		case tempsFolder:
			kind = PartTemp
		case filesFolder:
			kind = PartFiles
		case ".discard":
			kind = PartDiscard
		case removingFolder:
			out = append(out, Part{Path: p, Kind: PartRemoving, Recorded: true})
			continue
		default:
			if strings.HasPrefix(name, ".") {
				out = append(out, Part{Path: p, Kind: PartOther})
			} else {
				out = append(out, Part{Path: p, ID: name, Kind: PartCopy, Recorded: recorded(name)})
			}
			continue
		}
		// Only a real folder is read: a link in its place (to a shared
		// cache, say) is one name this package did not make, and nothing
		// outside the workdir is listed or measured through it.
		if !e.IsDir() {
			out = append(out, Part{Path: p, Kind: PartOther})
			continue
		}
		subs, err := os.ReadDir(p)
		if err != nil {
			out = append(out, Part{Path: p, Kind: PartOther})
			continue
		}
		for _, s := range subs {
			id, sp := s.Name(), filepath.Join(p, s.Name())
			switch {
			case kind == PartRecord && id == legacySharedFolder:
				out = append(out, Part{Path: sp, Kind: PartShared, Recorded: true})
			case strings.HasPrefix(id, "."):
				out = append(out, Part{Path: sp, Kind: PartOther})
			default:
				out = append(out, Part{Path: sp, ID: id, Kind: kind, Recorded: recorded(id)})
			}
		}
	}
	return out
}
