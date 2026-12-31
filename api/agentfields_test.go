package api

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
)

// Every field of an agent may be sent beside from too: newAgentKeys, the names
// a create from a package takes, has each of agents.Fields.
func TestACreateFromAPackageTakesEveryField(t *testing.T) {
	t.Parallel()
	for _, f := range reflect.VisibleFields(reflect.TypeFor[agents.Fields]()) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "-" && !newAgentKeys[name] {
			t.Errorf("%s is a field of an agent, and a create from a package refuses it", name)
		}
	}
	e := newJobsEnv(t)
	withAgents(t, e)
	servePackage(t, e, "1", "")
	code, raw := with(t, e, token, "POST", "/api/v0/agents", `{"from":{"package":"test_role"},"memory":{"CLAUDE.md":"Mine."}}`)
	if code != http.StatusCreated && code != http.StatusOK || !strings.Contains(raw, `"memory":{"CLAUDE.md":"Mine."}`) {
		t.Errorf("memory sent beside from: %d %s", code, raw)
	}
}
