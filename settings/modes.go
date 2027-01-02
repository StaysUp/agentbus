package settings

// The modes a turn runs in, as its job names them (queue.TurnMode): where its
// edits land. Direct works in the folder as it is. Copy, retired in 0.7.7,
// worked in a copy behind the wall. What the turn may do is its key's lines'
// to say (policy.Decide).
const (
	ModeDirect = "direct"
	ModeCopy   = "copy"
)
