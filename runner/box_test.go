package runner

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// The runner asks its engine for no wall, no cache of the agent's own and no lift of
// a boxed scratch, whatever the job says of the box. It never probed for a wall, and
// needs no answer of a probe to run one.
func TestNoTurnIsRunInTheBox(t *testing.T) {
	r := &Runner{cfg: Config{Scratch: "/work/scratch", Caches: "/work/caches"}}
	for _, job := range []string{
		`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_key":"key_0123456789abcdef"}}`,
		`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_key":"key_0123456789abcdef","wall":"copy"}}`,
		`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_box":"off"}}`,
		`{"kind":"turn","spec":{"agent":"claude","folder_ref":"fld_1","agent_box":"none"}}`,
		`{"kind":"turn","spec":{"agent":"claude","scratch":"s1","workspace":"s1","scratch_boxed":true,"wall":"copy"}}`,
		`{"kind":"turn","spec":{"agent":"shell","scratch":"s1","workspace":"s1","agent_box":"none","scratch_boxed":true}}`,
	} {
		var j queue.Job
		if err := json.Unmarshal([]byte(job), &j); err != nil {
			t.Fatal(err)
		}
		req := r.request(context.Background(), &attempt{job: j, ws: &queue.Workspace{Kind: queue.WorkspaceFolder}})
		if req.Boxed || req.BoxedScratch != "" || req.WallNoSockets || req.Cache != "" {
			t.Errorf("%s: boxed %v, lifts %q, cache %q; want none of the box", job, req.Boxed, req.BoxedScratch, req.Cache)
		}
	}
}
