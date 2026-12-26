package api

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/staysup/agentbus/packages"
)

func programText(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../packages/testdata/programs/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// programEnv is a jobs env with saved agents and the design's programs served.
func programEnv(t *testing.T) *env {
	t.Helper()
	e := newJobsEnv(t)
	withAgents(t, e)
	files := fstest.MapFS{}
	for _, n := range []string{"competitors_weekly", "reddit_drafts", "ask_agent"} {
		files["programs/"+n+".yaml"] = &fstest.MapFile{Data: []byte(programText(t, n))}
	}
	gh, err := os.ReadFile("../packages/testdata/registry/integrations/github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files["integrations/github.yaml"] = &fstest.MapFile{Data: gh}
	if e.api.cfg.Packages, err = packages.Load(files, packages.SourceBuiltin); err != nil {
		t.Fatal(err)
	}
	return e
}

// planWith asks for a plan with key, and answers it and the raw reply.
func planWith(t *testing.T, e *env, key string, body map[string]any) (ProgramChecked, string) {
	t.Helper()
	body["dry_run"] = true
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	code, raw := with(t, e, key, "POST", "/api/v0/programs", string(b))
	var c ProgramChecked
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &c) != nil {
		t.Fatalf("plan: %d %s", code, raw)
	}
	return c, raw
}

func writerBody(name string) string {
	return `{"name":"` + name + `","harness":"claude","access":"subscription","mode":"copy"}`
}

// The plan says what an add would make, in words and as data, from the file and
// from the package alike, and the dry run leaves the record and the agents as
// they were.
func TestProgramPlan(t *testing.T) {
	t.Parallel()
	e := programEnv(t)
	saveAgent(t, e, "POST", "/api/v0/agents", writerBody("Writer"))
	lastAgentChange(t, e) // the record holds the save before it is measured
	before, keys := e.store.Last(), len(first(listKeysAs(t, e, token)).Keys)

	inputs := map[string]any{"repo": "o/notes"}
	c, fromFile := planWith(t, e, token, map[string]any{"file": programText(t, "competitors_weekly"), "with": inputs})
	_, fromPackage := planWith(t, e, token, map[string]any{"from": map[string]any{"package": "competitors_weekly"}, "with": inputs})
	if fromFile != fromPackage {
		t.Errorf("the file and its package plan differently:\n%s\n%s", fromFile, fromPackage)
	}
	if !c.Valid || c.Plan == nil {
		t.Fatalf("not valid: %+v", c)
	}
	p := c.Plan
	if p.Name != "competitors_weekly" || len(p.Agents) != 2 || !*p.Agents[0].Exists || *p.Agents[1].Exists {
		t.Errorf("name and agents: %+v", p)
	}
	if k, _ := json.Marshal(p.Key); string(k) != `{"policy":{"allow":[{"action":"startTurn","on":"Agent::Reviewer"},{"action":"startTurn","on":"Agent::Writer"}]}}` {
		t.Errorf("the key: %s", k)
	}
	if len(p.Triggers) != 2 || len(p.Tools) != 0 || p.Triggers[1].Cron != "0 9 * * 1" || p.Triggers[1].Timezone != "Europe/Belgrade" ||
		!strings.Contains(p.Triggers[1].Turn["prompt"].(string), "a branch of o/notes") || p.Triggers[0].Filter.Origin.Trigger != "monday" {
		t.Errorf("triggers: %+v", p.Triggers)
	}
	for _, want := range []string{"Agent Writer: exists.", "Agent Reviewer: does not exist yet.",
		"One key, which may start turns of Reviewer, Writer and nothing else.",
		"Trigger monday, every Monday at 09:00, Europe/Belgrade: Writer.",
		"Trigger check, when a turn ends, started by the trigger monday: Reviewer."} {
		if !slices.Contains(p.Words, want) {
			t.Errorf("the words lack %q: %q", want, p.Words)
		}
	}
	hows := map[string]string{}
	for _, n := range p.Needs {
		hows[n.Kind+"/"+n.Name] = n.How
	}
	for need, want := range map[string]string{
		"agent/Writer": "no connected runner reports its harness, claude", "agent/Reviewer": "add an agent named Reviewer",
		"integration/github": `add it: POST /api/v0/integrations {"from":{"package":"github"}}. `, "integration/web": "no integration package has this name",
	} {
		if !strings.Contains(hows[need], want) {
			t.Errorf("need %s: %q, want %q", need, hows[need], want)
		}
	}

	named, _ := planWith(t, e, token, map[string]any{"file": programText(t, "ask_agent"), "name": "mine"})
	p = named.Plan
	if p == nil || p.Name != "mine" || p.Key != nil || len(p.Triggers) != 0 || len(p.Tools) != 1 || p.Tools[0].Name != "ask_agent" ||
		p.Tools[0].Turn["agent"] != "$call.agent" || p.Tools[0].Inputs["type"] != "object" ||
		!slices.Contains(p.Words, "Tool ask_agent: Ask a saved AgentBus agent (any vendor) to do work. The reply") {
		t.Errorf("a program of one tool: %+v", p)
	}
	if e.store.Last() != before {
		t.Error("a dry run wrote an event")
	}
	if n := len(first(listKeysAs(t, e, token)).Keys); n != keys {
		t.Errorf("%d keys, were %d", n, keys)
	}
	if n := len(e.api.cfg.Agents.List()); n != 1 {
		t.Errorf("%d agents after a dry run", n)
	}
}

func first[A, B any](a A, _ B) A { return a }

// A refused file or input is answered with its field. A body that is not the
// route's is 400, and one with no dry_run is 501.
func TestProgramRefusals(t *testing.T) {
	t.Parallel()
	e := programEnv(t)
	steps := strings.Replace(programText(t, "reddit_drafts"), "      every: 30m\n", "      every: 30m\n      steps: []\n", 1)
	for _, c := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"file": steps}, "spec.triggers.watch.steps"},
		{map[string]any{"file": programText(t, "competitors_weekly")}, "with.repo"},
		{map[string]any{"file": programText(t, "ask_agent"), "name": "Not One"}, "name"},
		{map[string]any{"file": strings.Repeat("#", packages.MaxSize+1)}, ""},
		{map[string]any{"file": writerPackage}, "kind"},
	} {
		if got, raw := planWith(t, e, token, c.body); got.Valid || got.Plan != nil || got.Field != c.field || got.Error == "" {
			t.Errorf("want a refusal of %q: %s", c.field, raw)
		}
	}
	for body, want := range map[string]int{
		`{}`:               400,
		`{"dry_run":true}`: 400,
		`{"dry_run":true,"file":"x","from":{"package":"ask_agent"}}`: 400,
		`{"dry_run":true,"from":{"package":"nope"}}`:                 400,
		`{"dry_run":true,"file":"x","steps":[]}`:                     400,
		`{"from":{"package":"ask_agent"}}`:                           501,
		`{"dry_run":false,"from":{"package":"ask_agent"}}`:           501,
		`{"file":"` + strings.Repeat("x", MaxRunBody) + `"}`:         413,
	} {
		if code, raw := with(t, e, token, "POST", "/api/v0/programs", body); code != want {
			t.Errorf("%.80s: %d %s, want %d", body, code, raw, want)
		}
	}
}

