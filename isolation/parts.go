package isolation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/staysup/agentbus/workspace"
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
	// Key is the copy's key (workspace.CopyKey), as its record keeps it:
	// the key its job lock, busy count, record of use and temps go by. Zero
	// for removing, shared and other, and for a part of a space with no
	// record.
	Key workspace.CopyKey
	// space is the space's id, the name its folders have: this package's
	// own, never a key.
	space string
	Kind  string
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
	keys := keysOf(workdir)
	recorded := func(id string) bool {
		_, ok := keys[id]
		return ok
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
				out = append(out, Part{Path: p, Key: keys[name], space: name, Kind: PartCopy, Recorded: recorded(name)})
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
				out = append(out, Part{Path: sp, Key: keys[id], space: id, Kind: kind, Recorded: recorded(id)})
			}
		}
	}
	return out
}

// keysOf is, by space id, the key of every space in workdir that has a
// record: the key its record keeps, or its id for a record that keeps none.
// A record that cannot be read has no key, and its parts none.
func keysOf(workdir string) map[string]workspace.CopyKey {
	out := map[string]workspace.CopyKey{}
	ents, err := os.ReadDir(filepath.Join(workdir, stateFolder))
	if err != nil {
		return out
	}
	for _, e := range ents {
		id := e.Name()
		if !e.IsDir() || !spaceName.MatchString(id) {
			continue
		}
		p := RecordPath(workdir, id)
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var rec struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		}
		if json.Unmarshal(b, &rec) != nil || rec.ID != id {
			continue
		}
		if rec.Key == "" {
			rec.Key = id
		}
		if k, ok := workspace.ParseKey(rec.Key); ok {
			out[id] = k
		}
	}
	return out
}

// spaceOfKey is the space in workdir whose record keeps key, if any.
func spaceOfKey(workdir string, key workspace.CopyKey) (string, bool) {
	for id, k := range keysOf(workdir) {
		if k == key {
			return id, true
		}
	}
	return "", false
}

// HasKey says a space in workdir has a record that keeps key.
func HasKey(workdir string, key workspace.CopyKey) bool {
	_, ok := spaceOfKey(workdir, key)
	return ok
}
