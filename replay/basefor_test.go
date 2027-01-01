package replay

import (
	"bytes"
	"testing"

	"github.com/staysup/agentbus/store"
)

// callCounter counts the calls a Replayer reads of its source.
type callCounter struct {
	*fakeSource
	reads int
}

func (c *callCounter) CallContext(x string, full bool) (store.CallContext, bool, error) {
	c.reads++
	return c.fakeSource.CallContext(x, full)
}

// The history BaseFor builds before a turn starts is the one the turn's
// first model call carries: it reads no call of the earlier turn again
// (#1035). Once the turn's attempt ends (Forget), it is gone.
func TestBaseForKeepsTheHistoryForTheTurn(t *testing.T) {
	for _, calls := range []bool{true, false} {
		src, _ := twoTurns(t)
		src.order = src.order[1:] // t2 has not started yet
		c := &callCounter{fakeSource: src}
		r := New(c)
		plan, err := r.BaseFor("s", "t2")
		if err != nil || plan.Turn != "t1" {
			t.Fatalf("plan %+v, %v", plan, err)
		}
		built := c.reads
		if built == 0 {
			t.Fatal("BaseFor read no call")
		}
		src.order = append([]string{"t2"}, src.order...) // t2's turn.started
		if calls {
			rw := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
			if rw.Refuse != nil || rw.Body == nil {
				t.Fatalf("refused or unchanged: %+v", rw.Events)
			}
			if c.reads != built {
				t.Fatalf("the first model call read %d calls again", c.reads-built)
			}
			// The same body as a history built at the call.
			again, _ := twoTurns(t)
			if got := New(again).Rewrite("s", "t2", []byte(t2First("which word?")), allBetas); !bytes.Equal(got.Body, rw.Body) {
				t.Fatalf("the kept history differs from one built at the call:\n%s\n%s", rw.Body, got.Body)
			}
		}
		r.Forget("s", "t2")
		r.mu.Lock()
		kept := len(r.hists) + len(r.bases)
		r.mu.Unlock()
		if kept != 0 {
			t.Fatalf("with calls %v: %d entries outlive the turn", calls, kept)
		}
	}
}
