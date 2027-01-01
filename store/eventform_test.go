package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// largeEvents are events with a large value in each field kept beside.
func largeEvents() []event.Event {
	text := strings.Repeat("a line of <output> & \"quotes\" é \u2028 \\n\n", 40)
	in, _ := json.Marshal(map[string]string{"command": text})
	files := []event.ChangedFile{}
	for range 20 {
		files = append(files, event.ChangedFile{Path: "a/file.go"})
	}
	now := time.Unix(1_765_000_000, 0).UTC()
	return []event.Event{
		{ID: "e1", Kind: event.TurnStarted, Session: "s", Turn: "t", Time: now, Text: text, IdempotencyKey: "k1"},
		{ID: "e2", Kind: event.ToolRequested, Session: "s", Turn: "t", Time: now, ToolID: "i1", ToolName: "Bash", ToolInput: in},
		{ID: "e3", Kind: event.ToolCompleted, Session: "s", Turn: "t", Time: now, ToolID: "i1", ToolOutput: text, ToolInput: in, Text: "after"},
		{ID: "e4", Kind: event.TurnChanged, Session: "s", Turn: "t", Time: now, Changes: &event.TurnChanges{Files: files}},
		{ID: "e5", Kind: event.ToolCompleted, Session: "s", Turn: "t", Time: now, ToolID: "i2", ToolOutput: "short"},
		{ID: "e6", Kind: event.ToolCompleted, Session: "s", Turn: "t", Time: now, ToolID: "i3", ToolOutput: noise(1, 400)},
	}
}

// An event reads back byte for byte as the JSON it was stored as, by every
// reader of whole events, and its large fields are out of data.
func TestEventsReadBackWhole(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	var want []string
	for _, e := range largeEvents() {
		out, stored, err := s.Append(e)
		if err != nil || !stored {
			t.Fatal(stored, err)
		}
		b, _ := json.Marshal(out)
		want = append(want, string(b))
	}
	// e1's text is SQL's to read, e5 has nothing long, and e6 would be no
	// smaller in two parts.
	if n := count(t, s, `SELECT COUNT(*) FROM events WHERE beside IS NOT NULL`); n != 3 {
		t.Errorf("%d events have fields beside, want 3", n)
	}
	if n := count(t, s, `SELECT MAX(length(data)) FROM events WHERE beside IS NOT NULL`); n > 400 {
		t.Errorf("an event's data still holds %d bytes", n)
	}
	for name, f := range map[string]Filter{"all": {}, "session": {Session: "s", Only: true}, "turn": {Turn: "t"}, "turn of session": {Turn: "t", TurnSession: "s"},
		"run": {Turn: "t", TurnSession: "s", Run: true}, "session kinds": {Session: "s", Only: true, Kinds: []string{"turn.started", "tool.requested", "tool.completed", "turn.changed"}},
		"turn kinds": {Turn: "t", TurnSession: "s", Kinds: []string{"turn.started", "tool.requested", "tool.completed", "turn.changed"}}} {
		recs, err := s.After(0, f, 100)
		if err != nil || len(recs) != len(want) {
			t.Fatalf("%s: %d events, %v", name, len(recs), err)
		}
		for i, r := range recs {
			if string(r.Data) != want[i] {
				t.Errorf("%s: event %d reads\n%s\nwant\n%s", name, r.Seq, r.Data, want[i])
			}
		}
	}
	// A page is bound by the events' own size, not by what they take.
	if recs, more, err := s.Page(1, Filter{}, 100, len(want[1])+10); err != nil || len(recs) != 1 || !more {
		t.Errorf("a page of one event's bytes: %d events, more %v, %v", len(recs), more, err)
	}
	e, ok, err := s.EventByID("s", "t", "e3")
	if b, _ := json.Marshal(e); err != nil || !ok || string(b) != want[2] {
		t.Errorf("by id: %s %v %v", b, ok, err)
	}
	if evs, err := s.WholeEvents(event.ToolRequested, 0, 10); err != nil || len(evs) != 1 || string(evs[0].ToolInput) != string(largeEvents()[1].ToolInput) {
		t.Errorf("by kind: %+v %v", evs, err)
	}
	// SQL reads every other field as before, and never a cut one's value.
	if n := count(t, s, `SELECT COUNT(*) FROM events WHERE json_valid(data) AND json_extract(data, '$.id') = 'e3' AND json_extract(data, '$.text') = 'after' AND json_extract(data, '$.tool_id') = 'i1'`); n != 1 {
		t.Error("SQL does not find the event by its other fields")
	}
}

// What cannot be joined fails the read: it never reads as an event with a
// placeholder in it.
func TestAnUnreadableEventFails(t *testing.T) {
	good := cutEvent([]byte(`{"a":1,"tool_output":"` + strings.Repeat("word ", 100) + `"}`))
	if good.beside == nil {
		t.Fatal("nothing was cut")
	}
	for name, e := range map[string]eventForm{
		"empty": {good.data, []byte{}}, "no size": {good.data, []byte{1}}, "no form": {good.data, append([]byte{9}, good.beside[1:]...)},
		"cut short": {good.data, good.beside[:len(good.beside)-3]}, "other data": {`{"a":1}`, good.beside}, "moved": {" " + good.data, good.beside},
	} {
		if b, err := e.whole(); err == nil {
			t.Errorf("%s reads as %s", name, b)
		}
	}
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	if _, _, err := s.Append(largeEvents()[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`UPDATE events SET beside = x'01ff'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.After(0, Filter{}, 10); !errors.Is(err, errHeld) {
		t.Errorf("a page with an unreadable event: %v", err)
	}
}

// Every statement of this package that hands an event's data to Go hands its
// beside with it: data alone can hold a placeholder. SQL that reads a field of
// data (json_extract and the like) needs no beside.
func TestDataIsReadWithBeside(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	column := regexp.MustCompile(`(?:SELECT|,)\s+(?:\w+\.)?data\b\s*(?:FROM\b|,\s*((?:\w+\.)?beside)?)`)
	seen, found := map[string]bool{}, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range column.FindAllSubmatchIndex(src, -1) {
			found++
			if line, _, _ := strings.Cut(string(src[m[0]:]), "\n"); m[2] < 0 && !dataForSQL[line] {
				t.Errorf("%s:%d reads data without beside: %s", f, 1+strings.Count(string(src[:m[0]]), "\n"), line)
			} else if m[2] < 0 {
				seen[line] = true
			}
		}
	}
	for line := range dataForSQL {
		if !seen[line] {
			t.Errorf("no statement is listed as %q any more", line)
		}
	}
	if found < 15 {
		t.Errorf("found %d statements that read data: the pattern no longer sees them", found)
	}
}

// dataForSQL are the reads of data alone, each a subquery that only the same
// statement's SQL takes a field from, and one line that is no SQL.
var dataForSQL = map[string]bool{
	", data FROM events WHERE session = ?1 AND turn = ?2":                                               true, // LastAnswer
	", data FROM last WHERE kind = 'vendor.called'":                                                     true, // LastAnswer
	", r.data FROM last JOIN events r ON r.session = ?1 AND r.turn = ?2 AND r.kind = 'model.responded'": true, // LastAnswer
	"SELECT data FROM events":                                                                           true, // Continuation
	", data, err := e.CleanJSON()":                                                                      true, // Go, not SQL
}
