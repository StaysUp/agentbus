package runner

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/workspace"
)

// Codex round 4, #2: what a runner sends control has every credential it
// handled hidden in every string value, whatever its key: a finish's result
// holds a command's output, which is no event field. Made up.
func TestCallHidesKnownInEveryValue(t *testing.T) {
	const key = "FAKErunnerWire0123456789abcdef"
	redact.Known.Remember(key)
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer srv.Close()
	body := map[string]any{"result": map[string]any{"output": "printed " + key}, "kind": key, "turn": key}
	if _, err := callErr(t.Context(), srv.Client(), srv.URL, "tok", body, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "FAKErunnerWire") || !strings.Contains(got, "printed [hidden]") {
		t.Fatalf("sent %s", got)
	}
}

func TestKeepHidesKnownInPendingFinish(t *testing.T) {
	const key = "FAKEkeptLinkTarget0123456789abcd"
	redact.Known.Remember(key)
	r := &Runner{cfg: Config{Finishes: t.TempDir(), Logf: t.Logf}}
	content := "c " + key
	diff := "d " + key
	orig := &workspace.Changes{
		Kind:  workspace.KindSnapshot,
		From:  "cp-from",
		To:    "cp-to",
		Error: "err " + key,
		Files: []workspace.Change{{
			Path:          "link-" + key,
			Change:        "modified",
			Kind:          "link",
			OldKind:       "link",
			LinkTarget:    "/tmp/" + key,
			OldLinkTarget: "/old/" + key,
			Content:       &content,
			Diff:          &diff,
		}},
	}
	at := &attempt{
		r:          r,
		job:        queue.Job{ID: "j1"},
		a:          queue.Attempt{ID: "a1", Number: 1},
		endChanges: orig,
		endOK:      true,
		pending: []queue.AttemptEvent{{
			Seq:  1,
			Kind: "tool.called",
			Data: json.RawMessage(`{"target":"` + key + `"}`),
		}},
	}
	f := queue.Finish{
		Status: queue.Finished,
		Reason: "saw " + key,
		Result: json.RawMessage(`{"state":"finished","output":"out ` + key + `"}`),
	}
	r.keep(at, f)

	raw, err := os.ReadFile(r.keptPath("a1"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), key) {
		t.Fatalf("kept file leaked known credential: %s", raw)
	}
	var k kept
	if err := json.Unmarshal(raw, &k); err != nil {
		t.Fatal(err)
	}
	if k.Changes == nil || len(k.Changes.Files) != 1 {
		t.Fatalf("kept changes = %+v", k.Changes)
	}
	ch := k.Changes.Files[0]
	if ch.LinkTarget != "/tmp/"+redact.Marker || ch.OldLinkTarget != "/old/"+redact.Marker {
		t.Fatalf("link targets = %q / %q", ch.LinkTarget, ch.OldLinkTarget)
	}
	if ch.Content == nil || *ch.Content != "c "+redact.Marker || ch.Diff == nil || *ch.Diff != "d "+redact.Marker {
		t.Fatalf("content/diff not redacted: %+v", ch)
	}
	if k.Changes.From != "cp-from" || k.Changes.To != "cp-to" {
		t.Fatalf("checkpoint refs changed: %q -> %q", k.Changes.From, k.Changes.To)
	}
	if k.Finish.Reason != "saw "+redact.Marker || !strings.Contains(string(k.Finish.Result), redact.Marker) {
		t.Fatalf("finish not redacted: %+v", k.Finish)
	}
	if len(k.Events) != 1 || !strings.Contains(string(k.Events[0].Data), redact.Marker) {
		t.Fatalf("events not redacted: %+v", k.Events)
	}
	if orig.Files[0].LinkTarget != "/tmp/"+key {
		t.Fatalf("in-memory endChanges mutated: %q", orig.Files[0].LinkTarget)
	}
}
