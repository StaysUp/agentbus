package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

func TestReviewRequest(t *testing.T) {
	t.Parallel()
	const ref = "fld_1234567890abcdef"
	id := strings.Repeat("a", 40)
	for _, sha := range []string{id, strings.Repeat("b", 64)} {
		if !(TurnRequest{Repository: ref, Commit: sha}).validReview() {
			t.Errorf("valid id refused: %s", sha)
		}
	}
	for _, b := range []TurnRequest{
		{Repository: ref}, {Commit: id}, {Repository: "/work", Commit: id},
		{Repository: ref, Commit: "HEAD"}, {Repository: ref, Commit: id[:7]},
		{Repository: ref, Commit: strings.ToUpper(id)}, {Repository: ref, Commit: id + "\n"},
		{Repository: ref, Commit: id, Command: "command"}, {Repository: ref, Commit: id, Agent: "shell"},
		{Repository: ref, Commit: id, Folder: "src"}, {Repository: ref, Commit: id, FolderRef: ref},
		{Repository: ref, Commit: id, Scratch: "asker"},
	} {
		if b.validReview() {
			t.Errorf("accepted %+v", b)
		}
	}
}

// A key with startTurn but no listFolders cannot probe a repository by
// reference. A reviewer's own turn token has scratch reach, even with
// every permission. Neither request gets as far as the machine lookup.
func TestReviewReach(t *testing.T) {
	t.Parallel()
	const ref = "fld_1234567890abcdef"
	sp := queue.Spec{Session: "s", Scratch: "s", Repository: ref, Commit: strings.Repeat("a", 40)}
	a := &API{}
	root, narrow := policy.Root(), policy.Spec{Forbid: []policy.Rule{{Action: "listFolders"}}}
	key := run.Grant{KeyID: "reader", Acts: "reader", InFolder: true, Chain: []policy.Link{{Key: "root", Spec: &root}, {Key: "reader", Spec: &narrow}}}
	review := run.Grant{Turn: "t", Session: "s", InFolder: queue.InFolder(queue.KindTurn, sp), Chain: key.Chain[:1]}
	if withinMode(review, store.Workspace{Mode: store.ModeDirect}) {
		t.Fatal("review can ask for work on the original folder")
	}
	for _, g := range []run.Grant{key, review} {
		c := a.callerFor(g)
		r := httptest.NewRequest("POST", "/api/v0/turns", nil)
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
		w := httptest.NewRecorder()
		if _, ok := a.reviewMachine(w, r, ref, ""); ok || w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), ref) {
			t.Errorf("out of reach: %d %s", w.Code, w.Body.String())
		}
	}
	c := a.callerFor(key)
	if c.decideTurn(a, httptest.NewRecorder(), "", "private") || c.sendsIn(a, httptest.NewRecorder(), c.turnDoes(""), "private") {
		t.Fatal("a review can ask another key's agent or continue its private session")
	}
}

func TestReviewRunCommand(t *testing.T) {
	t.Parallel()
	p, _ := builtIns(t).Get(packages.KindTool, "run_command")
	routes := routeIndex()
	def, bad := packageTool(routes, p)
	if bad != nil || !strings.Contains(p.Description, "commit review cannot use run_command") {
		t.Fatalf("run_command review contract: %v", bad)
	}
	st := servedTool{def: def, rt: routeOf(routes, def.Run)}
	method, target, data, why := packageRequest(&run.Grant{Turn: "t_1"}, st, map[string]any{"command": "make test"}, "1")
	var b TurnRequest
	if why != "" || method != "POST" || target != "/api/v0/turns" || !decodeObjectBytes(data, &b) ||
		b.Commit != "" || b.Repository != "" || b.Scratch != "" || b.readCommand() != "" || b.Agent != "shell" || b.Prompt != "make test" {
		t.Fatalf("unexpected command request: %s %s %s %s", method, target, data, why)
	}
}

func TestReviewAskAgent(t *testing.T) {
	t.Parallel()
	p, _ := builtIns(t).Get(packages.KindTool, "ask_agent")
	routes := routeIndex()
	def, bad := packageTool(routes, p)
	if bad != nil {
		t.Fatal(bad)
	}
	st := servedTool{def: def, rt: routeOf(routes, def.Run)}
	args := map[string]any{"agent": "Reviewer", "prompt": "check", "repository": "fld_1234567890abcdef", "commit": strings.Repeat("a", 40)}
	var first TurnRequest
	for _, session := range []string{"", "s_1234567890abcdef"} {
		if session != "" {
			args["session"] = session
			args["commit"] = strings.Repeat("b", 40)
		}
		method, target, data, why := packageRequest(&run.Grant{Turn: "t_1"}, st, args, "1")
		var b TurnRequest
		if why != "" || method != "POST" || target != "/api/v0/turns" || !decodeObjectBytes(data, &b) ||
			!b.validReview() || b.Repository != args["repository"] || b.Commit != args["commit"] || b.Session != session {
			t.Fatalf("ask_agent: %s %s %s %s", method, target, data, why)
		}
		if session == "" {
			first = b
		} else if turnFingerprint(first) == turnFingerprint(b) {
			t.Error("the next review repeated the first request")
		}
	}
}
