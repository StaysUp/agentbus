package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

// #929: GET /api/v0/workspaces pages with limit and before, and keeps only
// the workspaces of an agent or a folder. Paging returns each workspace once,
// in the order of the whole list; a filter returns only those that match, and
// is applied before the page is cut. Without limit the list is whole, as it
// was, and next_before is null.
func TestListWorkspacesPagesAndFilters(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const agent = ids.AgentID("a_0123456789abcdef")
	const shared = "fld_aaaaaaaaaaaaaaaa"
	type page struct {
		Workspaces []struct {
			ID string `json:"workspace"`
		} `json:"workspaces"`
		NextBefore *int64 `json:"next_before"`
	}
	get := func(query string) (int, page, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/workspaces"+query, nil))
		var p page
		if resp.StatusCode == http.StatusOK && json.Unmarshal([]byte(raw), &p) != nil {
			t.Fatalf("%s: %s", query, raw)
		}
		return resp.StatusCode, p, raw
	}
	idsOf := func(p page) []string {
		out := []string{}
		for _, w := range p.Workspaces {
			out = append(out, w.ID)
		}
		return out
	}
	// all pages the list with limit, following next_before to its end.
	all := func(query string, limit int) []string {
		t.Helper()
		got := []string{}
		before := ""
		for n := 0; ; n++ {
			if n > 20 {
				t.Fatalf("%s: paging does not end", query)
			}
			q := fmt.Sprintf("?limit=%d%s%s", limit, query, before)
			code, p, raw := get(q)
			if code != http.StatusOK {
				t.Fatalf("%s: %d %s", q, code, raw)
			}
			if len(p.Workspaces) > limit {
				t.Fatalf("%s: %d workspaces, more than limit", q, len(p.Workspaces))
			}
			got = append(got, idsOf(p)...)
			if p.NextBefore == nil {
				return got
			}
			if len(p.Workspaces) != limit {
				t.Fatalf("%s: a page of %d with more to read, want %d", q, len(p.Workspaces), limit)
			}
			before = fmt.Sprintf("&before=%d", *p.NextBefore)
		}
	}

	// Seven workspaces. Those at 1, 5 and 6 have a session of the agent, and
	// those at 2 and 5 work in the shared folder: 5 is both.
	var made, ofAgent, inShared []string
	for i := 0; i < 7; i++ {
		ref := fmt.Sprintf("fld_%016x", i+1)
		if i == 2 || i == 5 {
			ref = shared
		}
		resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(`{"folder_ref":"`+ref+`","mode":"direct"}`)))
		var ws struct {
			ID string `json:"workspace"`
		}
		if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil || ws.ID == "" {
			t.Fatalf("workspace %d: %d %s", i, resp.StatusCode, raw)
		}
		resp, raw = do(t, e.req(t, "POST", "/api/v0/sessions", strings.NewReader(`{"workspace":"`+ws.ID+`"}`)))
		var sc SessionCreated
		if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &sc) != nil {
			t.Fatalf("session %d: %d %s", i, resp.StatusCode, raw)
		}
		owner := ids.AgentID("claude")
		if i == 1 || i == 5 || i == 6 {
			owner = agent
		}
		if _, err := e.store.SetSessionAgent(ids.SessionID(sc.Session), owner, "claude", time.Now()); err != nil {
			t.Fatal(err)
		}
		// Newest first, as the list reads them.
		made = append([]string{ws.ID}, made...)
		if owner == agent {
			ofAgent = append([]string{ws.ID}, ofAgent...)
		}
		if ref == shared {
			inShared = append([]string{ws.ID}, inShared...)
		}
	}

	// Whole, as before: every workspace and no next page.
	code, p, raw := get("")
	if code != http.StatusOK || !reflect.DeepEqual(idsOf(p), made) || p.NextBefore != nil || !strings.Contains(raw, `"next_before":null`) {
		t.Fatalf("whole list: %d %s, want %v and next_before null", code, raw, made)
	}
	// Pages of every size give each workspace once, in the same order.
	for limit := 1; limit <= 8; limit++ {
		if got := all("", limit); !reflect.DeepEqual(got, made) {
			t.Errorf("limit %d: %v, want %v", limit, got, made)
		}
	}
	// A filter, paged or not, keeps only what matches.
	for _, c := range []struct {
		query string
		want  []string
	}{
		{"&agent=" + url.QueryEscape(string(agent)), ofAgent},
		{"&folder_ref=" + shared, inShared},
		{"&agent=" + url.QueryEscape(string(agent)) + "&folder_ref=" + shared, []string{made[1]}},
		{"&agent=a_ffffffffffffffff", []string{}},
	} {
		for _, limit := range []int{1, 2, 1000} {
			if got := all(c.query, limit); !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s, limit %d: %v, want %v", c.query, limit, got, c.want)
			}
		}
	}

	// What it refuses, each with 400.
	for _, q := range []string{"?limit=0", "?limit=1001", "?limit=x", "?before=0", "?before=x",
		"?limit=1&limit=2", "?agent=", "?agent=a%20b", "?folder_ref=", "?folder_ref=fld%0a"} {
		if code, _, raw := get(q); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", q, code, raw)
		}
	}
}

// #929: the agent filter is decided on the sessions the key sees, so a session it
// does not see never puts a workspace in its list, nor tells that it is there.
func TestTheAgentFilterAsksOnlyWhatTheKeySees(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	ref, machine := x.folderRef(t, t.TempDir())
	ws := x.makeWorkspace(t, ref, machine, false)
	keeper := x.agentBy(t, token, "Keeper")
	for _, o := range []struct{ bearer, agent string }{{x.alice.key.Key, "Painter"}, {token, "Keeper"}} {
		if code, raw := with(t, x.env, o.bearer, "POST", "/api/v0/sessions", `{"agent":"`+o.agent+`","workspace":"`+ws+`"}`); code != http.StatusCreated {
			t.Fatalf("%s opens one: %d %s", o.agent, code, raw)
		}
	}
	lists := func(bearer string, agent ids.AgentID) bool {
		t.Helper()
		code, raw := with(t, x.env, bearer, "GET", "/api/v0/workspaces?agent="+string(agent), "")
		if code != http.StatusOK {
			t.Fatalf("agent=%s: %d %s", agent, code, raw)
		}
		return strings.Contains(raw, `"`+ws+`"`)
	}
	if !lists(token, keeper) || !lists(token, x.alice.agent) {
		t.Error("the owner's list lacks the workspace of both agents")
	}
	if !lists(x.alice.key.Key, x.alice.agent) {
		t.Error("Alice's list lacks the workspace of her own session")
	}
	if lists(x.alice.key.Key, keeper) {
		t.Error("Alice's list holds the workspace for the owner's session, which she does not see")
	}
}
