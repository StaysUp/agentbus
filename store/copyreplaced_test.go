package store

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A session's next turn is to be told of its new copy when a turn of it, a
// command included, ran in a copy removed since, and no turn that reached its
// model came after, and at no other time (Continuation.CopyReplaced).
func TestCopyReplaced(t *testing.T) {
	const ws, other = "ws_00000000000000aa", "ws_00000000000000bb"
	exit := func(n int) *int { return &n }
	start := func(s, turn string) event.Event {
		return event.Event{Kind: event.TurnStarted, Session: s, Turn: turn, Workspace: ws, Harness: "claude"}
	}
	asked := func(s, turn string) event.Event {
		return event.Event{Kind: event.ModelRequested, Session: s, Turn: turn, Exchange: "x" + turn}
	}
	answered := func(s, turn string, status int) event.Event {
		return event.Event{Kind: event.ModelResponded, Session: s, Turn: turn, Exchange: "x" + turn, Status: status}
	}
	side := func(e event.Event) event.Event { e.Side = true; return e }
	ended := func(s, turn string, code int) event.Event {
		return event.Event{Kind: event.RunEnded, Session: s, Turn: turn, Hold: "h" + turn, ExitCode: exit(code)}
	}
	// ran is a turn that reached its model.
	ran := func(s, turn string) []event.Event {
		return []event.Event{start(s, turn), asked(s, turn), answered(s, turn, 200), ended(s, turn, 0)}
	}
	closed := func(w string) event.Event { return event.Event{Kind: event.WorkspaceClosed, Workspace: w} }
	list := func(parts ...any) (out []event.Event) {
		for _, p := range parts {
			switch p := p.(type) {
			case event.Event:
				out = append(out, p)
			case []event.Event:
				out = append(out, p...)
			}
		}
		return out
	}
	command := func(turn string) []event.Event {
		e := start("s", turn)
		e.Continuity = "none"
		return []event.Event{e, ended("s", turn, 0)}
	}
	for name, tc := range map[string]struct {
		evs  []event.Event
		want bool
	}{
		"no turn yet":                      {list(event.Event{Kind: event.SessionCreated, Session: "s", Workspace: ws}, closed(ws)), false},
		"the same copy":                    {list(ran("s", "t1")), false},
		"closed":                           {list(ran("s", "t1"), closed(ws)), true},
		"closed twice":                     {list(ran("s", "t1"), closed(ws), closed(ws)), true},
		"another workspace closed":         {list(ran("s", "t1"), closed(other)), false},
		"a put-away that kept it":          {list(ran("s", "t1"), event.Event{Kind: event.WorkspaceKept, Workspace: ws}), false},
		"a close that failed":              {list(ran("s", "t1"), event.Event{Kind: event.WorkspaceFailed, Workspace: ws}), false},
		"told already":                     {list(ran("s", "t1"), closed(ws), ran("s", "t2")), false},
		"told, then closed again":          {list(ran("s", "t1"), closed(ws), ran("s", "t2"), closed(ws)), true},
		"another session told":             {list(ran("s", "t1"), closed(ws), ran("s2", "t2")), true},
		"a session new since the close":    {list(ran("s2", "t1"), closed(ws), event.Event{Kind: event.SessionCreated, Session: "s", Workspace: ws}), false},
		"the turn since was refused":       {list(ran("s", "t1"), closed(ws), start("s", "t2"), asked("s", "t2"), answered("s", "t2", 429), ended("s", "t2", 1)), true},
		"the vendor was not reached":       {list(ran("s", "t1"), closed(ws), start("s", "t2"), asked("s", "t2"), answered("s", "t2", 0), ended("s", "t2", 0)), true},
		"only a side call was answered":    {list(ran("s", "t1"), closed(ws), start("s", "t2"), side(asked("s", "t2")), side(answered("s", "t2", 200)), ended("s", "t2", 1)), true},
		"the turn since ran no model":      {list(ran("s", "t1"), closed(ws), command("t2")), true},
		"calls no gateway saw, told":       {list(start("s", "t1"), ended("s", "t1", 0), closed(ws), start("s", "t2"), ended("s", "t2", 0)), false},
		"calls no gateway saw, closed":     {list(start("s", "t1"), ended("s", "t1", 0), closed(ws)), true},
		"calls no gateway saw, it failed":  {list(start("s", "t1"), ended("s", "t1", 0), closed(ws), start("s", "t2"), ended("s", "t2", 1)), true},
		"no earlier turn reached a model":  {list(start("s", "t1"), asked("s", "t1"), answered("s", "t1", 500), ended("s", "t1", 1), closed(ws)), true},
		"only a command before":            {list(command("t1"), closed(ws)), true},
		"only commands, before and since":  {list(command("t1"), closed(ws), command("t2")), true},
		"only a command before, told":      {list(command("t1"), closed(ws), ran("s", "t2")), false},
		"only a command, in the new copy":  {list(ran("s2", "t1"), closed(ws), command("t2")), false},
		"only a command, the same copy":    {list(command("t1")), false},
		"a command since the told turn":    {list(ran("s", "t1"), closed(ws), ran("s", "t2"), command("t3")), false},
		"stopped after its model answered": {list(ran("s", "t1"), closed(ws), start("s", "t2"), asked("s", "t2"), answered("s", "t2", 200), ended("s", "t2", 143)), false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
			for i, e := range tc.evs {
				e.ID, e.Time = "e"+strconv.Itoa(i), at.Add(time.Duration(i)*time.Second)
				mustAppend(t, s, e)
			}
			if c, err := s.Continuation("s"); err != nil || c.CopyReplaced != tc.want {
				t.Errorf("copy replaced %v (%v), want %v", c.CopyReplaced, err, tc.want)
			}
		})
	}
}

