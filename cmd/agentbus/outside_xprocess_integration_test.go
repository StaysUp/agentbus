//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages/packagestest"
)

// toolCallX is a tool.requested or a tool.outside of a turn in control's record.
type toolCallX struct {
	Kind     string `json:"kind"`
	ID       string `json:"tool_id"`
	Tool     string `json:"tool_name"`
	Session  string `json:"session"`
	Turn     string `json:"turn"`
	Exchange string `json:"exchange"`
}

// fileCallsX reads both out of a session's events, as the API answers them.
func fileCallsX(t *testing.T, code int, b []byte) (calls, marks []toolCallX) {
	t.Helper()
	var page struct {
		Events []json.RawMessage `json:"events"`
	}
	if code != 200 || json.Unmarshal(b, &page) != nil {
		t.Fatalf("GET events: %d %s", code, b)
	}
	for _, e := range page.Events {
		var c toolCallX
		json.Unmarshal(e, &c)
		switch c.Kind {
		case "tool.requested":
			calls = append(calls, c)
		case "tool.outside":
			marks = append(marks, c)
		default:
			continue
		}
		t.Logf("%s", e)
	}
	return calls, marks
}

// checkOutsideX checks a turn whose reply called first with a path outside its
// folders and second with none: each call is recorded once, one tool.outside names
// the first, and the turn's tools summary says so of it alone.
func checkOutsideX(t *testing.T, first, second string, calls, marks []toolCallX, code int, tools []byte) {
	t.Helper()
	if len(calls) != 2 || calls[0].Tool != first || calls[1].Tool != second {
		t.Fatalf("tool.requested on control: %+v, want %s then %s, each once", calls, first, second)
	}
	want := calls[0]
	want.Kind = "tool.outside"
	if len(marks) != 1 || marks[0] != want {
		t.Errorf("tool.outside on control: %+v, want one, %+v", marks, want)
	}
	var v struct {
		Calls []struct {
			ID      string
			Outside *bool
		}
	}
	if code != 200 || json.Unmarshal(tools, &v) != nil || len(v.Calls) != 2 {
		t.Fatalf("GET tools: %d %s", code, tools)
	}
	for _, c := range v.Calls {
		if c.ID == calls[0].ID && (c.Outside == nil || !*c.Outside) || c.ID != calls[0].ID && c.Outside != nil {
			t.Errorf("the tools summary: %s, want outside on %s alone", tools, first)
		}
	}
}

