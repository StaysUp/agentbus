package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/docs"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
)

// The agent packages with no role, whose key takes nothing away from its maker's.
var generalPackages = []string{"agy", "claude", "codex", "opencode"}

// asPackageAgent makes an agent from package name with bearer, starts a turn of
// it, and answers that turn's token.
func asPackageAgent(t *testing.T, x *sightEnv, bearer, name string) string {
	t.Helper()
	code, raw := with(t, x.env, bearer, "POST", "/api/v0/agents", `{"from":{"package":"`+name+`"},"name":"P_`+name+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("%s: make the agent: %d %s", name, code, raw)
	}
	return "tok_" + x.turnBy(t, bearer, `{"agent":"P_`+name+`","prompt":"hi"}`).Turn
}

// An agent made from a general package manages AgentBus as its maker may: it
// adds an automation. One made from a role package is refused: at
// addAutomation, or at checkAutomation, the door, when its lines are an allow
// list that names neither. Every agent
// package AgentBus ships is one or the other.
func TestAGeneralPackagesAgentAddsAnAutomation(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	set, err := packages.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range set.List(packages.KindAgent) {
		tok := asPackageAgent(t, x, token, p.Package)
		file := strings.Replace(askFile, "package: ask", "package: by_"+p.Package, 1)
		code, raw := x.addAs(t, tok, file, false)
		var e Error
		_ = json.Unmarshal([]byte(raw), &e)
		switch general := slices.Contains(generalPackages, p.Package); {
		case general && code != http.StatusCreated:
			t.Errorf("%s, a general package: %d %s, want the automation added", p.Package, code, raw)
		case !general && (code != http.StatusForbidden || e.Action != "addAutomation" && e.Action != "checkAutomation"):
			t.Errorf("%s, a role package: %d %s, want addAutomation refused", p.Package, code, raw)
		}
	}
	for _, name := range generalPackages {
		if _, ok := set.Get(packages.KindAgent, name); !ok {
			t.Errorf("no agent package %s", name)
		}
	}
}

