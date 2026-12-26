package packages

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/staysup/agentbus/run"
)

func programFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/programs/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func withOf(t *testing.T, doc string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func fillOf(t *testing.T, doc, with string) (Program, *Refusal) {
	t.Helper()
	p, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return FillProgram(p, withOf(t, with))
}

// The design's files (DESIGN_programs.md, sections 1, 2.3 and 2.4) pass as
// they are written there, and are filled as it says.
func TestDesignProgramsPass(t *testing.T) {
	t.Parallel()
	weekly, bad := fillOf(t, programFile(t, "competitors_weekly"), `{"repo":"o/notes"}`)
	if bad != nil || len(weekly.Triggers) != 2 {
		t.Fatalf("competitors_weekly: %v %+v", bad, weekly)
	}
	check, monday := weekly.Triggers[0], weekly.Triggers[1]
	if monday.Cron != "0 9 * * 1" || monday.When() != "every Monday at 09:00, Europe/Belgrade" || monday.Agent() != "Writer" ||
		!strings.Contains(monday.Turn["prompt"].(string), "Push it as a branch of o/notes. Do not") {
		t.Errorf("monday: %+v, %s", monday, monday.When())
	}
	if check.Event != EventTurnCompleted || check.Filter.Origin.Trigger != "monday" || check.When() != "when a turn ends, started by the trigger monday" {
		t.Errorf("check: %+v, %s", check, check.When())
	}

	for with, folder := range map[string]any{`{"session":"s_1"}`: nil, `{"session":"s_1","folder":"social"}`: "social"} {
		drafts, bad := fillOf(t, programFile(t, "reddit_drafts"), with)
		if bad != nil {
			t.Fatalf("reddit_drafts: %v", bad)
		}
		w := drafts.Triggers[0]
		if got, there := w.Turn["folder"]; got != folder || there != (folder != nil) {
			t.Errorf("%s: folder %v", with, got)
		}
		if w.Every != "30m" || w.When() != "every 30 minutes" || !w.OneSession || w.ReplyTo != "s_1" {
			t.Errorf("watch: %+v", w)
		}
	}

	ask, bad := fillOf(t, programFile(t, "ask_agent"), `{}`)
	if bad != nil {
		t.Fatalf("ask_agent: %v", bad)
	}
	want := map[string]any{"agent": "$call.agent", "prompt": "$call.prompt", "session": "$call.session", "report": "$call.report", "timeout_minutes": "$call.timeout_minutes"}
	if a := ask.Triggers[0]; a.Call == nil || !reflect.DeepEqual(a.Turn, want) {
		t.Errorf("ask_agent: %+v", a)
	}
}

// each breaks one rule of the language; the refusal names the place, and says
// how to fix it.
func TestEveryProgramRuleRefuses(t *testing.T) {
	t.Parallel()
	weekly, drafts, ask := programFile(t, "competitors_weekly"), programFile(t, "reddit_drafts"), programFile(t, "ask_agent")
	many := "spec:\n  triggers:\n"
	for i := range MaxTriggers + 1 {
		many += "    t" + strings.Repeat("x", i) + ": {every: 1h, turn: {agent: Writer, prompt: Go.}}\n"
	}
	const monday, check, watch, tool = "spec.triggers.monday", "spec.triggers.check", "spec.triggers.watch", "spec.triggers.ask_agent"
	for _, c := range []struct{ name, doc, old, new, field, says string }{
		{"steps in spec", weekly, "spec:\n", "spec:\n  steps: []\n", "spec.steps", "triggers and nothing else"},
		{"steps in a trigger", drafts, "      every: 30m\n", "      every: 30m\n      steps: []\n", watch + ".steps", "is not a field of a trigger"},
		{"steps in the header", weekly, "spec:\n", "steps: []\nspec:\n", "steps", "is not a field of a package"},
		{"no triggers", ask, ask[strings.Index(ask, "  triggers:"):], "  triggers: {}\n", "spec.triggers", "one or more triggers"},
		{"too many triggers", weekly, weekly[strings.Index(weekly, "spec:"):], many, "spec.triggers", "at most 32"},
		{"a trigger's name", weekly, "    monday:\n", "    Monday:\n", "spec.triggers.Monday", "lowercase letter"},
		{"no kind", drafts, "      every: 30m\n", "", watch, "give one of every, cron, event, call"},
		{"two kinds", drafts, "      every: 30m\n", "      every: 30m\n      cron: 0 9 * * 1\n", watch, "has every and cron: keep one"},
		{"every too short", drafts, "every: 30m", "every: 30s", watch + ".every", "at least 1m"},
		{"every too long", drafts, "every: 30m", "every: 366d", watch + ".every", "at most 365d"},
		{"cron with no timezone", weekly, "      timezone: $inputs.timezone\n", "", monday + ".timezone", "is required with cron"},
		{"timezone with every", drafts, "      every: 30m\n", "      every: 30m\n      timezone: UTC\n", watch + ".timezone", "goes with cron only"},
		{"a zone that is none", weekly, "timezone: $inputs.timezone", "timezone: Mars/Base", monday + ".timezone", "IANA zone"},
		{"a default that is no cron", weekly, `default: "0 9 * * 1"`, `default: "Mon 09:00"`, "inputs.properties.time.default", "five fields"},
		{"another event", weekly, "event: turn.completed", "event: turn.started", check + ".event", "turn.completed"},
		{"no filter", weekly, "      filter:\n        origin: {trigger: monday}\n", "", check + ".filter", "give one or more of"},
		{"an empty filter", weekly, "      filter:\n        origin: {trigger: monday}\n", "      filter: {}\n", check + ".filter", "give one or more of"},
		{"an empty origin", weekly, "{trigger: monday}", "{}", check + ".filter.origin", "one or more of"},
		{"a filter's other field", weekly, "origin: {trigger: monday}", "status: failed", check + ".filter.status", "agent, session and origin"},
		{"an unknown trigger", weekly, "{trigger: monday}", "{trigger: tuesday}", check + ".filter.origin.trigger", "not a trigger of this program (check, monday)"},
		{"itself", weekly, "{trigger: monday}", "{trigger: check}", check + ".filter.origin.trigger", "name another"},
		{"a kind no trigger gives", weekly, "{trigger: monday}", "{trigger: monday, kind: asked}", check + ".filter.origin.kind", "leave kind out"},
		{"an unknown origin", weekly, "{trigger: monday}", "{kind: timer}", check + ".filter.origin.kind", "key, asked, result, retry, on"},
		{"a filter an input may leave out", drafts, "      every: 30m\n", "      event: turn.completed\n      filter: {session: $inputs.folder}\n", "inputs.properties.folder", "must be required or have a default"},
		{"an agent not in needs", weekly, "agent: Reviewer", "agent: Editor", check + ".turn.agent", `"Editor" is not in needs.agents: list it there`},
		{"no needs", weekly, "needs:\n  agents: [Writer, Reviewer]\n", "", check + ".turn.agent", "list it there"},
		{"another need", weekly, "  agents: [Writer, Reviewer]\n", "  agents: [Writer, Reviewer]\n  policy: {}\n", "needs.policy", "agents only"},
		{"an agent twice", weekly, "[Writer, Reviewer]", "[Writer, Writer]", "needs.agents[1]", "listed twice"},
		{"an agent as a pattern", weekly, "[Writer, Reviewer]", `["*", Writer]`, "needs.agents[0]", "a key's line reads as something else"},
		{"an agent from an input", weekly, "[Writer, Reviewer]", "[$inputs.repo]", "needs.agents[0]", "takes no reference"},
		{"an agent in uses", weekly, "integration/web", "agent/writer", "uses[1]", "needs.agents"},
		{"$call in a timer", drafts, "folder: $inputs.folder", "folder: $call.folder", watch + ".turn.folder", "use $inputs.<name>"},
		{"$call in a timer's prompt", weekly, "{$inputs.repo}. Do not", "{$call.repo}. Do not", monday + ".turn.prompt", "use $inputs.<name>"},
		{"$call in a trigger's own field", drafts, "reply_to: $inputs.session", "reply_to: $call.session", watch + ".reply_to", "use $inputs.<name>"},
		{"a reference with no braces", weekly, "{$inputs.repo}. Do not", "$inputs.repo. Do not", monday + ".turn.prompt", "{$inputs.<name>}"},
		{"a reference inside a value", drafts, "folder: $inputs.folder", "folder: my $inputs.folder", watch + ".turn.folder", "is the whole value"},
		{"an input there is not", drafts, "folder: $inputs.folder", "folder: $inputs.place", watch + ".turn.folder", "not one of inputs.properties"},
		{"an input no field uses", drafts, "        folder: $inputs.folder\n", "", "inputs.properties.folder", "no field of spec uses it"},
		{"a default that is a reference", weekly, `default: "Europe/Belgrade"`, `default: "$call.zone"`, "inputs.properties.timezone.default", "no reference"},
		{"no turn", ask, ask[strings.Index(ask, "      turn:"):], "", tool + ".turn", "agent and prompt"},
		{"no prompt", ask, "        prompt: $call.prompt\n", "", tool + ".turn.prompt", "is required"},
		{"a turn's other field", drafts, "        folder: $inputs.folder\n", "        folder: $inputs.folder\n        workspace: w\n", watch + ".turn.workspace", "is not a field of a trigger's turn"},
		{"a model", drafts, "        agent: Drafter\n", "        agent: Drafter\n        model: a b\n", watch + ".turn.model", "must match"},
		{"a report", drafts, "        agent: Drafter\n", "        agent: Drafter\n        report: never\n", watch + ".turn.report", "done, every, none"},
		{"a time limit", drafts, "        agent: Drafter\n", "        agent: Drafter\n        timeout_minutes: 241\n", watch + ".turn.timeout_minutes", "from 1 to 240"},
		{"a folder that is a path", drafts, "folder: $inputs.folder", "folder: /etc", watch + ".turn.folder", "a folder's name"},
		{"a session and a folder", drafts, "      one_session: true\n      reply_to: $inputs.session\n      turn:\n        agent: Drafter\n        folder: $inputs.folder\n", "      turn:\n        agent: Drafter\n        session: $inputs.session\n        folder: social\n", watch + ".turn.folder", "leave one of them out"},
		{"a session and a report", drafts, "      one_session: true\n      reply_to: $inputs.session\n      turn:\n        agent: Drafter\n        folder: $inputs.folder\n", "      turn:\n        agent: Drafter\n        session: $inputs.session\n        report: done\n", watch + ".turn.report", "leave one of them out"},
		{"one session and another", drafts, "        folder: $inputs.folder\n", "        session: $inputs.session\n", watch + ".one_session", "leave one of them out"},
		{"one_session as text", drafts, "one_session: true", `one_session: "yes"`, watch + ".one_session", "true or false"},
		{"reply_to on a call", ask, "      turn:\n", "      reply_to: s_1\n      turn:\n", tool + ".reply_to", "every, cron and event only"},
		{"a call's name", ask, "    ask_agent:\n", "    ask:\n", "spec.triggers.ask", "such as ask_agent"},
		{"a call's inputs", ask, "required: [agent, prompt]", "required: [agent, prompt, model]", tool + ".call.inputs", "required a list of its property names"},
		{"a call with no description", ask, ask[strings.Index(ask, "        description: |"):strings.Index(ask, "        inputs:")], "", tool + ".call.description", "written for a model"},
		{"an argument there is not", ask, "$call.report", "$call.when", tool + ".turn.report", "not one of the call's inputs.properties"},
		{"an argument of another type", ask, "session: $call.session", "session: $call.timeout_minutes", tool + ".turn.session", "must be string"},
		{"an argument that may be left out", ask, "required: [agent, prompt]", "required: [prompt]", tool + ".turn.agent", "inputs.required"},
	} {
		if strings.Count(c.doc, c.old) != 1 {
			t.Fatalf("%s: the case changes nothing, or more than one thing: %q", c.name, c.old)
		}
		_, err := Parse([]byte(strings.Replace(c.doc, c.old, c.new, 1)))
		if err == nil {
			t.Errorf("%s: taken", c.name)
			continue
		}
		if r := refusal(t, err); r.Field != c.field || !strings.Contains(r.Why, c.says) {
			t.Errorf("%s: %v\nwant field %s, saying %q", c.name, r, c.field, c.says)
		}
	}
}

// Two fields that cannot stand together are refused in the file only when both
// always have a value, and at the fill when both got one.
func TestProgramFieldsThatCannotStandTogether(t *testing.T) {
	t.Parallel()
	file := func(trigger string) string {
		return `{package: p, kind: program, version: 1, title: P, description: P., needs: {agents: [Writer]},
inputs: {type: object, properties: {s: {type: string}, f: {type: string}}}, spec: {triggers: {` + trigger + `}}}`
	}
	one := file(`t: {every: 1h, one_session: true, turn: {agent: Writer, prompt: "{$inputs.f}.", session: $inputs.s}}`)
	two := file(`t: {every: 1h, turn: {agent: Writer, prompt: Go., session: $inputs.s, folder: $inputs.f}}`)
	call := func(required string) string {
		return `{package: p, kind: program, version: 1, title: P, description: P., needs: {agents: [Writer]}, spec: {triggers: {
ask_it: {call: {description: Ask., inputs: {type: object, properties: {s: {type: string}, f: {type: string}}, required: [` + required + `]}},
turn: {agent: Writer, prompt: Go., session: $call.s, folder: $call.f}}}}}`
	}
	for _, c := range []struct{ doc, with, field string }{
		{one, `{}`, ""},
		{one, `{"f":"x"}`, ""},
		{one, `{"s":"s_1"}`, "with.s"},
		{two, `{}`, ""},
		{two, `{"s":"s_1"}`, ""},
		{two, `{"f":"x"}`, ""},
		{two, `{"s":"s_1","f":"x"}`, "with.f"},
		{call(""), `{}`, ""},
		{call("s"), `{}`, ""},
		{call("s, f"), `{}`, "!spec.triggers.ask_it.turn.folder"},
		{strings.Replace(two, "s: {type: string}, f: {type: string}", `s: {type: string, default: s_1}, f: {type: string, default: x}`, 1), `{}`, "!spec.triggers.t.turn.folder"},
	} {
		p, err := Parse([]byte(c.doc))
		if want, inFile := strings.CutPrefix(c.field, "!"); inFile {
			if err == nil || refusal(t, err).Field != want {
				t.Errorf("the file: %v, want %s refused\n%s", err, want, c.doc)
			}
			continue
		}
		if err != nil {
			t.Errorf("the file: %v\n%s", err, c.doc)
			continue
		}
		_, bad := FillProgram(p, withOf(t, c.with))
		if c.field == "" && bad != nil || c.field != "" && (bad == nil || bad.Field != c.field || !strings.Contains(bad.Why, "leave one of them out")) {
			t.Errorf("with %s: %v, want %q refused\n%s", c.with, bad, c.field, c.doc)
		}
	}
}

// A call's inputs take the numbers a tool's schema takes, and no other field
// takes a decimal or a number larger than an int.
func TestProgramCallInputsTakeAnyNumber(t *testing.T) {
	t.Parallel()
	ask := programFile(t, "ask_agent")
	const at = "            prompt:  {type: string}\n"
	doc := strings.Replace(ask, at, at+"            ratio:   {type: number, minimum: 0.5, maximum: 1e3, multipleOf: 12345678901234567890}\n", 1)
	got, bad := fillOf(t, doc, `{}`)
	if doc == ask || bad != nil {
		t.Fatalf("refused, or the case changes nothing: %v", bad)
	}
	b, err := json.Marshal(got.Triggers[0].Call.Inputs["properties"].(map[string]any)["ratio"])
	if err != nil || string(b) != `{"maximum":1000,"minimum":0.5,"multipleOf":12345678901234567000,"type":"number"}` {
		t.Errorf("read as %s, %v", b, err)
	}
	for field, doc := range map[string]string{
		"spec.triggers.ask_agent.turn.timeout_minutes": strings.Replace(ask, "$call.timeout_minutes", "1.5", 1),
		"version": strings.Replace(ask, "version: 1", "version: 12345678901234567890", 1),
		"spec.triggers.ask_agent.call.inputs.properties.ratio.minimum": strings.Replace(ask, at, at+"            ratio: {type: number, minimum: .inf}\n", 1),
	} {
		if _, err := Parse([]byte(doc)); err == nil || refusal(t, err).Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}

// A program's prompts are counted together as they are filled: the first that
// goes over is refused, whole value or inside text, and 2 MiB is still taken.
func TestProgramPromptsTogether(t *testing.T) {
	t.Parallel()
	const n = MaxPrompts / run.MaxPrompt
	text, _ := json.Marshal(strings.Repeat("x", run.MaxPrompt))
	less, _ := json.Marshal(strings.Repeat("x", run.MaxPrompt-1))
	for prompt, value := range map[string]string{"$inputs.text": string(text), "{$inputs.text}.": string(less)} {
		file := func(triggers int) string {
			out := "package: p\nkind: program\nversion: 1\ntitle: P\ndescription: P.\nneeds: {agents: [Writer]}\n" +
				"inputs: {type: object, properties: {text: {type: string}}, required: [text]}\nspec:\n  triggers:\n"
			for i := range triggers {
				out += fmt.Sprintf("    t%02d: {every: 1h, turn: {agent: Writer, prompt: %q}}\n", i, prompt)
			}
			return out
		}
		if _, bad := fillOf(t, file(n), `{"text":`+value+`}`); bad != nil {
			t.Errorf("%s: 2 MiB refused: %v", prompt, bad)
		}
		_, bad := fillOf(t, file(MaxTriggers), `{"text":`+value+`}`)
		if want := fmt.Sprintf("spec.triggers.t%02d.turn.prompt", n); bad == nil || bad.Field != want || !strings.Contains(bad.Why, "2 MiB together") {
			t.Errorf("%s: %v, want %s refused", prompt, bad, want)
		}
	}
}

// An input not known yet counts for nothing when the file is checked by itself:
// a file whose filled prompts are exactly at a limit passes.
func TestProgramPromptsCountOnlyWhatIsKnown(t *testing.T) {
	t.Parallel()
	const unit = 8 << 10
	file := func(prompts ...string) string {
		out := "package: p\nkind: program\nversion: 1\ntitle: P\ndescription: P.\nneeds: {agents: [Writer]}\ninputs: {type: object, properties: {" +
			"text: {type: string, default: " + strings.Repeat("x", unit) + "}, more: {type: string}, whole: {type: string, default: y}}}\nspec:\n  triggers:\n"
		for i, p := range append(prompts, "{$inputs.whole}") {
			out += fmt.Sprintf("    t%02d: {every: 1h, turn: {agent: Writer, prompt: %q}}\n", i, p)
		}
		return out
	}
	full := strings.Repeat("{$inputs.text}", run.MaxPrompt/unit)
	together := []string{full, full, full, full, full, full, full, strings.TrimSuffix(full, "{$inputs.text}"),
		strings.Repeat("x", unit-1) + "{$inputs.more}"}
	for name, doc := range map[string]string{"one prompt": file(full + "{$inputs.more}"), "all together": file(together...)} {
		if _, bad := fillOf(t, doc, `{}`); bad != nil {
			t.Errorf("%s, exactly at its limit: %v", name, bad)
		}
		if _, bad := fillOf(t, doc, `{"more":"zz"}`); bad == nil || !strings.HasSuffix(bad.Field, ".turn.prompt") {
			t.Errorf("%s, over its limit: %v", name, bad)
		}
	}
}

// An adder's values are held to the same rules, and a refusal names the input.
func TestProgramInputsRefused(t *testing.T) {
	t.Parallel()
	weekly, drafts := programFile(t, "competitors_weekly"), programFile(t, "reddit_drafts")
	big, _ := json.Marshal(strings.Repeat("x", run.MaxPrompt))
	for _, c := range []struct{ name, doc, with, field, says string }{
		{"a required one missing", weekly, `{}`, "with.repo", "is required"},
		{"one there is not", weekly, `{"repo":"o/r","branch":"main"}`, "with.branch", "is not an input"},
		{"not text", weekly, `{"repo":7}`, "with.repo", "must be a string"},
		{"no cron", weekly, `{"repo":"o/r","time":"0 9 * *"}`, "with.time", "five fields"},
		{"no zone", weekly, `{"repo":"o/r","timezone":"Local"}`, "with.timezone", "IANA zone"},
		{"no session", drafts, `{"session":"a session"}`, "with.session", "a session's id"},
		{"empty", drafts, `{"session":""}`, "with.session", "must not be empty"},
		{"a reference", weekly, `{"repo":"{$call.repo}"}`, "with.repo", "holds no reference"},
		{"a prompt grown too long", weekly, `{"repo":` + string(big) + `}`, "spec.triggers.check.turn.prompt", "256 KiB"},
	} {
		if _, bad := fillOf(t, c.doc, c.with); bad == nil || bad.Field != c.field || !strings.Contains(bad.Why, c.says) {
			t.Errorf("%s: %v, want field %s, saying %q", c.name, bad, c.field, c.says)
		}
	}
	// An agent an input names must be listed too.
	doc := strings.Replace(weekly, "agent: Reviewer", "agent: $inputs.repo", 1)
	if _, bad := fillOf(t, doc, `{"repo":"Editor"}`); bad == nil || bad.Field != "with.repo" || !strings.Contains(bad.Why, "needs.agents") {
		t.Errorf("an unlisted agent from an input: %v", bad)
	}
	if got, bad := fillOf(t, doc, `{"repo":"Reviewer"}`); bad != nil || got.Triggers[0].Agent() != "Reviewer" {
		t.Errorf("a listed agent from an input: %v", bad)
	}
}

// A short file that names one long value many times stops at the prompt's
// limit: it is never built whole. Not parallel: what is allocated is counted for
// the whole process.
func TestProgramPromptStopsGrowing(t *testing.T) {
	doc := strings.Replace(programFile(t, "competitors_weekly"), "Do not open a PR.", strings.Repeat("{$inputs.repo}", 3000), 1)
	p, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	big, _ := json.Marshal(strings.Repeat("x", 100<<10))
	with := map[string]json.RawMessage{"repo": big}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, bad := FillProgram(p, with)
	runtime.ReadMemStats(&after)
	if bad == nil {
		t.Fatal("taken")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 256<<20 { // 2 MB, and some 40 under -race, where regexp reuses less; with no limit, 1.8 GB
		t.Errorf("filling it took %d bytes", got)
	}
}
