package wall

import (
	"slices"
	"testing"

	"github.com/staysup/agentbus/proctag"
)

// The turn's tag (proctag) passes the wall as it is: the wall's own Node.js
// and srt carry it, and so does the command inside. A turn's end stops every
// process that carries it, the wall's own included.
func TestTurnTagPassesTheWall(t *testing.T) {
	tag := append(proctag.Env("t_0123456789abcdef", "ws_0123456789abcdef"), proctag.Within+"=t_00000000000000aa")
	walled := Environ(append([]string{"PATH=/usr/bin", "A=1"}, tag...))
	for _, kv := range tag {
		if !slices.Contains(walled, kv) {
			t.Errorf("the wall's Node.js does not get %s: %q", kv, walled)
		}
		if slices.Contains(walled, heldEnv+kv) {
			t.Errorf("%s is held, not passed: %q", kv, walled)
		}
	}
	inside := CommandEnv(walled)
	if got := proctag.From(inside); !slices.Equal(got, tag) {
		t.Errorf("the command's tag %q, want %q", got, tag)
	}
}
