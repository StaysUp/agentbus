package api

import (
	"testing"

	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
)

// handlerActions are a machine action's kinds, each by the name a policy's
// rule gives it.
var handlerActions = map[string]string{
	"folder.check": "checkFolder", "folder.make": "makeFolder", "folder.list": "listFolder",
}

// A policy's rules name actions from one vocabulary (policy.Actions), and it
// is the client API's: every route's op at the level the route names, and the
// handler's own actions, at their levels. No name is in one and not the
// other, so a rule never names an action no route has, and a route is never
// left out of what a rule can name.
func TestPolicyVocabularyIsTheRoutes(t *testing.T) {
	t.Parallel()
	vocab := policy.Actions()
	seen := map[string]bool{}
	for _, rt := range routes {
		if rt.self {
			continue
		}
		seen[rt.op] = true
		if l, ok := vocab[rt.op]; !ok || l != rt.level {
			t.Errorf("%s %s: op %s is at %s, and the vocabulary files it at %q", rt.method, rt.path, rt.op, rt.level, l)
		}
	}
	for _, k := range machineKinds {
		name, ok := handlerActions[k.name]
		if !ok {
			t.Errorf("machine action %s has no action name", k.name)
			continue
		}
		seen[name] = true
		if vocab[name] != k.level {
			t.Errorf("machine action %s is at %s, and the vocabulary files %s at %q", k.name, k.level, name, vocab[name])
		}
	}
	for _, name := range []string{"refreshModels", "runShell"} {
		seen[name] = true
	}
	if vocab["refreshModels"] != policy.Write || vocab["runShell"] != policy.Permissions {
		t.Errorf("refreshModels is at %s and runShell at %s, want write and permissions", vocab["refreshModels"], vocab["runShell"])
	}
	for name := range vocab {
		if !seen[name] {
			t.Errorf("the vocabulary names %s, which no route or handler has", name)
		}
	}
}

// A policy's Session::, Turn::, Workspace:: and Key:: names are held to the
// API's own path id shape.
func TestPolicyIDsAreThePathIDs(t *testing.T) {
	t.Parallel()
	if packages.IDShape() != sessionID.String() {
		t.Fatalf("a policy's id shape is %s, the API's %s", packages.IDShape(), sessionID.String())
	}
}