// What an agent from a general package can do to what its maker made, as
// README, SECURITY.md and docs/MODES_AND_AGENTS.md list it: it replaces and
// removes saved secrets and adds and removes integrations and tools, as its maker may,
// and never more than its maker. Its maker's machines, agents, automations
// and keys it cannot change.
func TestAGeneralPackagesAgentChangesWhatItsMakerMay(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	withIntegrations(t, x.env)
	x.api.cfg.Secrets = &credentials.Files{Dir: filepath.Join(t.TempDir(), "secrets"), Record: RecordSecrets(x.store, nil)}
	alice := x.alice.key
	x.joined(t, alice.Key, box1)
	other := makeKeyAs(t, x.env, alice.Key, "alices-other")
	secret := func(bearer, value string) (int, string) {
		r := x.env.req(t, "PUT", "/api/v0/secrets/model/openrouter", strings.NewReader(`{"value":"sk-or-v1-`+strings.Repeat(value, 64)+`"}`))
		r.Header.Set("Authorization", "Bearer "+bearer)
		r.Header.Set("If-Match", "*")
		resp, raw := do(t, r)
		return resp.StatusCode, raw
	}
	if code, raw := secret(token, "a"); code != http.StatusOK {
		t.Fatalf("the root saves a secret: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, alice.Key, "POST", "/api/v0/integrations", `{"from":{"package":"github"}}`); code != http.StatusCreated {
		t.Fatalf("alice adds an integration: %d %s", code, raw)
	}
	tok := asPackageAgent(t, x, alice.Key, "claude")

	if code, raw := secret(tok, "b"); code != http.StatusOK {
		t.Errorf("it replaces a saved secret: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, tok, "DELETE", "/api/v0/integrations/github", ""); code != http.StatusNoContent {
		t.Errorf("it removes alice's integration: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, token, "GET", "/api/v0/tools/ask_agent", ""); code != http.StatusOK {
		t.Fatalf("the tool every install serves: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, tok, "DELETE", "/api/v0/tools/ask_agent", ""); code != http.StatusNoContent {
		t.Errorf("it removes a tool all agents use: %d %s", code, raw)
	}
	if code, _ := with(t, x.env, token, "GET", "/api/v0/tools/ask_agent", ""); code != http.StatusNotFound {
		t.Errorf("the tool it removed: %d, want it gone for the root too", code)
	}
	for what, c := range map[string]struct{ method, path, body string }{
		"label alice's machine":      {"PUT", "/api/v0/runners/" + box1 + "/labels/gpu", ""},
		"remove alice's machine":     {"POST", "/api/v0/runners/" + box1 + "/remove", ""},
		"change alice's agent":       {"PUT", "/api/v0/agents/" + string(x.alice.agent), `{"name":"Painter","harness":"claude","access":"subscription","description":"x"}`},
		"remove alice's agent":       {"DELETE", "/api/v0/agents/" + string(x.alice.agent), ""},
		"remove alice's automation":  {"DELETE", "/api/v0/automations/" + x.alice.autoName, ""},
		"revoke alice's other key":   {"DELETE", "/api/v0/keys/" + other.ID, ""},
		"revoke alice's key":         {"DELETE", "/api/v0/keys/" + alice.ID, ""},
		"replace alice's key secret": {"POST", "/api/v0/keys/" + alice.ID + "/secret", ""},
	} {
		if code, raw := with(t, x.env, tok, c.method, c.path, c.body); code != http.StatusForbidden && code != http.StatusNotFound {
			t.Errorf("it may %s: %d %s", what, code, raw)
		}
	}

	// A key it makes is given to it, works after its turn, and ends with the agent.
	code, raw := with(t, x.env, tok, "POST", "/api/v0/keys", `{"name":"from a turn"}`)
	var made MadeKey
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &made) != nil || made.Key == "" {
		t.Fatalf("it makes a key: %d %s", code, raw)
	}
	turn := strings.TrimPrefix(tok, "tok_")
	if code, raw := with(t, x.env, alice.Key, "POST", "/api/v0/turns/"+turn+"/stop", ""); code >= 300 {
		t.Fatalf("its turn is stopped: %d %s", code, raw)
	}
	if got := endedTurn(t, x.env, turn); got.Ended == nil {
		t.Fatalf("its turn has not ended: %+v", got)
	}
	if code, raw := with(t, x.env, made.Key, "GET", "/api/v0/keys/me", ""); code != http.StatusOK {
		t.Errorf("the key it made, after its turn: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, made.Key, "DELETE", "/api/v0/agents/"+string(x.alice.agent), ""); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Errorf("that key may remove alice's agent: %d %s", code, raw)
	}

	// A line on its maker's key holds for it too.
	x.lines(t, alice.ID, policy.Spec{Forbid: []policy.Rule{{Action: "getSession", On: "Session::quokka"}, {Action: "setSecret"}}})
	tok = "tok_" + x.turnBy(t, alice.Key, `{"agent":"P_claude","prompt":"again"}`).Turn
	if code, raw := secret(tok, "c"); code != http.StatusForbidden || !strings.Contains(raw, alice.ID) {
		t.Errorf("its maker may not set a secret, and it: %d %s", code, raw)
	}
	if code, raw := secret(made.Key, "c"); code != http.StatusForbidden {
		t.Errorf("nor may the key it made: %d %s", code, raw)
	}
	var list struct{ Agents []struct{ ID, Name string } }
	_, raw = with(t, x.env, alice.Key, "GET", "/api/v0/agents", "")
	_ = json.Unmarshal([]byte(raw), &list)
	id := ""
	for _, a := range list.Agents {
		if a.Name == "P_claude" {
			id = a.ID
		}
	}
	if code, raw := with(t, x.env, alice.Key, "DELETE", "/api/v0/agents/"+id, ""); code >= 300 {
		t.Fatalf("alice removes the agent: %d %s", code, raw)
	}
	if code, _ := with(t, x.env, made.Key, "GET", "/api/v0/keys/me", ""); code != http.StatusUnauthorized {
		t.Errorf("the agent is removed, and the key it made still works: %d", code)
	}
}

// What is one for the whole control and changed at permissions, an agent from a
// general package may change whoever made it. SECURITY.md lists those things, so a
// new route of this kind fails here until the page names what it changes.
func TestWhatAnyManagingAgentMayChangeIsListed(t *testing.T) {
	t.Parallel()
	want := []string{
		"addTool", "removeTool",
		"createIntegration", "refreshIntegration", "removeIntegration",
		"setSecret", "removeSecret",
		// A model's key by its older path, which is the saved secret model/<name>.
		"setAnthropicKey", "setGeminiKey", "setOpenAIKey", "setOpenRouterKey", "setXaiKey",
		"removeAnthropicKey", "removeGeminiKey", "removeOpenAIKey", "removeOpenRouterKey", "removeXaiKey",
		"newJoinCode", // for a machine of its own, or one its key may change
	}
	slices.Sort(want)
	var got []string
	for _, rt := range routes {
		if rt.level == policy.Permissions && rt.open == openShared && rt.method != "GET" {
			got = append(got, rt.op)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("SECURITY.md (An agent from a general package) speaks of %v; the routes are %v", want, got)
	}
}

// The guide names no service's git: it sends an agent to the integration's
// package, and there an agent that pushes finds the command, with
// push.negotiate (#1028).
func TestAnAgentFindsHowToPushInThePackage(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	if !strings.Contains(string(docs.LLMsIntro), "`/api/v0/packages/{kind}/{id}` with kind\n`integration`") ||
		strings.Contains(string(docs.LLMsIntro), "integrations/github/git") {
		t.Error("the guide does not send an agent to the package for git, or names GitHub's")
	}
	for _, name := range []string{"claude", "builder"} {
		tok := asPackageAgent(t, x, token, name)
		code, raw := with(t, x.env, tok, "GET", "/api/v0/packages/integration/github", "")
		var p packages.Package
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &p) != nil {
			t.Fatalf("%s reads the package: %d %s", name, code, raw)
		}
		if !strings.Contains(p.Description, "-c push.negotiate=true push") || !strings.Contains(p.Description, "$AGENTBUS_URL/api/v0/integrations/github/git/<owner>/<repo>.git") {
			t.Errorf("%s: the package does not say how to push: %s", name, p.Description)
		}
	}
}
