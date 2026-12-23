package packages

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/staysup/agentbus/policy"
)

// rulesText is a policy's rules in one line each, action[ on X][ except
// a,b], for comparing.
func rulesText(rules []policy.Rule) []string {
	var out []string
	for _, r := range rules {
		s := r.Action
		if r.On != "" {
			s += " on " + r.On
		}
		if len(r.Except) > 0 {
			s += " except " + strings.Join(r.Except, ",")
		}
		out = append(out, s)
	}
	return out
}

// The five presets are read through the same check a user's file gets
// (CheckFile, as the registry's CI and POST /api/v0/packages/check run it),
// and hold what the design says each allows and forbids.
func TestPresetsPassTheCheck(t *testing.T) {
	t.Parallel()
	perm := []string{"permissions"}
	want := map[string]struct {
		allow, forbid []string
		with          map[string]string
	}{
		"default":   {allow: []string{"read", "write", "delete", "send"}, forbid: perm},
		"read_only": {allow: []string{"read"}, forbid: perm},
		"builder":   {allow: []string{"read", "write", "delete", "tool:send on Tool::github_*"}, forbid: perm},
		"poster": {allow: []string{"read", "write", "tool:send on Tool::browseros_*"}, forbid: perm,
			with: map[string]string{"tools": "Tool::browseros_*"}},
		"organiser": {allow: []string{"read", "write", "delete", "send", "createAgent", "updateAgent", "removeAgent"},
			forbid: []string{"permissions except createAgent,updateAgent,removeAgent"}},
	}
	files, err := fs.Glob(presets(), "policies/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, name := range files {
		data, err := fs.ReadFile(presets(), name)
		if err != nil {
			t.Fatal(err)
		}
		p, err := CheckFile(name, data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got = append(got, p.Package)
		w, ok := want[p.Package]
		if !ok || p.Kind != KindPolicy || strings.TrimSuffix(path.Base(name), ".yaml") != p.Package {
			t.Errorf("%s: package %s of kind %s is no preset", name, p.Package, p.Kind)
			continue
		}
		spec, r := FillPolicy(p, raw(w.with))
		if r != nil {
			t.Errorf("%s: %v", p.Package, r)
			continue
		}
		if a, f := rulesText(spec.Allow), rulesText(spec.Forbid); !slices.Equal(a, w.allow) || !slices.Equal(f, w.forbid) || spec.Budget != nil {
			t.Errorf("%s: allow %q forbid %q budget %v; want allow %q forbid %q and no budget", p.Package, a, f, spec.Budget, w.allow, w.forbid)
		}
		for _, rule := range spec.Allow {
			if l, _ := policy.ActionLevel(rule.Action); l == policy.Permissions && p.Package != "organiser" {
				t.Errorf("%s allows %s, under permissions", p.Package, rule.Action)
			}
		}
	}
	slices.Sort(got)
	want5 := slices.Sorted(slices.Values(Presets()))
	if !slices.Equal(got, want5) {
		t.Fatalf("the presets are %v, want %v", got, want5)
	}
	// Every set holds them, a source build's that was not packed too.
	s, err := Load(fstest.MapFS{}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := s.Get(KindPolicy, "default"); !ok || p.Source != SourceFramework {
		t.Fatalf("default is not served: %+v %v", p, ok)
	}
}

// goodPolicy is a valid policy package; each refusal case changes one thing.
const goodPolicy = `package: test_policy
kind: policy
version: 1
title: Test policy
description: A test policy.
inputs:
  type: object
  properties:
    agent: {type: string, default: "Agent::Agy Reviewer"}
spec:
  allow:
    - action: read
    - action: startTurn
      on: Session::s_*
    - action: tool:send
      on: Tool::github_*
      except: [Tool::github_merge_pull_request]
    - action: read
      on: Model::openai/gpt-5.1:latest
  forbid:
    - action: permissions
      except: [createAgent]
    - action: startTurn
      on: $inputs.agent
  budget: {limit_usd: 20, per: month}
`

// swapIn is doc with old replaced by new once; the case must change it.
func swapIn(t *testing.T, doc, old, new string) string {
	t.Helper()
	if !strings.Contains(doc, old) {
		t.Fatalf("the case changes nothing: %q", old)
	}
	return strings.Replace(doc, old, new, 1)
}

// refusedAt says doc is refused at field, with a sentence that says says.
func refusedAt(t *testing.T, name, doc, field, says string) {
	t.Helper()
	_, err := Parse([]byte(doc))
	if err == nil {
		t.Errorf("%s: taken", name)
		return
	}
	r := refusal(t, err)
	if r.Field != field || !strings.Contains(r.Why, says) {
		t.Errorf("%s: %q, want field %q saying %q", name, r.Error(), field, says)
	}
}

// A policy that names an unknown level, operation or resource is refused,
// with its field and a sentence naming what is wrong.
func TestPolicyRefusals(t *testing.T) {
	t.Parallel()
	p, err := Parse([]byte(goodPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if spec, r := FillPolicy(p, nil); r != nil || spec.Budget == nil || spec.Budget.LimitUSD != 20 || spec.Forbid[1].On != "Agent::Agy Reviewer" {
		t.Fatalf("the good policy: %+v %v", spec, r)
	}
	swap := func(old, new string) string { return swapIn(t, goodPolicy, old, new) }
	for _, c := range []struct{ name, doc, field, says string }{
		{"unknown level", swap("action: read", "action: admin"), "spec.allow[0].action", `"admin" is no level, action or tool call`},
		{"unknown operation", swap("action: startTurn\n      on: Session", "action: startTurns\n      on: Session"), "spec.allow[1].action", `"startTurns" is no level, action or tool call`},
		{"tool at permissions", swap("action: tool:send", "action: tool:permissions"), "spec.allow[2].action", "no level, action or tool call"},
		{"unknown type", swap("on: Session::s_*", "on: Robot::s_*"), "spec.allow[1].on", `"Robot" names no known type of resource`},
		{"no type", swap("on: Session::s_*", "on: s_*"), "spec.allow[1].on", "is no resource: a resource is Type::name"},
		{"a tool on an agent", swap("on: Tool::github_*", "on: Agent::github"), "spec.allow[2].on", "is no tool"},
		{"except names no action", swap("except: [createAgent]", "except: [makeAgent]"), "spec.forbid[0].except[0]", `"makeAgent" is no resource`},
		{"except under another level", swap("except: [createAgent]", "except: [startTurn]"), "spec.forbid[0].except[0]", "is under write, not under this rule's level, permissions"},
		{"except an action of a named rule", swap("on: $inputs.agent", "on: $inputs.agent\n      except: [stopTurn]"), "spec.forbid[1].except[0]", "only a rule on a level skips actions"},
		{"rule field", swap("    - action: read\n", "    - action: read\n      when: always\n"), "spec.allow[0].when", "is not a field of a rule"},
		{"no action", swap("    - action: read\n", "    - on: Tool::x\n"), "spec.allow[0].action", "is required"},
		{"spec field", swap("  budget:", "  mode: copy\n  budget:"), "spec.mode", "is not a field of a policy"},
		{"allow not a list", "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n  allow: read\n", "spec.allow", "must be a list of rules"},
		{"budget per", swap("per: month", "per: week"), "spec.budget.per", "must be tree or month"},
		{"budget zero", swap("limit_usd: 20", "limit_usd: 0"), "spec.budget.limit_usd", "more than 0"},
		{"input in an action", swap("action: read", "action: $inputs.agent"), "spec.allow[0].action", "an input fills a rule's on only"},
		{"optional input with no default", swap(`agent: {type: string, default: "Agent::Agy Reviewer"}`, "agent: {type: string}"), "inputs.properties.agent", "must be required or have a default"},
		{"default no resource", swap(`default: "Agent::Agy Reviewer"`, `default: "reviewer"`), "inputs.properties.agent.default", `"reviewer" is no resource`},
	} {
		refusedAt(t, c.name, c.doc, c.field, c.says)
	}
	// A budget in cents reads as a decimal.
	if p, err := Parse([]byte(swap("limit_usd: 20", "limit_usd: 0.01"))); err != nil {
		t.Errorf("a decimal budget: %v", err)
	} else if spec, _ := FillPolicy(p, nil); spec.Budget == nil || spec.Budget.LimitUSD != 0.01 {
		t.Errorf("a decimal budget: %+v", spec.Budget)
	}
}

// on is absent or names a resource: present and empty it would match any
// resource, so it is refused in the file, as an input's default, and as a
// value given in with.
func TestPolicyEmptyOnInTheFile(t *testing.T) {
	t.Parallel()
	refusedAt(t, "on empty", swapIn(t, goodPolicy, "on: Session::s_*", `on: ""`), "spec.allow[1].on", "is empty")
}

func TestPolicyEmptyOnAsADefault(t *testing.T) {
	t.Parallel()
	refusedAt(t, "default empty", swapIn(t, goodPolicy, `default: "Agent::Agy Reviewer"`, `default: ""`), "inputs.properties.agent.default", "is empty")
}

func TestPolicyEmptyOnInWith(t *testing.T) {
	t.Parallel()
	s, err := Load(fstest.MapFS{}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	poster, _ := s.Get(KindPolicy, "poster")
	if spec, r := FillPolicy(poster, raw(map[string]string{"tools": ""})); r == nil || r.Field != "with.tools" || !strings.Contains(r.Why, "is empty") {
		t.Fatalf("poster with tools empty: %+v %v, want with.tools refused as empty", spec, r)
	}
}

// A resource's name is what its type's own names allow: a saved agent's name
// with spaces, a model id with / and :; a tool's and an id's shape. Only a
// trailing * is a pattern, and its prefix is held to text alone.
func TestPolicyResourceNames(t *testing.T) {
	t.Parallel()
	for _, on := range []string{"Agent::Agy Reviewer", "Agent::Agy *", "Model::openai/gpt-5.1:latest", "Model::anthropic/*",
		"Tool::github_create_pull_request", "Session::s_9f2c", "Turn::t_10d1fbc4cdf42210", "Workspace::ws_*", "Agent::*"} {
		doc := swapIn(t, goodPolicy, "on: Session::s_*", "on: "+strconvQuote(on))
		if _, err := Parse([]byte(doc)); err != nil {
			t.Errorf("%s: %v", on, err)
		}
	}
	for on, says := range map[string]string{
		"Agent::a*b":                         "other than as its last character",
		"Agent::**":                          "other than as its last character",
		"Agent:: Agy":                        "starts with a space",
		"Agent::Agy ":                        "ends with a space",
		"Agent::Agy\tReviewer":               "control character",
		"Agent::" + strings.Repeat("a", 101): "no agent's name",
		"Tool::GitHub_create":                "no tool's name",
		"Model::-x":                          "no model's name",
		"Session::s 1":                       "no session's name",
		"Agent::":                            "the name after Agent:: is empty",
	} {
		doc := swapIn(t, goodPolicy, "on: Session::s_*", "on: "+strconvQuote(on))
		refusedAt(t, on, doc, "spec.allow[1].on", says)
	}
}

// A Key:: name is the API's id. A package's file cannot hold one: the
// secret check reads "Key::" as a key's assignment, so it is checked here by
// the type's check alone, as a request's rules will be.
func TestPolicyKeyNames(t *testing.T) {
	t.Parallel()
	if why := ResourceName("Key", "ci-poster"); why != "" {
		t.Errorf("Key::ci-poster: %s", why)
	}
	if why := ResourceName("Key", "ci/1"); why == "" {
		t.Errorf("Key::ci/1 passes")
	}
}

// strconvQuote is s as a YAML double-quoted string.
func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Every value of an input's enum is checked as a resource, not only the
// first.
func TestPolicyEveryEnumValue(t *testing.T) {
	t.Parallel()
	doc := swapIn(t, goodPolicy, `agent: {type: string, default: "Agent::Agy Reviewer"}`, `agent: {type: string, enum: ["Agent::a", "Agent::b", "nobody"]}`+"\n  required: [agent]")
	refusedAt(t, "a bad enum value", doc, "inputs.properties.agent.enum", `"nobody" is no resource`)
}

// A tool call's rule skips tools only.
func TestPolicyToolExceptTakesTools(t *testing.T) {
	t.Parallel()
	refusedAt(t, "a tool rule skipping an agent", swapIn(t, goodPolicy, "except: [Tool::github_merge_pull_request]", "except: [Agent::x]"),
		"spec.allow[2].except[0]", "a tool's call skips only resources Tool::name")
}

// An input fills on, never except: a caller never chooses what a forbid
// skips.
func TestPolicyInputNeverInExcept(t *testing.T) {
	t.Parallel()
	refusedAt(t, "an input in except", swapIn(t, goodPolicy, "except: [createAgent]", "except: [$inputs.agent]"),
		"spec.forbid[0].except[0]", "an input fills a rule's on only")
}

// Only a policy's budget limit is a decimal: an integration's spec refuses
// one, as an agent's does.
func TestDecimalOnlyInABudget(t *testing.T) {
	t.Parallel()
	integ, err := os.ReadFile("testdata/registry/integrations/github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(string(integ), "spec:\n", "spec:\n  timeout: 1.5\n", 1)
	refusedAt(t, "an integration's decimal", doc, "spec.timeout", "only a policy's budget.limit_usd takes a decimal")
	refusedAt(t, "an agent's decimal", strings.Replace(good, "  mode: sandbox", "  mode: 1.5", 1), "spec.mode", "only a policy's budget.limit_usd takes a decimal")
	refusedAt(t, "a policy's decimal elsewhere", swapIn(t, goodPolicy, "version: 1", "version: 1.5"), "version", "only a policy's budget.limit_usd takes a decimal")
}

// FillPolicy puts each input where the rules name it; a missing input, or a
// value that is no resource, is refused with with.<name>.
func TestFillPolicy(t *testing.T) {
	t.Parallel()
	s, err := Load(fstest.MapFS{}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	poster, _ := s.Get(KindPolicy, "poster")
	if spec, r := FillPolicy(poster, raw(map[string]string{"tools": "Tool::reddit_post"})); r != nil || spec.Allow[2].On != "Tool::reddit_post" {
		t.Fatalf("filled: %+v %v", spec, r)
	}
	for _, c := range []struct {
		with  map[string]json.RawMessage
		field string
	}{
		{nil, "with.tools"},
		{raw(map[string]string{"tools": "reddit"}), "with.tools"},
		{raw(map[string]string{"tools": "Agent::x"}), "with.tools"},
		{raw(map[string]string{"other": "Tool::x"}), "with.other"},
	} {
		if _, r := FillPolicy(poster, c.with); r == nil || r.Field != c.field {
			t.Errorf("%v: %v, want %s", c.with, r, c.field)
		}
	}
	lead, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if _, r := FillPolicy(lead, nil); r == nil || r.Field != "from" {
		t.Errorf("an agent package as a policy: %v", r)
	}
}

// A packed policy named as a preset replaces it, whole and never merged, and
// its source says it came from the registry; one that fails the check stops
// the load, as it stops the pack.
func TestPackedPolicyReplacesThePreset(t *testing.T) {
	t.Parallel()
	own := "package: default\nkind: policy\nversion: 7\ntitle: Our default\ndescription: Reads only.\nspec:\n  allow:\n    - action: read\n"
	s, err := Load(fstest.MapFS{"policies/default.yaml": {Data: []byte(own)}}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := s.Get(KindPolicy, "default")
	if !ok || p.Source != SourceBuiltin || p.Version != 7 || p.Title != "Our default" {
		t.Fatalf("default: %+v", p)
	}
	spec, r := FillPolicy(p, nil)
	if r != nil || !slices.Equal(rulesText(spec.Allow), []string{"read"}) || spec.Forbid != nil {
		t.Fatalf("default's rules: %+v %v; want the packed file's alone", spec, r)
	}
	if n := len(s.List(KindPolicy)); n != len(Presets()) {
		t.Fatalf("%d policies, want %d", n, len(Presets()))
	}
	if b, _ := s.Get(KindPolicy, "builder"); b.Source != SourceFramework {
		t.Fatalf("builder: %+v", b)
	}
	bad := strings.Replace(own, "action: read", "action: admin", 1)
	if _, err := Load(fstest.MapFS{"policies/default.yaml": {Data: []byte(bad)}}, SourceBuiltin); err == nil || !strings.Contains(err.Error(), "policies/default.yaml") {
		t.Fatalf("a bad default: %v", err)
	}
	// Presets hands out a copy.
	names := Presets()
	names[0] = "changed"
	if Presets()[0] != "default" {
		t.Fatal("Presets hands out its own list")
	}
}

// A key that is present holds a value: a null on, except, allow, forbid or
// budget is refused, in YAML ("on:" with nothing after it) and in JSON
// (null), never read as absent, where on would match any resource. A null
// input default and a null value in with are refused too.
func TestPolicyNullIsNoAbsence(t *testing.T) {
	t.Parallel()
	const leaveOut = "leave the field out"
	swap := func(old, new string) string { return swapIn(t, goodPolicy, old, new) }
	jsonDoc := func(edit func(spec map[string]any)) string {
		rule := func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		}
		spec := map[string]any{
			"allow":  []any{rule("action", "read"), rule("action", "tool:send", "on", "Tool::github_*", "except", []any{"Tool::github_merge"})},
			"forbid": []any{rule("action", "permissions")},
			"budget": rule("limit_usd", 20, "per", "month"),
		}
		edit(spec)
		b, err := json.Marshal(map[string]any{"package": "test_policy", "kind": "policy", "version": 1, "title": "T", "description": "D.", "spec": spec})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	allow1 := func(spec map[string]any) map[string]any { return spec["allow"].([]any)[1].(map[string]any) }
	if _, err := Parse([]byte(jsonDoc(func(map[string]any) {}))); err != nil {
		t.Fatalf("the JSON policy: %v", err)
	}
	for _, c := range []struct{ name, doc, field string }{
		{"yaml on", swap("on: Session::s_*", "on:"), "spec.allow[1].on"},
		{"yaml except", swap("except: [Tool::github_merge_pull_request]", "except:"), "spec.allow[2].except"},
		{"yaml allow", "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n  allow:\n  forbid:\n    - action: permissions\n", "spec.allow"},
		{"yaml forbid", "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n  allow:\n    - action: read\n  forbid:\n", "spec.forbid"},
		{"yaml budget", swap("  budget: {limit_usd: 20, per: month}", "  budget:"), "spec.budget"},
		{"json on", jsonDoc(func(s map[string]any) { allow1(s)["on"] = nil }), "spec.allow[1].on"},
		{"json except", jsonDoc(func(s map[string]any) { allow1(s)["except"] = nil }), "spec.allow[1].except"},
		{"json allow", jsonDoc(func(s map[string]any) { s["allow"] = nil }), "spec.allow"},
		{"json forbid", jsonDoc(func(s map[string]any) { s["forbid"] = nil }), "spec.forbid"},
		{"json budget", jsonDoc(func(s map[string]any) { s["budget"] = nil }), "spec.budget"},
	} {
		refusedAt(t, c.name, c.doc, c.field, leaveOut)
	}
	// A null default, in YAML and in JSON, is no value.
	refusedAt(t, "yaml default", swap(`default: "Agent::Agy Reviewer"`, "default: null"), "inputs.properties.agent.default", "must be a string")
	jsonDefault := strings.Replace(jsonDoc(func(s map[string]any) { allow1(s)["on"] = "$inputs.tools" }), `"description":"D.",`,
		`"description":"D.","inputs":{"type":"object","properties":{"tools":{"type":"string","default":null}}},`, 1)
	refusedAt(t, "json default", jsonDefault, "inputs.properties.tools.default", "must be a string")
	// A null in with is no value.
	s, err := Load(fstest.MapFS{}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	poster, _ := s.Get(KindPolicy, "poster")
	if spec, r := FillPolicy(poster, map[string]json.RawMessage{"tools": json.RawMessage("null")}); r == nil || r.Field != "with.tools" {
		t.Errorf("poster with tools null: %+v %v, want with.tools refused", spec, r)
	}
}
