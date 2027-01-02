// Package packagestest gives a test the create of an agent of its own: POST
// /api/v0/agents makes one only from a package, so the test's agent is a package
// file. The file lists no needs and no lines, so the agent runs on any machine
// and keeps every line of its maker, and a test of something else reads as if
// the agent had none. A test about needs or a listed package names one with
// from. A test about an agent from an older release writes its stored row
// (agents.Store.Create), never through the API. Only tests import this package.
package packagestest

import (
	"encoding/json"
	"fmt"
)

// inFile are the fields the package file gives. The rest of the body goes over
// it, as a caller's does.
var inFile = []string{"harness", "access", "model", "files"}

// Agent is the body of a create for the agent body describes, a JSON object of an
// agent's fields with its harness and access.
func Agent(body string) string {
	var fields map[string]any
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		panic(fmt.Sprintf("packagestest: %v in %s", err, body))
	}
	return text(Fields(fields))
}

// Fields is Agent of a body as a map. A body that names its package already is
// answered as it is. It changes nothing of agent.
func Fields(agent map[string]any) map[string]any {
	for _, k := range []string{"from", "file"} {
		if _, has := agent[k]; has {
			return agent
		}
	}
	out, spec := map[string]any{}, map[string]any{"name": "Test agent"}
	for k, v := range agent {
		out[k] = v
	}
	for _, k := range inFile {
		if v, has := out[k]; has {
			spec[k] = v
			delete(out, k)
		}
	}
	out["file"] = text(map[string]any{"package": "test_agent", "kind": "agent", "version": 1, "title": "Test agent",
		"description": "An agent of a test.", "spec": spec})
	return out
}

func text(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic("packagestest: " + err.Error())
	}
	return string(b)
}
