package api

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/run"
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