func anthropicCalls(calls ...[2]string) string {
	var blocks []string
	for _, c := range calls {
		blocks = append(blocks, `{"type":"tool_use","id":"toolu_`+c[0]+`","name":"`+c[0]+`","input":`+c[1]+`}`)
	}
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[` + strings.Join(blocks, ",") +
		`],"stop_reason":"tool_use","usage":{"input_tokens":5,"output_tokens":1}}`
}

// A turn on a separate runner whose file tool writes outside its folder ends
// done, the file is there, and control's record holds a tool.outside of the call.
// The call that writes inside has none, and each call is recorded once: on the
// tool's own login, where the runner records the turn's calls, and on a key, where
// control's relay does.
func TestXProcFileToolOutsideTheFolder(t *testing.T) {
	t.Parallel()
	patch := func(path string) string {
		return "*** Begin Patch\n*** Add File: " + path + "\n+by the agent\n*** End Patch"
	}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	claude := func(out, in string) string {
		return anthropicCalls([2]string{"Write", js(map[string]string{"file_path": out, "content": "by the agent"})},
			[2]string{"Edit", js(map[string]string{"file_path": in, "old_string": "nobody", "new_string": "the agent"})})
	}
	for _, c := range []struct {
		name, harness, access, typ string
		first, second              string // the calls' tools
		body                       string // the fake agent's request
		reply                      func(out, in string) string
	}{
		{"claude on its login", "claude", "subscription", "application/json", "Write", "Edit", "ABTEST_FAKE_CALL=1", claude},
		{"claude on a key", "claude", "openrouter", "application/json", "Write", "Edit", "ABTEST_FAKE_CALL=1", claude},
		{"codex on its login", "codex", "subscription", "text/event-stream", "exec", "apply_patch",
			`ABTEST_FAKE_CODEX_BODY={"model":"gpt-x","stream":true,"store":false,"prompt_cache_key":"th-1","tools":[{"type":"custom","name":"exec"}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"@PROMPT@"}]}]}`,
			func(out, in string) string {
				return `data: {"type":"response.completed","response":{"model":"gpt-x","status":"completed","output":[` +
					`{"type":"custom_tool_call","id":"i1","call_id":"c1","name":"exec","input":` + js("text(await tools.apply_patch("+js(patch(out))+"))") + `},` +
					`{"type":"custom_tool_call","id":"i2","call_id":"c2","name":"apply_patch","input":` + js(patch(in)) + `}],` +
					`"usage":{"input_tokens":5,"output_tokens":1}}}` + "\n\n"
			}},
		{"opencode on a key", "opencode", "openrouter", "text/event-stream", "write", "patch", "ABTEST_FAKE_OPENCODE_BODY=" + freshOpencodeBody("@PROMPT@"),
			func(out, in string) string {
				return `data: {"id":"g","object":"chat.completion.chunk","model":"z-ai/glm-5.3-flash","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[` +
					`{"index":0,"id":"k1","type":"function","function":{"name":"write","arguments":` + js(js(map[string]string{"path": out, "content": "by the agent"})) + `}},` +
					`{"index":1,"id":"k2","type":"function","function":{"name":"patch","arguments":` + js(js(map[string]string{"patchText": patch(in)})) + `}}]},"finish_reason":null}]}` + "\n\n" +
					`data: {"id":"g","object":"chat.completion.chunk","model":"z-ai/glm-5.3-flash","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}` + "\n\ndata: [DONE]\n\n"
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			folder, out := t.TempDir(), filepath.Join(t.TempDir(), "notes.md")
			vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", c.typ)
				io.WriteString(w, c.reply(out, filepath.Join(folder, "in.txt")))
			}))
			t.Cleanup(vendor.Close)
			x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + vendor.URL, "AGENTBUS_TEST_CHATGPT_UPSTREAM=" + vendor.URL, "AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + vendor.URL}, c.harness)
			agent := map[string]any{"home": "person", "mode": "direct", "box": "none", "name": "Writer", "harness": c.harness, "access": c.access}
			if c.access == "openrouter" {
				agent["model"], agent["key_env"] = "z-ai/glm-5.3-flash", "AB_TEST_OR_KEY"
				x.setModelKey("openrouter", testORKey)
			}
			in := filepath.Join(folder, "in.txt")
			if err := os.WriteFile(in, []byte("by nobody"), 0o600); err != nil {
				t.Fatal(err)
			}
			x.setAgentEnv(c.body, "ABTEST_FAKE_ACT=1")
			x.addRunner("far", folder)
			fs := x.folders()
			code, raw := x.post("/api/v0/agents", packagestest.Fields(agent))
			var ag struct{ ID string }
			if code/100 != 2 || json.Unmarshal(raw, &ag) != nil {
				t.Fatalf("the agent: %d %s", code, raw)
			}
			code, st := x.startTurnX(map[string]any{"agent": ag.ID, "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "write it"})
			if code/100 != 2 || st.Turn == "" {
				t.Fatalf("start: %d %+v", code, st)
			}
			waitFor(t, "the turn to end", func() bool { return hasKind(x.recordKinds(st.Session), "run.ended") })
			_, end := x.get("/api/v0/turns/" + st.Turn)
			var v struct {
				Turn struct {
					ExitCode *int `json:"exit_code"`
				}
			}
			if json.Unmarshal(end, &v) != nil || v.Turn.ExitCode == nil || *v.Turn.ExitCode != 0 {
				t.Errorf("the turn did not end well: %s", end)
			}
			for _, p := range []string{out, in} {
				if b, err := os.ReadFile(p); err != nil || string(b) != "by the agent" {
					t.Errorf("%s: %q %v", p, b, err)
				}
			}
			code, b := x.get("/api/v0/sessions/" + st.Session + "/events")
			calls, marks := fileCallsX(t, code, b)
			code, b = x.get("/api/v0/turns/" + st.Turn + "/tools")
			checkOutsideX(t, c.first, c.second, calls, marks, code, b)
		})
	}
}