const writerPackage = `{"package":"writer","kind":"agent","version":1,"title":"Writer","description":"Writes.","spec":{"name":"Writer","harness":"claude","access":"subscription","mode":"copy"}}`

// A key that may not read an agent learns nothing of it from the plan: the
// answer is the same, byte for byte, with the agent and without it, and with its
// name in another case too. The same for an integration.
func TestProgramPlanHidesWhatTheKeyMayNotRead(t *testing.T) {
	t.Parallel()
	for name, lines := range map[string]string{
		"forbid read":     `"forbid":[{"action":"read","on":"Agent::Reviewer"},{"action":"read","on":"Integration::github"}]`,
		"forbid the list": `"forbid":[{"action":"listAgents","on":"Agent::Reviewer"},{"action":"listIntegrations","on":"Integration::github"}]`,
		"allow others":    `"allow":[{"action":"checkProgram"},{"action":"read","on":"Agent::Writer"},{"action":"read","on":"Agent::reviewer"}]`,
	} {
		e := programEnv(t)
		key := keyWith(t, e, token, "blind", `"policy":{`+lines+`}`).Key
		exact := programText(t, "competitors_weekly")
		other := strings.ReplaceAll(exact, "Reviewer", "reviewer")
		ask := func() (string, string) {
			_, a := planWith(t, e, key, map[string]any{"file": exact, "with": map[string]any{"repo": "o/r"}})
			_, b := planWith(t, e, key, map[string]any{"file": other, "with": map[string]any{"repo": "o/r"}})
			return a, b
		}
		without, otherWithout := ask()
		saveAgent(t, e, "POST", "/api/v0/agents", writerBody("Reviewer"))
		has, otherHas := ask()
		if has != without || otherHas != otherWithout {
			t.Errorf("%s: the plan tells the agent is there:\n%s\n%s\n%s\n%s", name, without, has, otherWithout, otherHas)
		}
		var c ProgramChecked
		if err := json.Unmarshal([]byte(has), &c); err != nil {
			t.Fatal(err)
		}
		if a := c.Plan.Agents[1]; a.Name != "Reviewer" || a.Exists != nil || c.Plan.Integrations[0].Ready != nil {
			t.Errorf("%s: %+v %+v", name, a, c.Plan.Integrations)
		}
		for _, n := range c.Plan.Needs {
			if n.Name == "Reviewer" || n.Name == "github" {
				t.Errorf("%s: a need tells of %+v", name, n)
			}
		}
		// The root key reads it, and is told which case to write.
		if root, _ := planWith(t, e, token, map[string]any{"file": other, "with": map[string]any{"repo": "o/r"}}); *root.Plan.Agents[1].Exists ||
			!slices.ContainsFunc(root.Plan.Needs, func(n PlannedNeed) bool { return strings.Contains(n.How, "an agent is named Reviewer") }) {
			t.Errorf("%s: the root key: %+v", name, root.Plan)
		}
	}
}

