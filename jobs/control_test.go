package jobs

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A machine reads which control it reached before it joins: the same id on every
// answer, which names nothing of the record's owner.
//
// It takes no token, so it tells nobody of a machine by its id: who asks by one gets
// what a stranger gets. Who holds the token of a runner this control let in, a removed
// one too, is told so for a proof made for this control, and another control's proof, or
// the hash control itself keeps, proves nothing here.
func TestControlSaysWhichItIs(t *testing.T) {
	t.Parallel()
	id := ControlID("own_0123456789abcdef")
	if !ControlShape.MatchString(id) || id != ControlID("own_0123456789abcdef") || id == ControlID("own_0123456789abcdee") || id == "ctl_0123456789abcdef" {
		t.Fatalf("control's id: %q", id)
	}
	c := newClock()
	srv, s, _ := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), c)
	const machine = "con_00000000000000cc"
	in := enrollOn(t, srv, 1, machine)
	if in.Control != testControl {
		t.Errorf("enroll says control %q", in.Control)
	}
	hash := queue.HashToken(in.Token)
	ask := func(when string) {
		t.Helper()
		for query, want := range map[string]ControlAnswer{
			"":                                {Control: testControl},
			"?machine=" + machine:             {Control: testControl},
			"?machine=" + queue.NewID("con_"): {Control: testControl},
			"?proof=" + queue.RunnerProof(testControl, hash):                              {Control: testControl, Known: true},
			"?proof=" + queue.RunnerProof("ctl_00000000000000ff", hash):                   {Control: testControl},
			"?proof=" + queue.RunnerProof(testControl, queue.HashToken(newRunnerToken())): {Control: testControl},
			"?proof=" + hash: {Control: testControl},
		} {
			var got ControlAnswer
			if code := send(t, srv, "", "GET", "/api/v0/runner/join"+query, nil, &got); code != http.StatusOK || got != want {
				t.Errorf("%s, %q: %d %+v, want %+v", when, query, code, got, want)
			}
		}
	}
	ask("joined")
	c.add(2 * queue.RunnerFresh)
	if err := s.RemoveRunner(machine); err != nil {
		t.Fatal(err)
	}
	ask("removed")
	if code := send(t, srv, "", "GET", "/api/v0/runner/join?proof=../x", nil, nil); code != http.StatusBadRequest {
		t.Errorf("a proof of another shape: %d", code)
	}
}
