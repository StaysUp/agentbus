package replay

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// The expected bytes of runner's TestHistoryMatchesTheCodeBefore (#1035):
// for each format, a session played over its budget, and the history its
// next turn's first request gets, made by the code before the runner read
// control's record in pages. Run, at that code, as
//
//	go test ./replay -run TestWriteHistoryFixture -history-fixture <folder>
//
// It writes, for each format, <format>.json, the session as control's store
// records it, and <format>.golden, the request that format's Replayer built
// over that store.
var historyFixture = flag.String("history-fixture", "", "a folder to write each format's played session and its next request to")

// historyFixtureOf is one format's played session and its next turn.
type historyFixtureOf struct {
	Format string        `json:"format"`
	Share  float64       `json:"share"`
	Turns  []fixtureTurn `json:"turns"`
	Next   fixtureTurn   `json:"next"`
	// Request is the next turn's first request, as its agent sends it.
	Request string `json:"request"`
}

// fixtureTurn is one turn of it, oldest first.
type fixtureTurn struct {
	ID     string        `json:"id"`
	Prompt string        `json:"prompt"`
	From   string        `json:"from,omitempty"`
	Calls  []fixtureCall `json:"calls,omitempty"`
}

// fixtureCall is one call of a turn, oldest first. Its bytes are strings:
// encoding/json would compact a raw message and escape <, > and & in it.
type fixtureCall struct {
	Exchange string         `json:"exchange"`
	Vendor   string         `json:"vendor"`
	Top      string         `json:"top"`
	Pieces   []fixturePiece `json:"pieces"`
	Status   int            `json:"status"`
	Stop     string         `json:"stop"`
	Reply    string         `json:"reply,omitempty"`
}

// fixturePiece is a piece of a call.
type fixturePiece struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	JSON  string `json:"json"`
}

// storeFixture records f's turns, and its next turn's start, in st as a
// runner's record holds them.
func storeFixture(st *store.Store, f historyFixtureOf) error {
	now := time.Unix(1_800_000_000, 0).UTC()
	zero := 0
	for _, t := range f.Turns {
		evs := []event.Event{{ID: "ts-" + t.ID, Kind: event.TurnStarted, Session: "s1", Turn: t.ID, Time: now, Text: t.Prompt, ReplayFrom: t.From}}
		for _, c := range t.Calls {
			evs = append(evs,
				event.Event{ID: "rq-" + c.Exchange, Kind: event.ModelRequested, Session: "s1", Turn: t.ID, Exchange: c.Exchange, Time: now},
				event.Event{ID: "rs-" + c.Exchange, Kind: event.ModelResponded, Session: "s1", Turn: t.ID, Exchange: c.Exchange, Time: now, Status: c.Status, StopReason: c.Stop})
			req := body.Request{Top: json.RawMessage(c.Top)}
			for _, p := range c.Pieces {
				req.Pieces = append(req.Pieces, body.Piece{Kind: p.Kind, Label: p.Label, JSON: json.RawMessage(p.JSON)})
			}
			if err := st.KeepCall(body.Call{Exchange: c.Exchange, Session: "s1", Vendor: c.Vendor, Time: now, Size: len(c.Top), Request: req}); err != nil {
				return err
			}
			if c.Reply != "" {
				if err := st.KeepReply(body.Reply{Exchange: c.Exchange, Status: c.Status, Stop: c.Stop, Time: now, Message: json.RawMessage(c.Reply)}); err != nil {
					return err
				}
			}
		}
		evs = append(evs, event.Event{ID: "re-" + t.ID, Kind: event.RunEnded, Session: "s1", Turn: t.ID, Time: now, ExitCode: &zero})
		for _, e := range evs {
			if _, _, err := st.Append(e); err != nil {
				return err
			}
		}
	}
	_, _, err := st.Append(event.Event{ID: "ts-" + f.Next.ID, Kind: event.TurnStarted, Session: "s1", Turn: f.Next.ID, Time: now,
		Text: f.Next.Prompt, ReplayFrom: f.Next.From, HistoryBudget: f.Share})
	return err
}

// newFor is the Replayer of format, reading src.
func newFor(format string, src Source) *Replayer {
	switch format {
	case "codex":
		return NewCodex(src)
	case "opencode":
		return NewChatCompletions(src)
	}
	return New(src)
}

func TestWriteHistoryFixture(t *testing.T) {
	if *historyFixture == "" {
		t.Skip("writes test data only when asked (-history-fixture)")
	}
	for _, s := range []struct {
		session
		vendor string
	}{{claudeSession, "anthropic"}, {codexSession, "openai"}, {chatSession, "chatcompletions"}} {
		const turns, budget = 8, 12000
		_, src := s.runSrc(t, turns, budget)
		f := historyFixtureOf{Format: s.name, Share: float64(budget) / float64(settings.ModelWindow(s.model))}
		for i := len(src.order) - 1; i >= 0; i-- {
			id := src.order[i]
			ft := src.turns[id]
			turn := fixtureTurn{ID: id, Prompt: ft.prompt, From: ft.from}
			for j := len(ft.exchanges) - 1; j >= 0; j-- {
				a := ft.exchanges[j]
				c := src.calls[a.Exchange]
				fc := fixtureCall{Exchange: a.Exchange, Vendor: s.vendor, Top: string(c.Request), Status: a.Status, Stop: a.Stop, Reply: string(src.replies[a.Exchange].Message)}
				for _, p := range c.Pieces {
					fc.Pieces = append(fc.Pieces, fixturePiece{Kind: p.Kind, Label: p.Label, JSON: string(p.JSON)})
				}
				turn.Calls = append(turn.Calls, fc)
			}
			f.Turns = append(f.Turns, turn)
		}
		n := turns + 1
		f.Next = fixtureTurn{ID: fmt.Sprintf("t%d", n), Prompt: turnPrompt(n), From: src.order[0]}
		f.Request = s.first(n, turnPrompt(n))

		// The session as the file holds it, read back: the runner's test
		// reads it from there.
		b, _ := json.MarshalIndent(f, "", "\t")
		f = historyFixtureOf{}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := storeFixture(st, f); err != nil {
			t.Fatal(err)
		}
		r := newFor(f.Format, st)
		rw := r.Rewrite("s1", f.Next.ID, []byte(f.Request), gateway.Betas{InlineTools: true, TurnControl: true})
		st.Close()
		if rw.Refuse != nil || rw.Body == nil {
			t.Fatalf("%s: the next request was not spliced: %+v", s.name, rw.Events)
		}
		if err := os.WriteFile(filepath.Join(*historyFixture, s.name+".json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(*historyFixture, s.name+".golden"), rw.Body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
