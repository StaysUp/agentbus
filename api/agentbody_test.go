package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/packages/packagestest"

	"github.com/getkin/kin-openapi/openapi3"
)

// The description takes the body of a new agent, and of an edit, exactly when
// the service does: a create needs mode (direct or copy), and
// an edit takes those three or keeps the agent's mode when mode is omitted,
// empty or null.
func TestOpenAPIAgentBodiesMatchTheService(t *testing.T) {
	t.Parallel()
	doc := loadSpec(t)
	e := newJobsEnv(t)
	withAgents(t, e)
	const agent = "/api/v0/agents"
	saved := saveAgent(t, e, "POST", agent, packagestest.Agent(`{"name":"Lead","harness":"claude","access":"subscription","mode":"direct"}`))
	for _, tc := range []struct {
		method, body string
		wantStatus   int
		wantMode     string
	}{
		{"POST", `{"name":"One","harness":"claude","access":"subscription","mode":"direct","from":{"package":"claude"},"file":"x"}`, http.StatusBadRequest, ""},
		{"POST", `{"name":"Two","harness":"claude","access":"subscription","mode":""}`, http.StatusBadRequest, ""},
		{"POST", `{"name":"NullMode","harness":"claude","access":"subscription","mode":null}`, http.StatusBadRequest, ""},
		{"POST", `{"name":"Three","harness":"claude","access":"subscription","mode":"admin"}`, http.StatusBadRequest, ""},
		{"POST", `{"name":"Extra","harness":"claude","access":"subscription","mode":"copy","extra":1}`, http.StatusBadRequest, ""},
		{"POST", `null`, http.StatusBadRequest, ""},
		{"POST", `{"name":"Four","harness":"claude","access":"subscription","mode":"direct"}`, http.StatusCreated, "direct"},
		{"POST", `{"name":"Six","harness":"claude","access":"subscription","mode":"sandbox"}`, http.StatusBadRequest, ""},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription"}`, http.StatusOK, "direct"},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription","mode":""}`, http.StatusOK, "direct"},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription","mode":null}`, http.StatusOK, "direct"},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription","mode":"admin"}`, http.StatusBadRequest, ""},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription","mode":"copy","extra":1}`, http.StatusBadRequest, ""},
		{"POST", `{"name":"Seven","harness":"claude","access":"subscription","mode":"direct"}`, http.StatusCreated, "direct"},
		{"POST", `{"name":"Eight","harness":"claude","access":"subscription","mode":"direct","box":"none"}`, http.StatusBadRequest, ""},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription"}`, http.StatusOK, "direct"},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription","box":null}`, http.StatusBadRequest, ""},
		{"PUT", `{"name":"Lead","harness":"claude","access":"subscription","box":"none"}`, http.StatusBadRequest, ""},
		{"PUT", `null`, http.StatusBadRequest, ""},
	} {
		path, url := agent, agent
		if tc.method == "PUT" {
			path, url = agent+"/{id}", agent+"/"+string(saved.ID)
		}
		if tc.method == "POST" && tc.body != "null" {
			tc.body = packagestest.Agent(tc.body)
		}
		var body any
		if err := json.Unmarshal([]byte(tc.body), &body); err != nil {
			t.Fatal(err)
		}
		takes := tc.wantStatus < 300
		schema := doc.Paths.Value(path).GetOperation(tc.method).RequestBody.Value.Content.Get("application/json").Schema.Value
		if err := schema.VisitJSON(body); (err == nil) != takes {
			t.Errorf("%s %s: the description says %v, want it to take the body: %v", tc.method, tc.body, err, takes)
		}
		resp, raw := do(t, e.req(t, tc.method, url, strings.NewReader(tc.body)))
		if resp.StatusCode != tc.wantStatus {
			t.Errorf("%s %s: %d %s, want %d", tc.method, tc.body, resp.StatusCode, raw, tc.wantStatus)
			continue
		}
		if takes {
			var got SavedAgent
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatalf("%s %s: decode reply: %v", tc.method, tc.body, err)
			}
			if got.Mode != tc.wantMode {
				t.Errorf("%s %s: saved mode %q, want %q", tc.method, tc.body, got.Mode, tc.wantMode)
			}
			var gotJSON any
			if err := json.Unmarshal([]byte(raw), &gotJSON); err != nil {
				t.Fatal(err)
			}
			replySchema := doc.Paths.Value(path).GetOperation(tc.method).Responses.Status(tc.wantStatus).Value.Content.Get("application/json").Schema.Value
			if err := replySchema.VisitJSON(gotJSON); err != nil {
				t.Errorf("%s %s: reply failed SavedAgent schema: %v", tc.method, tc.body, err)
			}
		}
	}
	// No agent is made of another mode, or changed to one.
	for _, c := range []struct{ method, url, why string }{{"POST", agent, agents.BadMode}, {"PUT", agent + "/" + string(saved.ID), agents.ModeFixed}} {
		body := `{"name":"Five","harness":"claude","access":"subscription","mode":"copy"}`
		if c.method == "POST" {
			body = packagestest.Agent(body)
		}
		resp, raw := do(t, e.req(t, c.method, c.url, strings.NewReader(body)))
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, c.why) {
			t.Errorf("%s mode copy: %d %s, want 400 with %q", c.method, resp.StatusCode, raw, c.why)
		}
	}
	// A malformed create body says a package is required; an edit keeps mode
	// optional.
	resp, raw := do(t, e.req(t, "POST", agent, strings.NewReader(`not json`)))
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "with from, a package's name, or file, a package's text") {
		t.Errorf("malformed POST: %d %s, want 400 naming the package as required", resp.StatusCode, raw)
	}
	resp, raw = do(t, e.req(t, "PUT", agent+"/"+string(saved.ID), strings.NewReader(`not json`)))
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "and optionally model, key_env, description, mode") {
		t.Errorf("malformed PUT: %d %s, want 400 keeping mode optional", resp.StatusCode, raw)
	}
}

// Both bodies hold the same fields under the same rules; only mode differs.
func TestOpenAPIAgentBodiesDifferOnlyInMode(t *testing.T) {
	t.Parallel()
	doc := loadSpec(t)
	body := func(method, path string) *openapi3.Schema {
		return doc.Paths.Value(path).GetOperation(method).RequestBody.Value.Content.Get("application/json").Schema.Value
	}
	made, edit := body("POST", "/api/v0/agents"), body("PUT", "/api/v0/agents/{id}")
	// A new agent requires its package, one way or the other, and nothing else:
	// the package gives the fields an edit requires.
	if len(made.Required) != 0 || len(made.AnyOf) != 0 || len(made.OneOf) != 2 ||
		!slices.Equal(made.OneOf[0].Value.Required, []string{"from"}) || !slices.Equal(made.OneOf[1].Value.Required, []string{"file"}) {
		t.Fatalf("a new agent requires %v, one of %v; want from or file", made.Required, made.OneOf)
	}
	if got, want := slices.Sorted(slices.Values(edit.Required)), []string{"access", "harness", "name"}; !slices.Equal(got, want) {
		t.Errorf("an edit requires %v, want %v", got, want)
	}
	for name, s := range map[string]*openapi3.Schema{"NewAgent": made, "AgentRequest": edit} {
		if s.AdditionalProperties.Has == nil || *s.AdditionalProperties.Has {
			t.Errorf("%s allows unknown fields", name)
		}
	}
	for name, f := range edit.Properties {
		if name != "mode" && !reflect.DeepEqual(made.Properties[name], f) {
			t.Errorf("%s is not the same in both bodies", name)
		}
	}
}
