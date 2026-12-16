package settings

// A setting's Version is a hash of its value: it says whether two reads
// differ, never which is newer. The settings version (Revision) moves up by
// one with every change, so a client can order two answers by it. The
// functions here read or write a setting together with the settings version
// that value belongs to, from one read of the store.

// NoRevision is the settings version of a store that keeps none, such as
// the settings files, or of a call that failed.
const NoRevision int64 = -1

// revisionReader is a store that reads a setting and the settings version it
// belongs to at one moment (DB, Remote).
type revisionReader interface {
	PolicyAt() (Policy, Version, int64, error)
	InstructionsAt() (string, Version, int64, error)
}

// revisionWriter is a store whose writes answer with the settings version
// what they stored belongs to (DB).
type revisionWriter interface {
	SetPolicyAt(p Policy, match Version) (Policy, Version, int64, error)
	ChangePolicyAt(change Policy, match Version) (Policy, Version, int64, error)
	SetInstructionsAt(text string, match Version) (Version, int64, error)
}

// PolicyAt is s's policy and the settings version it belongs to, from one
// read. The version is NoRevision when s keeps none.
func PolicyAt(s Store) (Policy, Version, int64, error) {
	if r, ok := s.(revisionReader); ok {
		return r.PolicyAt()
	}
	p, v, err := s.Policy()
	return p, v, NoRevision, err
}

// InstructionsAt is s's instructions and the settings version they belong
// to, as PolicyAt.
func InstructionsAt(s Store) (string, Version, int64, error) {
	if r, ok := s.(revisionReader); ok {
		return r.InstructionsAt()
	}
	text, v, err := s.Instructions()
	return text, v, NoRevision, err
}

// SetPolicyAt is s.SetPolicy with the settings version the stored policy
// belongs to: the one the change made, or the current one when nothing
// changed. NoRevision when s keeps none.
func SetPolicyAt(s Store, p Policy, match Version) (Policy, Version, int64, error) {
	if w, ok := s.(revisionWriter); ok {
		return w.SetPolicyAt(p, match)
	}
	out, v, err := s.SetPolicy(p, match)
	return out, v, NoRevision, err
}

// ChangePolicyAt is ChangePolicy with the settings version, as SetPolicyAt.
func ChangePolicyAt(s Store, change Policy, match Version) (Policy, Version, int64, error) {
	if w, ok := s.(revisionWriter); ok {
		return w.ChangePolicyAt(change, match)
	}
	out, v, err := ChangePolicy(s, change, match)
	return out, v, NoRevision, err
}

// SetInstructionsAt is s.SetInstructions with the settings version, as
// SetPolicyAt.
func SetInstructionsAt(s Store, text string, match Version) (Version, int64, error) {
	if w, ok := s.(revisionWriter); ok {
		return w.SetInstructionsAt(text, match)
	}
	v, err := s.SetInstructions(text, match)
	return v, NoRevision, err
}
