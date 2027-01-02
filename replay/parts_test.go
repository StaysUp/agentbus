package replay

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/store"
)

// shapeReaders read what a request holds: its main-thread identity, where the
// turn's prompt is, which layout it has. Only the one parser calls them
// (parts.go), so no caller reads a request's shape its own way again: the
// area review kept finding new cases in, round after round, while five
// callers each had a check of their own (CodeRabbit, 2026-12-01 to 12-14).
var shapeReaders = map[string]bool{
	"freshLayout": true, "personsMessage": true, "chatPromptAt": true,
	"hasPrompt": true, "identityOf": true, "threadOf": true, "chatIdentity": true,
	"IsPrompt": true, "PromptText": true,
}

// shapeCallers are the functions outside parts.go that may call a reader:
// the readers themselves, and the parser's helpers each format keeps beside
// its other rules (summarised, in order.go). isPrompt asks of one message of
// a history, not of a request, whether it is a person's.
var shapeCallers = map[string]bool{
	"freshLayout": true, "chatPromptAt": true, "summarised": true, "isPrompt": true,
}

func TestOnlyTheParserReadsARequestsShape(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "parts.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || shapeCallers[fn.Name.Name] {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				var called string
				switch f := c.Fun.(type) {
				case *ast.Ident:
					called = f.Name
				case *ast.SelectorExpr:
					called = f.Sel.Name
				}
				if shapeReaders[called] {
					t.Errorf("%s: %s calls %s: read the request through the one parser (format.parts) instead", fset.Position(c.Pos()), fn.Name.Name, called)
				}
				return true
			})
		}
	}
}

// A request as it comes and the same request as the store keeps it read the
// same, in every format: the splice reads the first, the history and the
// verdict on a compaction the second.
func TestLiveAndStoredRequestsReadTheSame(t *testing.T) {
	for _, s := range []session{claudeSession, codexSession, chatSession} {
		for n, req := range []string{s.first(2, turnPrompt(2)), s.loop(2, turnPrompt(2)), s.loop(3, turnPrompt(2))} {
			src := newSource()
			src.addTurn("t1", turnPrompt(2), "")
			s.add(t, src, "t1", "x-1", req, 2)
			r := s.newR(src)
			live, ok := r.parse([]byte(req), turnPrompt(2))
			if !ok {
				t.Fatalf("%s %d: the request does not parse", s.name, n)
			}
			c, ok, err := src.CallContext("x-1", true)
			if err != nil || !ok {
				t.Fatalf("%s %d: not stored: %v", s.name, n, err)
			}
			stored := r.readCall(c, turnPrompt(2))
			for _, cmp := range []struct {
				what      string
				got, want any
			}{
				{"identity", stored.id, live.id}, {"tools", stored.tools, live.tools},
				{"prompted", stored.prompted, live.prompted}, {"main", stored.main, live.main},
				{"fresh", stored.fresh, live.fresh}, {"summarised", stored.summarised, live.summarised},
				{"at", stored.at.at, live.at.at},
				{"messages", len(stored.msgs), len(live.msgs)},
			} {
				if !reflect.DeepEqual(cmp.got, cmp.want) {
					t.Errorf("%s %d: %s: stored %v, live %v", s.name, n, cmp.what, cmp.got, cmp.want)
				}
			}
			if !live.prompted || !live.main {
				t.Errorf("%s %d: the turn's own request reads %+v", s.name, n, live)
			}
		}
	}
}

// The environment, a reminder in the person's message in Claude Code's
// reminder layout, is no standing context: a history whose first message
// holds only it still lacks the person's context (CLAUDE.md, memory), so the
// fresh request's goes in with its prompt (CodeRabbit, 2026-12-14, on the steer fix).
func TestEnvironmentIsNoStandingContext(t *testing.T) {
	env := `{"type":"text","text":"<system-reminder>\n# Environment\nenv one\n</system-reminder>"}`
	h := &history{messages: []json.RawMessage{
		json.RawMessage(`{"role":"user","content":[` + env + `,{"type":"text","text":"remember the word kiwi"}]}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"Noted."}]}`)}}
	r := New(newSource())
	req, ok := r.parse([]byte(reminderReq(false, false)), "which word?")
	if !ok || !req.fresh {
		t.Fatalf("the reminder layout does not read fresh: %+v", req)
	}
	now := instructions{items: claude{}.given(req.msgs, []opening{{at: req.at.at, text: "which word?"}})}
	_, ready, _, err := r.prepare("s", "t1", h, now, "claude-x", 1)
	if err != nil {
		t.Fatal(err)
	}
	ready.sent = new(sentHistory)
	out, _, err := claude{}.build(req, ready, "which word?")
	if err != nil {
		t.Fatal(err)
	}
	msgs := mustElements(t, field(out, "messages"))
	if !bytes.Equal(msgs[0], h.messages[0]) {
		t.Errorf("the history's first message changed: %s", msgs[0])
	}
	if last := string(msgs[len(msgs)-1]); strings.Count(string(out), "<system-reminder>ctx</system-reminder>") != 1 || !strings.Contains(last, "<system-reminder>ctx</system-reminder>") {
		t.Errorf("the person's context is not with the new prompt, once: %s", last)
	}
}

