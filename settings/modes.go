package settings

// The modes a turn runs in, as its job names them (queue.TurnMode). Direct
// works in the folder as it is and reaches every workspace. Copy works in a
// copy behind the wall, reaches only its own copy and the copies its session
// made, and never applies.
const (
	ModeDirect = "direct"
	ModeCopy   = "copy"
)

// MayApply says whether a turn of mode may apply a workspace's changes to the
// person's folder, as far as its mode reaches. madeBySession says the workspace
// is one the turn's session made. A Copy turn applies none: its work lands when
// the person, or the Direct agent whose session made the workspace, applies it. A Direct turn applies one its
// session made. Its key's lines are asked too, by the action applyWorkspace, and
// can only take an apply away here. The owner's own token is no turn, and
// applies.
func MayApply(mode string, madeBySession bool) bool {
	return mode == ModeDirect && madeBySession
}
