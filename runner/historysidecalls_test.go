package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/store"
)

// A turn whose own line got no answer has the turn before it in its history,
// whatever became of its side calls (replay's notReached). Control's walk
// goes on to that turn in the same stream, so a session with many such turns
// is continued in as few reads as one with none, and the history is the one
// control's own store builds, byte for byte, in each of the three formats.

// sideFormat is how a format's requests are made here.
type sideFormat struct {
	vendor string
	split  func([]byte) (body.Request, error)
	replay func(replay.Source) *replay.Replayer
	// side is a request that offers no tools.
	side string
}

var sideFormats = map[string]sideFormat{
	"claude": {"anthropic", anthropic.Adapter{}.Split, replay.New,
		`{"model":"claude-x","max_tokens":1,"messages":[{"role":"user","content":"a title"}]}`},
	"codex": {"openai", openai.Adapter{}.Split, replay.NewCodex,
		`{"model":"gpt-x","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"a title"}]}]}`},
	"opencode": {"chatcompletions", chatcompletions.Adapter{}.Split, replay.NewChatCompletions,
		`{"model":"glm","messages":[{"role":"user","content":"a title"}],"stream":true}`},
}

// sideCall is one call of a turn seeded by sideTurn: which request, and the
// vendor's status.
type sideCall struct {
	what   string // side, main (the turn's own line), or other (tools, another program's words)
	status int
}

// sideTurn is what each turn added to the fixture's session did: its calls,
// oldest first, or a command (shell).
type sideTurn struct {
	calls []sideCall
	shell bool
}