// The same for an integration: added and ready, added and not ready, and not
// added are one answer to a key that may not read it, and three to one that may.
func TestProgramPlanHidesAnIntegration(t *testing.T) {
	e, f := integrationEnv(t)
	bundle(t, e, map[string]string{"gh": ghGit(f.srv.URL)})
	doc := strings.Replace(programText(t, "ask_agent"), "spec:\n", "uses: [integration/gh]\nspec:\n", 1)
	keys := map[string]string{"root": token}
	for name, lines := range map[string]string{
		"forbid read":     `"forbid":[{"action":"read","on":"Integration::gh"}]`,
		"forbid the get":  `"forbid":[{"action":"getIntegration","on":"Integration::gh"}]`,
		"forbid the list": `"forbid":[{"action":"listIntegrations","on":"Integration::gh"}]`,
		"allow others":    `"allow":[{"action":"checkProgram"},{"action":"read","on":"Integration::other"}]`,
	} {
		keys[name] = keyWith(t, e, token, name, `"policy":{`+lines+`}`).Key
	}
	answers := map[string][]string{}
	ask := func() {
		for name, key := range keys {
			_, raw := planWith(t, e, key, map[string]any{"file": doc})
			answers[name] = append(answers[name], raw)
		}
	}
	ask()
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", addGHBody); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	ask()
	if i := saveSecret(t, e, token, intMarked).Integration; i == nil || !i.Ready {
		t.Fatalf("set its secret: %+v", i)
	}
	ask()
	for name, got := range answers {
		distinct := len(slices.Compact(slices.Clone(got)))
		if want := map[bool]int{true: 3, false: 1}[name == "root"]; distinct != want {
			t.Errorf("%s: %d answers, want %d:\n%s", name, distinct, want, strings.Join(got, ""))
		}
	}
}

// The route promises what is so: a dry run stores no program. It does not say
// that no event is written, since a refused key's action.refused is one.
func TestProgramRouteSaysWhatIsStored(t *testing.T) {
	t.Parallel()
	doc := programRoutes[0].doc
	if !strings.Contains(doc, "It stores no program") || strings.Contains(doc, "no event") || !strings.Contains(doc, "2 MiB for all of a program's prompts together") {
		t.Errorf("the route says: %s", doc)
	}
}

// Programs are listed and checked as every kind is, and a program's agents are
// among its needs.
func TestProgramPackagesListedAndChecked(t *testing.T) {
	t.Parallel()
	e := programEnv(t)
	var list PackageList
	if code := readJSON(t, e, "/api/v0/packages?kind=program", &list); code != 200 || len(list.Packages) != 3 {
		t.Fatalf("list: %d %+v", code, list)
	}
	if w := list.Packages[1]; w.Package != "competitors_weekly" || w.Needs == nil || !reflect.DeepEqual(w.Needs.Agents, []string{"Writer", "Reviewer"}) {
		t.Errorf("a row: %+v", w)
	}
	code, raw := with(t, e, token, "POST", "/api/v0/packages/check", programText(t, "reddit_drafts"))
	if code != 200 || !strings.Contains(raw, `"valid":true`) {
		t.Errorf("check: %d %s", code, raw)
	}
}

// The longest turn a program may ask for is the API's.
func TestProgramTurnLimitIsTheAPIs(t *testing.T) {
	t.Parallel()
	if packages.MaxTurnMinutes != MaxCommandMinutes {
		t.Errorf("a program's turn may run %d minutes, and POST /api/v0/turns takes %d", packages.MaxTurnMinutes, MaxCommandMinutes)
	}
}
