package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages/packagestest"
)

// An agent's write names the version it read (DESIGN_PRINCIPLES.md #23,
// issue #609), as a settings write does. GET, POST and PUT send the agent's
// version as ETag, and the list carries it. A PUT or DELETE with an If-Match
// the agent is no longer at gets 412 and changes nothing, so an edit from an
// old read never undoes a newer one (on 59dad10 it answered 200 and put the
// model back). * replaces whatever is there, and in this release a write
// with no If-Match is still taken. It reads version from JSON, so it builds
// on a tree without the field and fails there on what the service answers.
func TestAgentWriteNamesTheVersionItRead(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	send := func(method, path, match, body string) (*http.Response, string) {
		t.Helper()
		r := e.req(t, method, path, strings.NewReader(body))
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		return do(t, r)
	}
	tagOf := func(resp *http.Response, raw string) string {
		t.Helper()
		var a versioned
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			t.Fatalf("%d %s: %v", resp.StatusCode, raw, err)
		}
		tag := resp.Header.Get("ETag")
		if a.Version == "" || tag != strconv.Quote(a.Version) {
			t.Fatalf("ETag %q, version %q: want the version, quoted", tag, a.Version)
		}
		if !strings.Contains(resp.Header.Get("Access-Control-Expose-Headers"), "ETag") {
			t.Fatalf("ETag is not exposed: %q", resp.Header.Get("Access-Control-Expose-Headers"))
		}
		return tag
	}
	model := func(id string) string {
		t.Helper()
		resp, raw := send("GET", "/api/v0/agents/"+id, "", "")
		var a SavedAgent
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &a) != nil {
			t.Fatalf("GET agent %s: %d %s", id, resp.StatusCode, raw)
		}
		return a.Model
	}

	resp, raw := send("POST", "/api/v0/agents", "", packagestest.Agent(`{"name":"Reviewer","harness":"claude","access":"subscription","model":"sonnet","mode":"direct"}`))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST: %d %s", resp.StatusCode, raw)
	}
	created := tagOf(resp, raw)
	var ag SavedAgent
	_ = json.Unmarshal([]byte(raw), &ag)
	path := "/api/v0/agents/" + string(ag.ID)

	// Two clients read the agent: they hold the same version.
	resp, raw = send("GET", path, "", "")
	if read := tagOf(resp, raw); read != created {
		t.Fatalf("GET's ETag %s, POST's %s", read, created)
	}
	resp, raw = send("GET", "/api/v0/agents", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v0/agents: %d %s", resp.StatusCode, raw)
	}
	var list struct {
		Agents []versioned `json:"agents"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, a := range list.Agents {
		if a.ID != ag.ID {
			continue
		}
		listed = true
		if strconv.Quote(a.Version) != created {
			t.Fatalf("the list's version %q, ETag %s", a.Version, created)
		}
	}
	if !listed {
		t.Fatalf("the list does not hold %s: %s", ag.ID, raw)
	}

	// The first saves from the version it read: 200, and a new ETag.
	resp, raw = send("PUT", path, created, `{"name":"Reviewer","harness":"claude","access":"subscription","model":"opus"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT at the current version: %d %s", resp.StatusCode, raw)
	}
	edited := tagOf(resp, raw)
	if edited == created {
		t.Fatalf("the ETag stayed %s after an edit", edited)
	}
	resp, raw = send("GET", path, "", "")
	if got := tagOf(resp, raw); got != edited {
		t.Fatalf("GET after the edit: ETag %s, want the PUT's %s", got, edited)
	}

	// The second saves from its old read: 412, and the first edit stays.
	resp, raw = send("PUT", path, created, `{"name":"Reviewer two","harness":"claude","access":"subscription","model":"sonnet"}`)
	if resp.StatusCode != http.StatusPreconditionFailed || !strings.Contains(raw, "the agent changed since the version in If-Match was read; GET it again and apply your change to what is there now") {
		t.Fatalf("PUT from an old read: %d %s, want 412", resp.StatusCode, raw)
	}
	if m := model(string(ag.ID)); m != "opus" {
		t.Fatalf("after the refused PUT the model is %q, want opus", m)
	}
	// An If-Match that is no quoted version is refused, never taken as *.
	resp, raw = send("PUT", path, strings.Trim(edited, `"`), `{"name":"Reviewer","harness":"claude","access":"subscription","model":"sonnet"}`)
	if resp.StatusCode != http.StatusPreconditionRequired {
		t.Fatalf("PUT with an unquoted If-Match: %d %s, want 428", resp.StatusCode, raw)
	}
	if m := model(string(ag.ID)); m != "opus" {
		t.Fatalf("after the unquoted If-Match the model is %q, want opus", m)
	}
	// An entity tag is its bytes as written, in double quotes only: in other
	// quotes it names no version (428), and an escape is not decoded, so
	// "\x31" is another version than "1" (412).
	bare := strings.Trim(edited, `"`)
	escaped := `"`
	for _, c := range bare {
		escaped += fmt.Sprintf(`\x%02x`, c)
	}
	escaped += `"`
	for _, c := range []struct {
		match string
		want  int
	}{
		{"`" + bare + "`", http.StatusPreconditionRequired},
		{"'" + bare + "'", http.StatusPreconditionRequired},
		{escaped, http.StatusPreconditionFailed},
	} {
		resp, raw = send("PUT", path, c.match, `{"name":"Reviewer","harness":"claude","access":"subscription","model":"sonnet"}`)
		if resp.StatusCode != c.want {
			t.Fatalf("PUT with If-Match %s: %d %s, want %d", c.match, resp.StatusCode, raw, c.want)
		}
		if m := model(string(ag.ID)); m != "opus" {
			t.Fatalf("after If-Match %s the model is %q, want opus", c.match, m)
		}
	}
	// Nor is one that is there but empty, or sent twice, taken as none.
	for _, sent := range [][]string{{""}, {"", created}, {edited, created}} {
		for method, body := range map[string]string{"PUT": `{"name":"Reviewer","harness":"claude","access":"subscription","model":"sonnet"}`, "DELETE": ""} {
			r := e.req(t, method, path, strings.NewReader(body))
			r.Header["If-Match"] = sent
			if resp, raw := do(t, r); resp.StatusCode != http.StatusPreconditionRequired {
				t.Fatalf("%s with If-Match %q: %d %s, want 428", method, sent, resp.StatusCode, raw)
			}
			if m := model(string(ag.ID)); m != "opus" {
				t.Fatalf("after %s with If-Match %q the model is %q, want opus", method, sent, m)
			}
		}
	}

	// * replaces whatever is there.
	resp, raw = send("PUT", path, "*", `{"name":"Reviewer","harness":"claude","access":"subscription","model":"haiku"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT with *: %d %s", resp.StatusCode, raw)
	}
	star := tagOf(resp, raw)
	// No If-Match is still taken in this release.
	resp, raw = send("PUT", path, "", `{"name":"Reviewer","harness":"claude","access":"subscription","model":"sonnet"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT with no If-Match: %d %s, want 200 in this release", resp.StatusCode, raw)
	}
	current := tagOf(resp, raw)
	if current == star || star == edited {
		t.Fatalf("ETags %s, %s, %s: want a new one for each edit", edited, star, current)
	}

	// DELETE: an old version gets 412 and the agent stays; the current one
	// removes it.
	resp, raw = send("DELETE", path, edited, "")
	if resp.StatusCode != http.StatusPreconditionFailed || !strings.Contains(raw, "the agent changed since the version in If-Match was read") {
		t.Fatalf("DELETE from an old read: %d %s, want 412", resp.StatusCode, raw)
	}
	if m := model(string(ag.ID)); m != "sonnet" {
		t.Fatalf("after the refused DELETE the model is %q, want sonnet", m)
	}
	if resp, raw = send("DELETE", path, current, ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE at the current version: %d %s", resp.StatusCode, raw)
	}
	if resp, raw = send("GET", path, "", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET after the DELETE: %d %s", resp.StatusCode, raw)
	}

	// DELETE with * and with no If-Match each remove an agent.
	for name, match := range map[string]string{"Any": "*", "None": ""} {
		a := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"`+name+`","harness":"claude","access":"subscription","mode":"direct"}`))
		if resp, raw := send("DELETE", "/api/v0/agents/"+string(a.ID), match, ""); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("DELETE with If-Match %q: %d %s", match, resp.StatusCode, raw)
		}
	}
}

// A version counts its own agent's changes only. Two people each have a key and
// an agent the other may not see. One edits theirs between the other's two
// edits, and the other's version moves by exactly one each time, so it tells
// nothing of anyone else's work.
func TestAnAgentsVersionTellsNothingOfAnothers(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	call := func(key, method, path, body string) (string, int) {
		t.Helper()
		code, raw := with(t, e, key, method, path, body)
		var a versioned
		if code >= 300 || json.Unmarshal([]byte(raw), &a) != nil {
			t.Fatalf("%s %s: %d %s", method, path, code, raw)
		}
		n, err := strconv.Atoi(a.Version)
		if err != nil {
			t.Fatalf("version %q is no number", a.Version)
		}
		return "/api/v0/agents/" + string(a.ID), n
	}
	edit := func(key, path, name, model string) int {
		t.Helper()
		_, n := call(key, "PUT", path, `{"name":"`+name+`","harness":"claude","access":"subscription","model":"`+model+`"}`)
		return n
	}
	create := func(key, name string) (string, int) {
		t.Helper()
		return call(key, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"`+name+`","harness":"claude","access":"subscription","mode":"direct"}`))
	}
	alice, bob := makeKeyAs(t, e, token, "alice").Key, makeKeyAs(t, e, token, "bob").Key
	alices, made := create(alice, "Painter")
	bobs, other := create(bob, "Mason")
	if code, raw := with(t, e, alice, "GET", bobs, ""); code != http.StatusNotFound {
		t.Fatalf("alice reads bob's agent: %d %s, want 404", code, raw)
	}
	first := edit(alice, alices, "Painter", "opus")
	between := edit(bob, bobs, "Mason", "opus")
	second := edit(alice, alices, "Painter", "sonnet")
	if first != made+1 || second != first+1 {
		t.Errorf("alice's versions are %d, %d, %d with bob's work between, want each one more", made, first, second)
	}
	if other != made || between != first {
		t.Errorf("bob's versions are %d, %d, want %d, %d as alice's: each agent has a count of its own", other, between, made, first)
	}
}

// versioned is the part of a SavedAgent the tests above read.
type versioned struct {
	ID      ids.AgentID `json:"id"`
	Version string      `json:"version"`
}

// The description says so: PUT and DELETE of an agent read If-Match, not
// yet required, and answer 412 and 428.
func TestAgentWritesDescribeIfMatch(t *testing.T) {
	t.Parallel()
	doc := loadSpec(t)
	item := doc.Paths.Value("/api/v0/agents/{id}")
	for _, method := range []string{"PUT", "DELETE"} {
		o := item.GetOperation(method)
		var header bool
		for _, p := range o.Parameters {
			if p.Value.In == "header" && p.Value.Name == "If-Match" {
				header = true
				if p.Value.Required {
					t.Errorf("%s: If-Match is required, want optional in this release", method)
				}
			}
		}
		if !header {
			t.Errorf("%s: no If-Match header", method)
		}
		for _, status := range []string{"412", "428"} {
			if o.Responses.Value(status) == nil {
				t.Errorf("%s: no %s reply", method, status)
			}
		}
		if !strings.Contains(o.Description, "will be refused with 428") {
			t.Errorf("%s: the description does not say a write without If-Match will be refused", method)
		}
	}
}