// addTurns records n turns after the fixture's in st, the i-th as
// kinds[i%len(kinds)], and answers the last one's id and all ids.
func addTurns(t testing.TB, st *store.Store, f historyFixture, fm sideFormat, n int, kinds []sideTurn) (last string, ids []string) {
	t.Helper()
	now := time.Unix(1_800_000_100, 0).UTC()
	last = f.Next.From
	var evs []event.Event
	one := 1
	for i := range n {
		id, prompt := fmt.Sprintf("f%d", i), fmt.Sprintf("failed turn %d", i)
		k := kinds[i%len(kinds)]
		start := event.Event{ID: "ts-" + id, Kind: event.TurnStarted, Session: "s1", Turn: id, Time: now, Text: prompt, ReplayFrom: last}
		end := event.Event{ID: "re-" + id, Kind: event.RunEnded, Session: "s1", Turn: id, Time: now, ExitCode: &one}
		if k.shell {
			start.Continuity, start.ReplayFrom, end.Output, end.OutputBytes = "none", "", "built\n", 6
			evs = append(evs, start, event.Event{ID: "rt-" + id, Kind: event.RunStarted, Session: "s1", Turn: id, Time: now}, end)
			last, ids = id, append(ids, id)
			continue
		}
		evs = append(evs, start)
		for j, c := range k.calls {
			x := fmt.Sprintf("x-%s-%d", id, j)
			raw := fm.side
			switch c.what {
			case "main":
				raw = strings.ReplaceAll(f.Request, f.Next.Prompt, prompt)
			case "other":
				raw = strings.ReplaceAll(f.Request, f.Next.Prompt, "another program's words")
			}
			req, err := fm.split([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			if err := st.KeepCall(body.Call{Exchange: x, Session: "s1", Vendor: fm.vendor, Time: now, Size: len(raw), Request: req}); err != nil {
				t.Fatal(err)
			}
			evs = append(evs,
				event.Event{ID: "rq-" + x, Kind: event.ModelRequested, Session: "s1", Turn: id, Exchange: x, Time: now},
				event.Event{ID: "rs-" + x, Kind: event.ModelResponded, Session: "s1", Turn: id, Exchange: x, Time: now, Status: c.status, StopReason: "end_turn"})
		}
		evs = append(evs, end)
		last, ids = id, append(ids, id)
	}
	if _, err := st.AppendOnceAll(evs); err != nil {
		t.Fatal(err)
	}
	return last, ids
}

func readFixture(t testing.TB, format string) historyFixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "history", format+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f historyFixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// continueAfter continues f's session after n turns of kinds through a
// runner, and answers control's reads, their bytes and the turns one
// turn_record stream of the last of them holds. The history is checked
// against control's own; answered says it holds the fixture's last turn, the
// last one the model answered.
func continueAfter(t *testing.T, format string, f historyFixture, n int, kinds []sideTurn, answered bool) (reads, size int, walked []string) {
	t.Helper()
	fm := sideFormats[format]
	w := newOutboxWorld(t)
	c := newStoreControl(t)
	storeHistoryFixture(t, c.st, f)
	last, _ := addTurns(t, c.st, f, fm, n, kinds)
	r := w.historyRunner(t, c)
	at := relayedAttempt(r)
	at.job.Turn = f.Next.ID
	r.registerAttempt(at)
	h := NewHistory(w.st)
	h.Use(r)
	rp, local := fm.replay(h), fm.replay(c.st)
	want, wantErr := local.BaseFor("s1", f.Next.ID)
	plan, err := rp.BaseFor("s1", f.Next.ID)
	if fmt.Sprint(err) != fmt.Sprint(wantErr) || fmt.Sprintf("%+v", plan) != fmt.Sprintf("%+v", want) {
		t.Fatalf("the plan through the runner is %+v, %v; control's own %+v, %v", plan, err, want, wantErr)
	}
	start := event.Event{ID: "ts-" + f.Next.ID, Kind: event.TurnStarted, Session: "s1", Turn: f.Next.ID, Time: time.Unix(1_800_000_200, 0).UTC(),
		Text: f.Next.Prompt, ReplayFrom: last, HistoryBudget: f.Share}
	for _, st := range []*store.Store{w.st, c.st} {
		if _, _, err := st.Append(start); err != nil {
			t.Fatal(err)
		}
	}
	betas := gateway.Betas{InlineTools: true, TurnControl: true}
	got, own := rp.Rewrite("s1", f.Next.ID, []byte(f.Request), betas), local.Rewrite("s1", f.Next.ID, []byte(f.Request), betas)
	if (got.Refuse == nil) != (own.Refuse == nil) || !bytes.Equal(got.Body, own.Body) {
		t.Fatalf("the history read through the runner differs from control's own:\n got %s\nwant %s", got.Body, own.Body)
	}
	if answered && !bytes.Contains(got.Body, []byte("Done with turn 8.")) {
		t.Fatalf("the history does not hold the last answered turn: %s", got.Body)
	}
	c.mu.Lock()
	reads, size = c.reads, c.bytes
	c.mu.Unlock()
	if err := jobs.Stream(c.st, jobs.HistoryRead{Op: jobs.ReadTurnRecord, Session: "s1", Turn: last}, func(e jobs.HistoryEntry) error {
		if e.Turn != "" && !slices.Contains(walked, e.Turn) {
			walked = append(walked, e.Turn)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return reads, size, walked
}

func TestASideCallsAnswerDoesNotStopTheWalk(t *testing.T) {
	answered, refused := sideCall{"side", 200}, sideCall{"main", 503}
	for _, format := range []string{"claude", "codex", "opencode"} {
		f := readFixture(t, format)
		for _, tc := range []struct {
			name  string
			kinds []sideTurn
		}{
			{"only a side call, answered", []sideTurn{{calls: []sideCall{answered}}}},
			{"only a side call, refused", []sideTurn{{calls: []sideCall{{"side", 503}}}}},
			{"a side call answered, its own line refused", []sideTurn{{calls: []sideCall{answered, refused}}}},
			{"its own line refused, a side call answered", []sideTurn{{calls: []sideCall{refused, answered}}}},
			{"mixed with commands and turns of no call", []sideTurn{{calls: []sideCall{answered}}, {shell: true}, {}, {calls: []sideCall{refused, answered}}}},
		} {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				none, _, _ := continueAfter(t, format, f, 0, tc.kinds, true)
				for _, n := range []int{1, 8} {
					reads, size, walked := continueAfter(t, format, f, n, tc.kinds, true)
					t.Logf("%d turns: %d reads, %d bytes, one stream holds %v", n, reads, size, walked)
					// session_turns is asked for too once a turn leans on
					// the one before it.
					if reads > none+1 {
						t.Errorf("%d such turns: control is read %d times, %d times with none", n, reads, none)
					}
					// The walk ends at the last turn the model answered.
					if len(walked) != n+1 || walked[n] != f.Next.From {
						t.Errorf("one stream holds the turns %v, want the %d and then %s alone", walked, n, f.Next.From)
					}
				}
			})
		}
		// A call that offers tools and was answered stops the walk, as it
		// may be the turn's own line: codex's offers them in an input item
		// (additional_tools), not in its list of tools. Here it is another
		// program's, and the runner reads the turn before it on its own.
		t.Run(format+"/another program's call answered", func(t *testing.T) {
			_, _, walked := continueAfter(t, format, f, 2, []sideTurn{{calls: []sideCall{{"other", 200}, refused}}}, false)
			if len(walked) != 1 {
				t.Errorf("one stream holds the turns %v, want one", walked)
			}
		})
	}
}
