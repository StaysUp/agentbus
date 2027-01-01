package jobs

import (
	"net/http"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// A turn whose workspace only control's record has as a copy is refused as its runner
// starts it: the runner is told the attempt is not its to run, and gets no token for
// it. One in a workspace on the folder starts, and so does one of a session the
// record holds no workspace of.
func TestTheRecordSaysWhereNoTurnRuns(t *testing.T) {
	copied, direct := true, false
	for _, c := range []struct {
		name    string
		sandbox *bool // nil: the record holds no such workspace
		want    int
	}{
		{"a copy", &copied, http.StatusConflict},
		{"the folder", &direct, http.StatusOK},
		{"no workspace", nil, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newOutcomeEnv(t)
			const ws = ids.WorkspaceID("ws_00000000000000aa")
			// Queued first, as by a control that did not look.
			j := makeJob(t, e.q, queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Workspace: ws, Prompt: "hi"})
			if c.sandbox != nil {
				if _, _, err := e.st.Append(event.Event{ID: "wc_1", Kind: event.WorkspaceCreated, Time: time.Now().UTC(), Workspace: string(ws),
					FolderRef: j.Spec.FolderRef, Machine: j.Spec.Machine, Sandbox: c.sandbox}); err != nil {
					t.Fatal(err)
				}
			}
			var taken TakenWork
			if code := send(t, e.srv, e.tok, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Job.ID != j.ID {
				t.Fatalf("take: %d %+v", code, taken.Job)
			}
			var st AttemptStarted
			if code := send(t, e.srv, e.tok, "POST", "/api/v0/runner/attempts/"+taken.Attempt.ID+"/start", AttemptCall{Number: 1, Protocol: ProtocolVersion}, &st); code != c.want || (st.Token != "") != (c.want == http.StatusOK) {
				t.Fatalf("start: %d, a token: %v; want %d", code, st.Token != "", c.want)
			}
			got, err := e.q.Get(queue.DefaultTeam, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if res, _ := queue.ReadResult(got.Result); c.want != http.StatusOK && (got.State != queue.Failed || res.Refused != queue.PlaceNotUsable) {
				t.Errorf("it ended %s, %q", got.State, res.Refused)
			}
		})
	}
}
