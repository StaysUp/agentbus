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

// The four presets are read through the same check a user's file gets
// (CheckFile, as the registry's CI and POST /api/v0/packages/check run it),
// and hold what the design says each allows and forbids.
func TestPresetsPassTheCheck(t *testing.T) {
	t.Parallel()
	perm := []string{"permissions"}
	want := map[string]struct {
		allow, forbid []string
		with          map[string]string
	}{
		"read_only": {allow: []string{"read"}, forbid: perm},
		"builder":   {allow: []string{"read", "write", "delete", "use on Integration::github"}, forbid: perm},
		"poster": {allow: []string{"read", "write", "send on Integration::browseros"}, forbid: perm,
			with: map[string]string{"integration": "Integration::browseros"}},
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
		if a, f := rulesText(spec.Allow), rulesText(spec.Forbid); !slices.Equal(a, w.allow) || !slices.Equal(f, w.forbid) {
			t.Errorf("%s: allow %q forbid %q; want allow %q forbid %q", p.Package, a, f, w.allow, w.forbid)
		}
	}
	slices.Sort(got)
	names := slices.Sorted(slices.Values(Presets()))
	if !slices.Equal(got, names) {
		t.Fatalf("the presets are %v, want %v", got, names)
	}
	// Every set holds them, a source build's that was not packed too.
	s, err := Load(fstest.MapFS{}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := s.Get(KindPolicy, "read_only"); !ok || p.Source != SourceFramework {
		t.Fatalf("read_only is not served: %+v %v", p, ok)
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
    - action: use
      on: Integration::github*
      except: [Integration::github_work]
    - action: read
      on: Model::openai/gpt-5.1:latest
  forbid:
    - action: permissions
      except: [createAgent]
    - action: startTurn
      on: $inputs.agent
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

// A policy whose shape cannot be read is refused, with its field and a
// sentence naming what is wrong.
func TestPolicyRefusals(t *testing.T) {
	t.Parallel()
	p, err := Parse([]byte(goodPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if spec, r := FillPolicy(p, nil); r != nil || spec.Forbid[1].On != "Agent::Agy Reviewer" {
		t.Fatalf("the good policy: %+v %v", spec, r)
	}
	swap := func(old, new string) string { return swapIn(t, goodPolicy, old, new) }
	for _, c := range []struct{ name, doc, field, says string }{
		{"no type", swap("on: Session::s_*", "on: s_*"), "spec.allow[1].on", "names no type: an object is Type::name"},
		{"rule field", swap("    - action: read\n", "    - action: read\n      when: always\n"), "spec.allow[0].when", "is not a field of a line"},
		{"no action", swap("    - action: read\n", "    - on: Agent::x\n"), "spec.allow[0].action", "is required"},
		{"spec field", swap("spec:\n", "spec:\n  mode: copy\n"), "spec.mode", "is not a field of a policy"},
		{"allow not a list", "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n  allow: read\n", "spec.allow", "must be a list of lines"},
		{"a budget", swap("spec:\n", "spec:\n  budget: {limit_usd: 20, per: month}\n"), "spec.budget", "is not a field of a policy"},
		{"limits", swap("spec:\n", "spec:\n  limits: {turn_minutes: 9}\n"), "spec.limits", "is not a field of a policy"},
		{"input in an action", swap("action: read", "action: $inputs.agent"), "spec.allow[0].action", "an input fills a line's on only"},
		{"optional input with no default", swap(`agent: {type: string, default: "Agent::Agy Reviewer"}`, "agent: {type: string}"), "inputs.properties.agent", "must be required or have a default"},
		{"default no resource", swap(`default: "Agent::Agy Reviewer"`, `default: "reviewer"`), "inputs.properties.agent.default", `"reviewer" names no type`},
	} {
		refusedAt(t, c.name, c.doc, c.field, c.says)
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
	if spec, r := FillPolicy(poster, raw(map[string]string{"integration": ""})); r == nil || r.Field != "with.integration" || !strings.Contains(r.Why, "is empty") {
		t.Fatalf("poster with integration empty: %+v %v, want with.integration refused as empty", spec, r)
	}
}

// A line that names something unknown is kept, whatever it names, and the
// check of the package warns of it.
func TestPolicyKeepsWhatIsUnknown(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ old, new, warns string }{
		{"action: read", "action: admin", "spec.allow[0].action"},
		{"action: use", "action: tool:send", "spec.allow[2].action"},
		{"on: Session::s_*", "on: Robot::x", "spec.allow[1].on"},
		{"except: [createAgent]", "except: [makeAgent]", "spec.forbid[0].except[0]"},
	} {
		p, err := Parse([]byte(swapIn(t, goodPolicy, c.old, c.new)))
		if err != nil {
			t.Errorf("%s: %v", c.new, err)
			continue
		}
		if ws := PolicyWarnings(p); !slices.ContainsFunc(ws, func(w string) bool { return strings.HasPrefix(w, c.warns+": ") }) {
			t.Errorf("%s: %q, want a warning at %s", c.new, ws, c.warns)
		}
	}
	for _, on := range []string{"Agent::Agy Reviewer", "Agent::a*b", "Agent::**", "Model::openai/gpt-5.1:latest", "Session::s 1", "Folder::mac:~/Sites/**"} {
		if _, err := Parse([]byte(swapIn(t, goodPolicy, "on: Session::s_*", "on: "+strconvQuote(on)))); err != nil {
			t.Errorf("%s: %v", on, err)
		}
	}
}

// allow [] in a package's file stays an empty list, and absent stays absent.
func TestPolicyEmptyAllowInAFile(t *testing.T) {
	t.Parallel()
	const head = "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n"
	for doc, empty := range map[string]bool{head + "  allow: []\n": true, head + "  forbid: []\n": false} {
		p, err := Parse([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if spec, r := FillPolicy(p, nil); r != nil || (spec.Allow != nil) != empty || len(spec.Allow) != 0 {
			t.Errorf("%q fills as %#v %v", doc, spec.Allow, r)
		}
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
	refusedAt(t, "a bad enum value", doc, "inputs.properties.agent.enum", `"nobody" names no type`)
}

// An input fills on, never except: a caller never chooses what a forbid
// skips.
func TestPolicyInputNeverInExcept(t *testing.T) {
	t.Parallel()
	refusedAt(t, "an input in except", swapIn(t, goodPolicy, "except: [createAgent]", "except: [$inputs.agent]"),
		"spec.forbid[0].except[0]", "an input fills a line's on only")
}

// No field is a decimal: an integration's spec refuses
// one, as an agent's does.
func TestNoFieldIsADecimal(t *testing.T) {
	t.Parallel()
	integ, err := os.ReadFile("testdata/registry/integrations/github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(string(integ), "spec:\n", "spec:\n  timeout: 1.5\n", 1)
	refusedAt(t, "an integration's decimal", doc, "spec.timeout", "no field takes a decimal")
	refusedAt(t, "an agent's decimal", strings.Replace(good, "  mode: sandbox", "  mode: 1.5", 1), "spec.mode", "no field takes a decimal")
	refusedAt(t, "a policy's decimal elsewhere", swapIn(t, goodPolicy, "version: 1", "version: 1.5"), "version", "no field takes a decimal")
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
	if spec, r := FillPolicy(poster, raw(map[string]string{"integration": "Integration::reddit"})); r != nil || spec.Allow[2].On != "Integration::reddit" {
		t.Fatalf("filled: %+v %v", spec, r)
	}
	for _, c := range []struct {
		with  map[string]json.RawMessage
		field string
	}{
		{nil, "with.integration"},
		{raw(map[string]string{"integration": "reddit"}), "with.integration"},
		{raw(map[string]string{"other": "Integration::x"}), "with.other"},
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
	own := "package: read_only\nkind: policy\nversion: 7\ntitle: Our own\ndescription: Reads only.\nspec:\n  allow:\n    - action: read\n"
	s, err := Load(fstest.MapFS{"policies/read_only.yaml": {Data: []byte(own)}}, SourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := s.Get(KindPolicy, "read_only")
	if !ok || p.Source != SourceBuiltin || p.Version != 7 || p.Title != "Our own" {
		t.Fatalf("read_only: %+v", p)
	}
	spec, r := FillPolicy(p, nil)
	if r != nil || !slices.Equal(rulesText(spec.Allow), []string{"read"}) || spec.Forbid != nil {
		t.Fatalf("its lines: %+v %v; want the packed file's alone", spec, r)
	}
	if n := len(s.List(KindPolicy)); n != len(Presets()) {
		t.Fatalf("%d policies, want %d", n, len(Presets()))
	}
	if b, _ := s.Get(KindPolicy, "builder"); b.Source != SourceFramework {
		t.Fatalf("builder: %+v", b)
	}
	bad := strings.Replace(own, "action: read", "on: Agent::x", 1)
	if _, err := Load(fstest.MapFS{"policies/read_only.yaml": {Data: []byte(bad)}}, SourceBuiltin); err == nil || !strings.Contains(err.Error(), "policies/read_only.yaml") {
		t.Fatalf("a bad file: %v", err)
	}
	// Presets hands out a copy.
	names := Presets()
	names[0] = "changed"
	if Presets()[0] != "read_only" {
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
			"allow":  []any{rule("action", "read"), rule("action", "use", "on", "Integration::github*", "except", []any{"Integration::github_work"})},
			"forbid": []any{rule("action", "permissions")},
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
		{"yaml except", swap("except: [Integration::github_work]", "except:"), "spec.allow[2].except"},
		{"yaml allow", "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n  allow:\n  forbid:\n    - action: permissions\n", "spec.allow"},
		{"yaml forbid", "package: test_policy\nkind: policy\nversion: 1\ntitle: T\ndescription: D.\nspec:\n  allow:\n    - action: read\n  forbid:\n", "spec.forbid"},
		{"json on", jsonDoc(func(s map[string]any) { allow1(s)["on"] = nil }), "spec.allow[1].on"},
		{"json except", jsonDoc(func(s map[string]any) { allow1(s)["except"] = nil }), "spec.allow[1].except"},
		{"json allow", jsonDoc(func(s map[string]any) { s["allow"] = nil }), "spec.allow"},
		{"json forbid", jsonDoc(func(s map[string]any) { s["forbid"] = nil }), "spec.forbid"},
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
	if spec, r := FillPolicy(poster, map[string]json.RawMessage{"integration": json.RawMessage("null")}); r == nil || r.Field != "with.integration" {
		t.Errorf("poster with integration null: %+v %v, want with.integration refused", spec, r)
	}
}
