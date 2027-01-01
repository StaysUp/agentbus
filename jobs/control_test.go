package jobs

import (
	"net/http"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A machine reads which control it reached before it joins: the same id on
// every answer, which names nothing of the record's owner, and whether control
// knows the machine.
func TestControlSaysWhichItIs(t *testing.T) {
	t.Parallel()
	id := ControlID("own_0123456789abcdef")
	if !ControlShape.MatchString(id) || id != ControlID("own_0123456789abcdef") || id == ControlID("own_0123456789abcdee") || id == "ctl_0123456789abcdef" {
		t.Fatalf("control's id: %q", id)
	}
	srv := newServer(t)
	known := queue.NewID("con_")
	if enrolled := enrollOn(t, srv, 1, known); enrolled.Control != testControl {
		t.Errorf("enroll says control %q", enrolled.Control)
	}
	for query, want := range map[string]ControlAnswer{
		"":                                {Control: testControl},
		"?machine=" + known:               {Control: testControl, Known: true},
		"?machine=" + queue.NewID("con_"): {Control: testControl},
	} {
		var got ControlAnswer
		if code := send(t, srv, "", "GET", "/api/v0/runner/join"+query, nil, &got); code != http.StatusOK || got != want {
			t.Errorf("%q: %d %+v, want %+v", query, code, got, want)
		}
	}
	if code := send(t, srv, "", "GET", "/api/v0/runner/join?machine=../x", nil, nil); code != http.StatusBadRequest {
		t.Errorf("a machine of another shape: %d", code)
	}
}
