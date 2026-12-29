package workspace

import "regexp"

// CopyKey is the one key of a copy on its runner: the key of its job lock,
// its busy count, its record of use, its start markers and its temps
// outside the runner's folder, and of every part of it isolation lists.
// It is the workspace's id, or the session's for a job with no workspace
// (hook or legacy traffic). A copy's folder is named by its space id, which
// a copy made by an older release may have as something else (a job id);
// isolation maps it to the key when it reads the copy's record, and nothing
// above isolation keys a copy by its space id.
//
// Its field is unexported, so a plain string, a space id among them, never
// passes for a key: KeyOf makes one from a job's workspace and session, and
// ParseKey reads back one the runner or a record stored
// (TestCopyKeyIsBuiltInTwoPlaces holds that).
type CopyKey struct{ s string }

// KeyOf is the key of the copy a job of workspace and session runs in: the
// workspace, or the session when the job names no workspace. It is the one
// rule; queue.CopyKey is it too.
func KeyOf(workspace, session string) CopyKey {
	if workspace != "" {
		return CopyKey{workspace}
	}
	return CopyKey{session}
}

// keyShape is the shape of a key the runner names a file or folder by.
var keyShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// ParseKey reads back a key that was stored: in a copy's record, or as the
// name of the runner's own file or folder it keyed by it. It refuses a name
// of another shape.
func ParseKey(s string) (CopyKey, bool) {
	if !keyShape.MatchString(s) {
		return CopyKey{}, false
	}
	return CopyKey{s}, true
}

// String is the key as a name: a file's, a folder's, a log line's.
func (k CopyKey) String() string { return k.s }

// IsZero says k names no copy.
func (k CopyKey) IsZero() bool { return k.s == "" }

// Named says k has the shape a file or folder may be named by.
func (k CopyKey) Named() bool { return keyShape.MatchString(k.s) }
