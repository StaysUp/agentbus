package runner

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/replay"
	"github.com/staysup/agentbus/store"
)

// The history read through the reads of protocol 29 is the one the code
// before them built, byte for byte, for each of the three formats (#1035).
// testdata/history holds, for each, a session played over its budget and the
// request its next turn's first call got, both made by the code before
// (replay's TestWriteHistoryFixture, run at 129781bd). Here control's record
// holds that session, and the runner reads it from control.

// historyFixture is replay's historyFixtureOf, as its test writes it.
type historyFixture struct {
	Format string  `json:"format"`
	Share  float64 `json:"share"`
	Turns  []struct {
		ID     string `json:"id"`
		Prompt string `json:"prompt"`
		From   string `json:"from"`
		Calls  []struct {
			Exchange string `json:"exchange"`
			Vendor   string `json:"vendor"`
			Top      string `json:"top"`
			Pieces   []struct {
				Kind  string `json:"kind"`
				Label string `json:"label"`
				JSON  string `json:"json"`
			} `json:"pieces"`
			Status int    `json:"status"`
			Stop   string `json:"stop"`
			Reply  string `json:"reply"`
		} `json:"calls"`
	} `json:"turns"`
	Next struct {
		ID     string `json:"id"`
		Prompt string `json:"prompt"`
		From   string `json:"from"`
	} `json:"next"`
	Request string `json:"request"`
}

// storeHistoryFixture records f's turns in st as replay's storeFixture does.
func storeHistoryFixture(t *testing.T, st *store.Store, f historyFixture) {
	t.Helper()
	now := time.Unix(1_800_000_000, 0).UTC()
	zero := 0
	for _, tr := range f.Turns {
		evs := []event.Event{{ID: "ts-" + tr.ID, Kind: event.TurnStarted, Session: "s1", Turn: tr.ID, Time: now, Text: tr.Prompt, ReplayFrom: tr.From}}
		for _, c := range tr.Calls {
			evs = append(evs,
				event.Event{ID: "rq-" + c.Exchange, Kind: event.ModelRequested, Session: "s1", Turn: tr.ID, Exchange: c.Exchange, Time: now},
				event.Event{ID: "rs-" + c.Exchange, Kind: event.ModelResponded, Session: "s1", Turn: tr.ID, Exchange: c.Exchange, Time: now, Status: c.Status, StopReason: c.Stop})
			req := body.Request{Top: json.RawMessage(c.Top)}
			for _, p := range c.Pieces {
				req.Pieces = append(req.Pieces, body.Piece{Kind: p.Kind, Label: p.Label, JSON: json.RawMessage(p.JSON)})
			}
			if err := st.KeepCall(body.Call{Exchange: c.Exchange, Session: "s1", Vendor: c.Vendor, Time: now, Size: len(c.Top), Request: req}); err != nil {
				t.Fatal(err)
			}
			if c.Reply != "" {
				if err := st.KeepReply(body.Reply{Exchange: c.Exchange, Status: c.Status, Stop: c.Stop, Time: now, Message: json.RawMessage(c.Reply)}); err != nil {
					t.Fatal(err)
				}
			}
		}
		evs = append(evs, event.Event{ID: "re-" + tr.ID, Kind: event.RunEnded, Session: "s1", Turn: tr.ID, Time: now, ExitCode: &zero})
		for _, e := range evs {
			if _, _, err := st.Append(e); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestHistoryMatchesTheCodeBefore(t *testing.T) {
	for _, format := range []string{"claude", "codex", "opencode"} {
		t.Run(format, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", "history", format+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var f historyFixture
			if err := json.Unmarshal(b, &f); err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("testdata", "history", format+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			w := newOutboxWorld(t)
			c := newStoreControl(t)
			storeHistoryFixture(t, c.st, f)
			r := w.historyRunner(t, c)
			at := relayedAttempt(r)
			at.job.Turn = f.Next.ID
			r.registerAttempt(at)
			h := NewHistory(w.st)
			h.Use(r)
			rp := map[string]func(replay.Source) *replay.Replayer{"claude": replay.New, "codex": replay.NewCodex, "opencode": replay.NewChatCompletions}[format](h)
			plan, err := rp.BaseFor("s1", f.Next.ID)
			if err != nil || plan.Turn != f.Next.From {
				t.Fatalf("plan %+v, %v", plan, err)
			}
			start := event.Event{ID: "ts-" + f.Next.ID, Kind: event.TurnStarted, Session: "s1", Turn: f.Next.ID, Time: time.Unix(1_800_000_000, 0).UTC(),
				Text: f.Next.Prompt, ReplayFrom: f.Next.From, HistoryBudget: f.Share}
			for _, st := range []*store.Store{w.st, c.st} {
				if _, _, err := st.Append(start); err != nil {
					t.Fatal(err)
				}
			}
			rw := rp.Rewrite("s1", f.Next.ID, []byte(f.Request), gateway.Betas{InlineTools: true, TurnControl: true})
			if rw.Refuse != nil {
				t.Fatalf("refused: %s", rw.Refuse.Body)
			}
			if !bytes.Equal(rw.Body, want) {
				t.Fatalf("the history read through control differs from the code before's:\n got %s\nwant %s", rw.Body, want)
			}
			c.mu.Lock()
			t.Logf("%d reads, %d bytes", c.reads, c.bytes)
			c.mu.Unlock()
		})
	}
}
