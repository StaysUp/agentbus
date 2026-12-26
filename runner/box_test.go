package runner

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// The runner builds the box unless control's job says none, and says it for a
// turn in the folder as it is. A job with nothing said, as an older control
// writes one, with a word no build knows, or in a copy, is in the box.
func TestTheBoxUnlessTheJobSaysNone(t *testing.T) {
	for _, c := range []struct {
		job   string
		copy  bool // the workspace row says a copy
		boxed bool
	}{
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1"}}`, false, true},
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_mode":"direct"}}`, false, true},
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_box":""}}`, false, true},
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_box":"off"}}`, false, true},
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_box":"none"}}`, false, false},
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","isolate":true,"agent_box":"none"}}`, true, true},
		{`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_box":"none"}}`, true, true},
	} {
		var j queue.Job
		if err := json.Unmarshal([]byte(c.job), &j); err != nil {
			t.Fatal(err)
		}
		at := &attempt{job: j, ws: &queue.Workspace{Kind: queue.WorkspaceFolder}}
		if c.copy {
			at.ws.Kind = queue.WorkspaceCopy
		}
		if got := (&Runner{}).boxed(at); got != c.boxed {
			t.Errorf("%s, copy %v: boxed %v, want %v", c.job, c.copy, got, c.boxed)
		}
	}
}
