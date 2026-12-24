package packages

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// withNeeds is good with needs, a YAML block, before its spec.
func withNeeds(needs string) string { return strings.Replace(good, "spec:\n", needs+"spec:\n", 1) }

// An agent package's lines are read as a key's policy is, allow [] apart from
// absent, and Lines hands out a copy: the package is served to everyone.
func TestNeedsHoldsTheRolesLines(t *testing.T) {
	p, err := Parse([]byte(withNeeds("needs:\n  policy:\n    allow:\n      - action: read\n      - {action: startTurn, on: 'Agent::Reviewer'}\n    forbid:\n      - {action: write, except: [startTurn]}\n")))
	if err != nil {
		t.Fatal(err)
	}
	want := policy.Spec{Allow: []policy.Rule{{Action: "read"}, {Action: "startTurn", On: "Agent::Reviewer"}},
		Forbid: []policy.Rule{{Action: "write", Except: []string{"startTurn"}}}}
	if !reflect.DeepEqual(p.Lines(), want) {
		t.Fatalf("lines %+v, want %+v", p.Lines(), want)
	}
	p.Lines().Allow[0].Action = "send"
	p.Lines().Forbid[0].Except[0] = "send"
	if !reflect.DeepEqual(p.Lines(), want) {
		t.Fatalf("a caller changed the package's lines: %+v", p.Lines())
	}
	// Read back from its own JSON, as GET /api/v0/packages/{kind}/{id} sends it.
	p.Source = ""
	b, _ := json.Marshal(p)
	again, err := Parse(b)
	if err != nil || !reflect.DeepEqual(again.Lines(), want) {
		t.Fatalf("read back: %v %s", err, b)
	}
	for needs, allow := range map[string]string{
		"":                               `{}`,
		"needs: {policy: {allow: []}}\n": `{"allow":[]}`,
	} {
		p, err := Parse([]byte(withNeeds(needs)))
		if err != nil {
			t.Errorf("%q: %v", needs, err)
			continue
		}
		if b, _ := json.Marshal(p.Lines()); string(b) != allow {
			t.Errorf("%q: lines %s, want %s", needs, b, allow)
		}
	}
}

// What needs cannot hold is refused, its field named: a dependency (none is
// matched yet), a policy no key would take, a value left empty, an input.
func TestNeedsRefusals(t *testing.T) {
	for _, c := range []struct{ needs, field, why string }{
		{"needs: {harness: claude}\n", "needs.harness", "needs has policy only"},
		{"needs: {policy: {}, packages: [integration/github]}\n", "needs.packages", "needs has policy only"},
		{"needs:\n", "needs", "must be an object"},
		{"needs: {}\n", "needs", "holds nothing"},
		{"needs: {policy: {}}\n", "needs.policy", "takes nothing away"},
		{"needs: {policy: {forbid: []}}\n", "needs.policy", "takes nothing away"},
		{"needs: [read]\n", "needs", "must be an object"},
		{"needs: {policy: }\n", "needs.policy", "must be an object"},
		{"needs: {policy: {limits: 1}}\n", "needs.policy.limits", "is not a field of a policy"},
		{"needs: {policy: {allow: }}\n", "needs.policy.allow", "present with no value"},
		{"needs: {policy: {allow: [{on: 'Agent::x'}]}}\n", "needs.policy.allow[0].action", "is required"},
		{"needs: {policy: {forbid: [{action: read, on: x}]}}\n", "needs.policy.forbid[0].on", "names no type"},
		{"needs: {policy: {allow: [{action: startTurn, on: $inputs.harness}]}}\n", "needs.policy.allow[0].on", "takes no input"},
		{"needs: {policy: {allow: [{action: startTurn, on: 'Agent::$inputs.harness'}]}}\n", "needs.policy.allow[0].on", "takes no input"},
	} {
		_, err := Parse([]byte(withNeeds(c.needs)))
		if err == nil {
			t.Errorf("%q: taken", c.needs)
			continue
		}
		if r := refusal(t, err); r.Field != c.field || !strings.Contains(r.Why, c.why) {
			t.Errorf("%q: %v, want field %s and %q", c.needs, r, c.field, c.why)
		}
	}
	pol := "package: p\nkind: policy\nversion: 1\ntitle: P\ndescription: P.\nneeds: {policy: {}}\nspec: {allow: [{action: read}]}\n"
	if _, err := Parse([]byte(pol)); err == nil || refusal(t, err).Field != "needs" {
		t.Errorf("needs on a policy: %v", err)
	}
}

// A line that names something unknown is kept, with a warning that names it.
func TestNeedsWarnOfUnknownNames(t *testing.T) {
	p, err := Parse([]byte(withNeeds("needs: {policy: {allow: [{action: read}, {action: launchRocket}, {action: read, on: 'Planet::x'}]}}\n")))
	if err != nil {
		t.Fatal(err)
	}
	w := Warnings(p)
	if len(w) != 2 || !strings.HasPrefix(w[0], `needs.policy.allow[1].action: "launchRocket" is no action`) || !strings.HasPrefix(w[1], `needs.policy.allow[2].on: "Planet" is no type`) {
		t.Fatalf("warnings %q", w)
	}
}