// A discard is told by the same rule as a removed copy
// (Continuation.CopyReset): after a turn of the session, a command included,
// and until a turn reached its model. A discard of a copy that was then
// removed is not told apart: the removal says it. Transcript marks each turn
// whose copy was removed or reset since, told or not.
func TestCopyReset(t *testing.T) {
	const ws, other = "ws_00000000000000aa", "ws_00000000000000bb"
	code := 0
	turn := func(s, turn string) []event.Event {
		return []event.Event{{Kind: event.TurnStarted, Session: s, Turn: turn, Workspace: ws, Harness: "claude", Text: turn},
			{Kind: event.ModelRequested, Session: s, Turn: turn, Exchange: "x" + turn},
			{Kind: event.ModelResponded, Session: s, Turn: turn, Exchange: "x" + turn, Status: 200},
			{Kind: event.RunEnded, Session: s, Turn: turn, Hold: "h" + turn, ExitCode: &code}}
	}
	command := func(id string) []event.Event {
		return []event.Event{{Kind: event.TurnStarted, Session: "s", Turn: id, Workspace: ws, Harness: "shell", Text: id, Continuity: "none"},
			{Kind: event.RunEnded, Session: "s", Turn: id, Hold: "h" + id, ExitCode: &code}}
	}
	refused := turn("s", "t2")
	refused[2].Status, refused[3].ExitCode = 429, new(int)
	*refused[3].ExitCode = 1
	discard := []event.Event{{Kind: event.WorkspaceDiscarded, Workspace: ws, Discarded: &event.Discarded{ResetTo: "base"}}}
	elsewhere := []event.Event{{Kind: event.WorkspaceDiscarded, Workspace: other, Discarded: &event.Discarded{ResetTo: "base"}}}
	closed := []event.Event{{Kind: event.WorkspaceClosed, Workspace: ws}}
	failed := []event.Event{{Kind: event.WorkspaceFailed, Workspace: ws}}
	updated := []event.Event{{Kind: event.WorkspaceUpdated, Workspace: ws, Updated: &event.Updated{Result: "updated", From: "a", To: "b"}}}
	applied := []event.Event{{Kind: event.WorkspaceApplied, Workspace: ws, Turn: "t1", Applied: &event.Applied{Result: "applied"}}}
	for name, tc := range map[string]struct {
		evs             []([]event.Event)
		replaced, reset bool
		gone            string // the turns whose files may be gone, by Transcript
	}{
		"the same copy":                     {[][]event.Event{turn("s", "t1")}, false, false, ""},
		"a discard":                         {[][]event.Event{turn("s", "t1"), discard}, false, true, "t1"},
		"a discard of another workspace":    {[][]event.Event{turn("s", "t1"), elsewhere}, false, false, ""},
		"a discard that failed":             {[][]event.Event{turn("s", "t1"), failed}, false, false, ""},
		"an update":                         {[][]event.Event{turn("s", "t1"), updated}, false, false, ""},
		"an apply":                          {[][]event.Event{turn("s", "t1"), applied}, false, false, ""},
		"a discard before the session":      {[][]event.Event{turn("s2", "t1"), discard, turn("s", "t2")}, false, false, ""},
		"another session's turn since":      {[][]event.Event{turn("s", "t1"), discard, turn("s2", "t2")}, false, true, "t1"},
		"told of a discard":                 {[][]event.Event{turn("s", "t1"), discard, turn("s", "t2")}, false, false, "t1"},
		"the turn since was refused":        {[][]event.Event{turn("s", "t1"), discard, refused}, false, true, "t1"},
		"told, then discarded again":        {[][]event.Event{turn("s", "t1"), discard, turn("s", "t2"), discard}, false, true, "t1 t2"},
		"only a command before":             {[][]event.Event{command("t1"), discard}, false, true, "t1"},
		"a command since":                   {[][]event.Event{turn("s", "t1"), discard, command("t2")}, false, true, "t1"},
		"a discard, then a close":           {[][]event.Event{turn("s", "t1"), discard, closed}, true, false, "t1"},
		"a close, a command, a discard":     {[][]event.Event{turn("s", "t1"), closed, command("t2"), discard}, true, true, "t1 t2"},
		"told of a close, then a discard":   {[][]event.Event{turn("s", "t1"), closed, turn("s", "t2"), discard}, false, true, "t1 t2"},
		"told of a close":                   {[][]event.Event{turn("s", "t1"), closed, turn("s", "t2")}, false, false, "t1"},
		"two turns since the told one, too": {[][]event.Event{turn("s", "t1"), closed, turn("s", "t2"), turn("s", "t3")}, false, false, "t1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			at, n := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), 0
			for _, evs := range tc.evs {
				for _, e := range evs {
					n++
					e.ID, e.Time = "e"+strconv.Itoa(n), at.Add(time.Duration(n)*time.Second)
					mustAppend(t, s, e)
				}
			}
			if c, err := s.Continuation("s"); err != nil || c.CopyReplaced != tc.replaced || c.CopyReset != tc.reset {
				t.Errorf("replaced %v, reset %v (%v), want %v and %v", c.CopyReplaced, c.CopyReset, err, tc.replaced, tc.reset)
			}
			turns, err := s.Transcript("s")
			if err != nil {
				t.Fatal(err)
			}
			var gone []string
			for _, tt := range turns {
				if tt.CopyGone {
					gone = append(gone, tt.Turn)
				}
			}
			if got := strings.Join(gone, " "); got != tc.gone {
				t.Errorf("turns whose copy is gone: %q, want %q", got, tc.gone)
			}
		})
	}
}