// A turn whose record lacks part of it, in every format: Base names that
// turn and says why, so the next turn's start can say which history it
// lacks (run's history.missing and lostHead), never run on less in silence.
func TestBaseNamesTheTurnWhoseHistoryIsMissing(t *testing.T) {
	for _, s := range []session{claudeSession, codexSession, chatSession} {
		src := newSource()
		src.addTurn("t1", turnPrompt(1), "")
		s.add(t, src, "t1", "x-t1", s.loop(1, turnPrompt(1)), 1)
		src.setEnd("t1", store.TurnEnd{Closed: true, ExitCode: intp(0)})
		ft := src.turns["t1"]
		ft.incomplete = true
		src.turns["t1"] = ft
		_, err := s.newR(src).Base("s")
		var no *NoBase
		if !errors.As(err, &no) || !errors.Is(err, ErrUnusable) || no.Turn != "t1" || !strings.Contains(no.Why, "may be missing events") {
			t.Errorf("%s: %v (%+v), want t1 named as unusable", s.name, err, no)
		}
	}
}

// Replay reads whether a Responses request offers tools as the adapter does
// (openai.ToolNames), so the gateway's side mark and replay's main thread
// never disagree (Codex review, 2026-12-15): tools loaded only by a tool
// search's output are tools, and an additional_tools item that holds none
// offers none.
func TestCodexToolsAsTheAdapterNamesThem(t *testing.T) {
	prompt := `{"type":"message","role":"user","content":[{"type":"input_text","text":"go"}]}`
	for _, tc := range []struct {
		name, input string
		side        bool
	}{
		{"tool search output only", prompt + `,{"type":"tool_search_output","call_id":"s1","tools":[{"type":"function","name":"read_file"}]}`, false},
		{"additional tools in a namespace", `{"type":"additional_tools","tools":[{"type":"namespace","name":"ns","tools":[{"type":"function","name":"exec"}]}]},` + prompt, false},
		{"empty additional tools", `{"type":"additional_tools","tools":[]},` + prompt, true},
		{"no tools", prompt, true},
	} {
		in, ok := (codex{}).split([]byte(`{"model":"gpt-x","input":[` + tc.input + `]}`))
		if !ok {
			t.Fatalf("%s: not read", tc.name)
		}
		if got := (codex{}).parts(in, "go").side(); got != tc.side {
			t.Errorf("%s: side %v, want %v", tc.name, got, tc.side)
		}
	}
}

// OffersTools, piece by piece, says of a stored call what request.side says
// of it whole, in each format.
func TestOffersToolsIsTheOtherSideOfASideCall(t *testing.T) {
	type split = func([]byte) (body.Request, error)
	for _, tc := range []struct {
		name, req string
		split     split
		f         format
		side      bool
	}{
		{"claude, tools", `{"messages":[{"role":"user","content":"a"}],"tools":[{"name":"Bash"}]}`, anthropic.Adapter{}.Split, claude{}, false},
		{"claude, none", `{"messages":[{"role":"user","content":"a"}],"tools":[]}`, anthropic.Adapter{}.Split, claude{}, true},
		{"codex, a list", `{"input":[{"type":"message","role":"user"}],"tools":[{"type":"web_search"}]}`, openai.Adapter{}.Split, codex{}, false},
		{"codex, an item", `{"input":[{"type":"additional_tools","tools":[{"type":"custom","name":"exec"}]},{"type":"message","role":"user"}]}`, openai.Adapter{}.Split, codex{}, false},
		{"codex, a search's output", `{"input":[{"type":"tool_search_output","tools":[{"type":"namespace","name":"n","tools":[{"name":"x"}]}]}]}`, openai.Adapter{}.Split, codex{}, false},
		{"codex, an empty item", `{"input":[{"type":"additional_tools","tools":[]},{"type":"message","role":"user"}]}`, openai.Adapter{}.Split, codex{}, true},
		{"codex, none", `{"input":[{"type":"message","role":"user"}]}`, openai.Adapter{}.Split, codex{}, true},
		{"opencode, tools", `{"messages":[{"role":"user","content":"a"}],"tools":[{"type":"function","function":{"name":"bash"}}]}`, chatcompletions.Adapter{}.Split, chatCompletions{}, false},
		{"opencode, functions", `{"messages":[{"role":"user","content":"a"}],"functions":[{"name":"bash"}]}`, chatcompletions.Adapter{}.Split, chatCompletions{}, false},
		{"opencode, none", `{"messages":[{"role":"user","content":"a"}]}`, chatcompletions.Adapter{}.Split, chatCompletions{}, true},
	} {
		r, err := tc.split([]byte(tc.req))
		if err != nil {
			t.Fatal(err)
		}
		c := store.CallContext{Request: r.Top}
		offers := false
		for _, p := range r.Pieces {
			c.Pieces = append(c.Pieces, store.Piece{Kind: p.Kind, Label: p.Label, JSON: p.JSON})
			offers = offers || OffersTools(p.Kind, p.JSON)
		}
		if side := tc.f.parts(tc.f.splitCall(c), "a").side(); side != tc.side || offers == side {
			t.Errorf("%s: side %v, want %v; a piece offers tools %v", tc.name, side, tc.side, offers)
		}
	}
}