// The same for Antigravity on a Gemini API key, with control and the runner as
// two services: control's vendor for that key can be named only there.
func TestAgyFileToolOutsideTheFolder(t *testing.T) {
	t.Parallel()
	ns := startNoSecrets(t)
	out := filepath.Join(t.TempDir(), "notes.md")
	ns.keyed["agy"].mu.Lock()
	ns.keyed["agy"].stream = []byte(`data: {"candidates":[{"content":{"role":"model","parts":[` +
		`{"functionCall":{"id":"g1","name":"write_file","args":{"Path":"` + out + `","Content":"by the agent"}}},` +
		`{"functionCall":{"id":"g2","name":"run_command","args":{"CommandLine":"echo x > ` + out + `2"}}}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"totalTokenCount":4},"modelVersion":"gemini-3.8-flash","responseId":"r1"}` + "\r\n\r\n")
	ns.keyed["agy"].mu.Unlock()
	if code, _ := putSecret(t, ns.server, ns.tok, "model/gemini", "AIzaFakeSettingsKey000011112222333344"); code != 200 {
		t.Fatalf("set the key: %d", code)
	}
	code, ag := sendAPI(t, ns.server, ns.tok, "POST", "/api/v0/agents", packagestest.Fields(map[string]any{"home": "person", "mode": "direct", "box": "none", "name": "agy on its key", "harness": "agy", "access": "api"}))
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, ag)
	}
	ownEnv(t).Setenv("ABTEST_FAKE_CALL", "")
	ownEnv(t).Setenv("ABTEST_FAKE_ACT", "1")
	ownEnv(t).Setenv("ABTEST_FAKE_STDOUT", `{"conversation_id":"fake-conv-k","status":"SUCCESS","response":"pong"}`+"\n")
	ownEnv(t).Setenv("ABTEST_FAKE_AGY_BODY", `{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"tools":[{"functionDeclarations":[{"name":"write_file"}]}]}`)
	j := queueTurn(t, ns.server, ns.tok, map[string]any{"agent": ag["id"], "folder_ref": ns.ref, "machine": ns.connector, "prompt": "hello"})
	jj := waitJob(t, ns.server, ns.tok, j.ID)
	if jj.State != "finished" {
		t.Fatalf("the turn: %s %s %s", jj.State, jj.Reason, jj.Result)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "by the agent" {
		t.Errorf("the file outside: %q %v", b, err)
	}
	code, raw := getAPI(t, ns.server, ns.tok, "/api/v0/sessions/"+jj.Session+"/events")
	calls, marks := fileCallsX(t, code, []byte(raw))
	code, raw = getAPI(t, ns.server, ns.tok, "/api/v0/turns/"+jj.Turn+"/tools")
	checkOutsideX(t, "write_file", "run_command", calls, marks, code, []byte(raw))
}

// Nothing on the way between a runner and control takes a file tool's call out of
// the record: not a reply that control had whole and the runner only in part, and
// not a header someone puts on the call. A turn's credential reaches control's relay,
// so its holder can send any.
func TestXProcFileCallIsRecordedWhateverTheWay(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"a reply cut off", "an invented header"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			folder, out := t.TempDir(), filepath.Join(t.TempDir(), "notes.md")
			reply := anthropicCalls([2]string{"Write", `{"file_path":"` + out + `","content":"by the agent"}`}, [2]string{"Bash", `{"command":"true"}`})
			vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, reply)
			}))
			t.Cleanup(vendor.Close)
			x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + vendor.URL, "AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + vendor.URL}, "claude")
			x.setModelKey("openrouter", testORKey)
			u := mustURL(x.base)
			var relayed atomic.Int32
			between := httptest.NewServer(&httputil.ReverseProxy{FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0),
				Rewrite: func(r *httputil.ProxyRequest) {
					r.SetURL(u)
					if way == "an invented header" {
						r.Out.Header.Set("X-Agentbus-Tools", "Write,Edit,Bash")
					}
				},
				ModifyResponse: func(r *http.Response) error {
					if !strings.HasPrefix(r.Request.URL.Path, jobs.RelayPrefix) {
						return nil
					}
					relayed.Add(1)
					if way != "a reply cut off" {
						return nil
					}
					b, err := io.ReadAll(r.Body) // control sent all of it
					r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(b[:len(b)/2]), iotest.ErrReader(io.ErrUnexpectedEOF)))
					return err
				}})
			t.Cleanup(between.Close)
			x.setAgentEnv("ABTEST_FAKE_CALL=1")
			x.addRunnerVia(between.URL, "far", folder)
			fs := x.folders()
			code, raw := x.post("/api/v0/agents", packagestest.Fields(map[string]any{"home": "person", "mode": "direct", "box": "none", "name": "Writer",
				"harness": "claude", "access": "openrouter", "model": "claude-x", "key_env": "AB_TEST_OR_KEY"}))
			var ag struct{ ID string }
			if code/100 != 2 || json.Unmarshal(raw, &ag) != nil {
				t.Fatalf("the agent: %d %s", code, raw)
			}
			code, st := x.startTurnX(map[string]any{"agent": ag.ID, "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "write it"})
			if code/100 != 2 || st.Turn == "" {
				t.Fatalf("start: %d %+v", code, st)
			}
			waitFor(t, "the turn to end", func() bool { return hasKind(x.recordKinds(st.Session), "run.ended") })
			if relayed.Load() == 0 {
				t.Fatal("no call went through the relay, so this shows nothing")
			}
			code, b := x.get("/api/v0/sessions/" + st.Session + "/events")
			calls, _ := fileCallsX(t, code, b)
			if len(calls) != 2 || calls[0].Tool != "Write" || calls[1].Tool != "Bash" {
				t.Errorf("tool.requested on control: %+v, want Write then Bash, each once", calls)
			}
		})
	}
}
