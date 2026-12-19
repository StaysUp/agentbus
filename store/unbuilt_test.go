package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// A reply the gateway could not rebuild is kept as body.Unbuilt. Replay reads
// it (Reply finds it), so it knows the reply will never come; everything that
// shows a call's reply shows none, as for a reply never kept. A null with
// white space around it, which a runner's record may send, is the same marker
// and is kept as body.Unbuilt's own bytes, so every reader finds it.
func TestUnbuiltReplyIsNoMessage(t *testing.T) {
	for _, msg := range []string{string(body.Unbuilt), " null\n"} {
		t.Run(msg, func(t *testing.T) { unbuiltIsNoMessage(t, msg) })
	}
}

func unbuiltIsNoMessage(t *testing.T, msg string) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	if err := s.KeepCall(call("x-1", `{"role":"user","content":"null"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Time: time.Unix(1, 0), Message: []byte(msg)}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := s.Reply("x-1")
	if err != nil || !ok || !r.Unbuilt() {
		t.Fatalf("reply %+v %v %v, want body.Unbuilt", r, ok, err)
	}
	c, ok, err := s.CallContext("x-1", true)
	if err != nil || !ok || c.Reply != nil {
		t.Errorf("context %+v %v %v, want no reply", c.Reply, ok, err)
	}
	if _, _, err := s.CallPiece("x-1", 0, true); !errors.Is(err, ErrNoReply) {
		t.Errorf("reply piece err %v, want ErrNoReply", err)
	}
	for _, e := range []event.Event{
		{ID: "e1", Kind: event.ModelRequested, Session: "s1", Turn: "t_1", Exchange: "x-1"},
		{ID: "e2", Kind: event.ModelResponded, Session: "s1", Turn: "t_1", Exchange: "x-1", Text: "the cut answer"},
	} {
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	// With no message kept, the reply's words are searched in its
	// model.responded, as for a reply never kept.
	res := search(t, s, SearchQuery{Q: "cut answer"})
	if len(res.Hits) != 1 || res.Hits[0].Source != "event" || res.Hits[0].Call != "x-1" {
		t.Errorf("hits %+v, want x-1's model.responded", res.Hits)
	}
}
