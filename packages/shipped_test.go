package packages

import (
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// copyWords are the words of Copy that no shipped agent's text says any more: a
// copy of the folder, an apply, unapplied work.
var copyWords = regexp.MustCompile(`(?i)\bcop(y|ies)\b|\bappl(y|ied|ies)\b|unapplied`)

// general are the agent packages with no role. They bring no lines: an agent
// made from one manages AgentBus as the key that made it may (#1026).
var general = map[string]bool{"agy": true, "claude": true, "codex": true, "opencode": true}

// The agents AgentBus ships work in the place they are given: none asks for a
// copy, and no text of theirs speaks of a copy or an apply. The general ones'
// packages bring no lines, and say how to take managing away; a role's
// package forbids changing permissions.
func TestShippedAgentsAreDirect(t *testing.T) {
	s, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	agents := s.List(KindAgent)
	if len(agents) != 9 {
		t.Fatalf("%d agent packages, want the nine", len(agents))
	}
	for _, p := range agents {
		if mode := p.Spec["mode"]; mode != policy.Direct {
			t.Errorf("%s: mode %v, want direct", p.Package, mode)
		}
		role, _ := p.Spec["description"].(string)
		for what, text := range map[string]string{"description": p.Description, "role": role} {
			if w := copyWords.FindString(text); w != "" {
				t.Errorf("%s: its %s says %q", p.Package, what, w)
			}
		}
		lines := p.Lines()
		if general[p.Package] {
			if lines.Allow != nil || len(lines.Forbid) != 0 {
				t.Errorf("%s, a general package, brings lines: %+v", p.Package, lines)
			}
			if !strings.Contains(p.Description, "forbid permissions") {
				t.Errorf("%s: its description does not say how to take managing away", p.Package)
			}
			continue
		}
		if lines.Allow != nil {
			continue // an allow list: it keeps only what it names
		}
		if decide(lines, policy.Ask{Action: "permissions"}) {
			t.Errorf("%s: its key may change permissions", p.Package)
		}
	}
}

// No role agent AgentBus ships may do anything that is filed under permissions,
// on any object a line can name: no key, no agent, no secret, no machine. And
// every word of any agent package's lines is one AgentBus knows: none is retired.
func TestShippedAgentsChangeNoPermission(t *testing.T) {
	s, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	var on []string
	for _, typ := range policy.ResourceTypes {
		on = append(on, policy.New(typ), policy.Every(typ), policy.Named(typ, "x"))
	}
	for _, p := range s.List(KindAgent) {
		lines := p.Lines()
		if w := lines.Warnings(nil); len(w) != 0 {
			t.Errorf("%s: its lines hold a word that matches nothing: %q", p.Package, w)
		}
		if general[p.Package] {
			continue
		}
		asked := 0
		for action, level := range policy.Actions() {
			if level != policy.Permissions {
				continue
			}
			asked++
			for _, o := range append([]string{""}, on...) {
				if decide(lines, policy.Ask{Action: action, On: o}) {
					t.Errorf("%s: its key allows %s on %q", p.Package, action, o)
				}
			}
		}
		if asked < 30 {
			t.Fatalf("asked %d actions of permissions, want them all", asked)
		}
	}
}

// The builder hands its work over by a push and a pull request through the
// GitHub integration, and its lines allow that and nothing wider: no write
// through any other integration, no send (an issue, a comment) and no delete
// there, and no power over keys. The designer and the reviewer keep theirs.
func TestTheBuildersLinesAllowAPushAndAPullRequest(t *testing.T) {
	s, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	use := func(level policy.Level, name string) policy.Ask {
		return policy.Ask{Action: policy.Use, Level: level, On: policy.Named(policy.Integration, name)}
	}
	for name, want := range map[string]map[policy.Ask]bool{
		"builder": {
			use(policy.Write, "github"): true, use(policy.Read, "github"): true,
			use(policy.Write, "gitlab"): false, use(policy.Write, "github2"): false,
			use(policy.Send, "github"): false, use(policy.Delete, "github"): false,
			{Action: "permissions"}: false, {Action: "createKey"}: false,
		},
		"designer": {use(policy.Write, "github"): false, use(policy.Send, "github"): false, {Action: "permissions"}: false},
		"reviewer": {use(policy.Write, "github"): false, use(policy.Send, "github"): false, {Action: "startTurn"}: false},
	} {
		p, ok := s.Get(KindAgent, name)
		if !ok {
			t.Fatalf("no package %s", name)
		}
		for ask, may := range want {
			if got := decide(p.Lines(), ask); got != may {
				t.Errorf("%s: %s %s at %s: %v, want %v", name, ask.Action, ask.On, ask.Level, got, may)
			}
		}
	}
}

// decide is policy.Decide for a key of lines below one that may do everything.
func decide(lines policy.Spec, ask policy.Ask) bool {
	return policy.Decide([]policy.Link{{Key: "top", Spec: &policy.Spec{}}, {Key: "agent", Spec: &lines}}, ask).Allow
}
