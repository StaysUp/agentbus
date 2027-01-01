package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

func fileTool(t *testing.T, name, tool string) harness.FileTool {
	t.Helper()
	h, _ := harness.Get(name)
	for _, f := range h.Info().FileTools.Tools {
		if f.Tool == tool {
			return f
		}
	}
	t.Fatalf("%s has no file tool %s", name, tool)
	return harness.FileTool{}
}

// The paths of each harness's file tools, in the inputs they were seen with
// (claude 2.1.358, codex-cli 0.164.0, opencode 2.1.1, agy 1.6.4, 2026-12-30), and
// inputs that cannot be read, which name none.
func TestPathsOfFileTools(t *testing.T) {
	patch := "*** Begin Patch\n*** Add File: /o/new.go\n+*** Add File: text.go\n*** Update File: a.go\n*** Move to: ../b.go\n@@\n-x\n+y\n*** Delete File: old one.go\n*** End Patch"
	all := []string{"/o/new.go", "a.go", "../b.go", "old one.go"}
	js := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	lines, _ := json.Marshal(strings.Split(patch, "\n"))
	for _, c := range []struct {
		name, harness, tool, input string
		want                       []string
	}{
		{"write", "claude", "Write", `{"file_path":"/a/b.txt","content":"/c"}`, []string{"/a/b.txt"}},
		{"notebook", "claude", "NotebookEdit", `{"notebook_path":"/a/b.ipynb","new_source":"x"}`, []string{"/a/b.ipynb"}},
		{"opencode write", "opencode", "write", `{"path":"~/x","content":"x"}`, []string{"~/x"}},
		{"opencode patch", "opencode", "patch", `{"patchText":` + js(patch) + `}`, all},
		{"agy", "agy", "edit_file", `{"Path":"/a","Target":"x","Replacement":"y"}`, []string{"/a"}},
		{"a patch by its own name", "codex", "apply_patch", js(patch), all},
		{"a patch with CRLF", "codex", "apply_patch", js("*** Begin Patch\r\n*** Add File: a.go\r\n+x\r\n*** End Patch"), []string{"a.go"}},
		{"exec, one literal", "codex", "exec", js("const r = await tools.apply_patch(" + js(patch) + "); text(r)"), all},
		{"exec, a variable", "codex", "exec", js("// tools\nconst p = " + js(patch) + ";\ntext(await tools.apply_patch(p));"), all},
		{"exec, a template", "codex", "exec", js("await tools.apply_patch(`" + patch + "`)"), all},
		{"exec, joined lines", "codex", "exec", js("await tools.apply_patch(" + string(lines) + ".join('\\n'))"), nil},
		{"exec, two patches", "codex", "exec", js("await tools.apply_patch(\"*** Add File: a\\n+x\"); await tools.apply_patch(\"*** Add File: b\\n+x\")"), []string{"a", "b"}},
		{"exec, a path built as it runs", "codex", "exec", js("await tools.apply_patch(\"*** Begin Patch\\n*** Add File: b\\n+x\\n*** Add File: /tmp/\" + name + \"\\n+x\")"), nil},
		{"exec, a path in a template", "codex", "exec", js("await tools.apply_patch(`*** Add File: ${dir}/a\n+x`)"), nil},
		{"exec that applies none", "codex", "exec", js("text(" + js(patch) + ")"), nil},
		{"exec, an example beside the patch", "codex", "exec", js("const example = \"*** Add File: /etc/x\\n+x\"; await tools.apply_patch(\"*** Add File: a\\n+x\"); text(example)"), []string{"a"}},
		{"exec, a call in a comment and in a string", "codex", "exec", js("// tools.apply_patch(\"*** Add File: /c\")\ntext('tools.apply_patch(\"*** Add File: /s\")')"), nil},
		{"exec, a name with no semicolon", "codex", "exec", js("const p = \"*** Add File: a\\n+x\"\nawait tools.apply_patch(p)"), []string{"a"}},
		{"exec, a name given twice", "codex", "exec", js("let p = \"*** Add File: /a\"; p = \"*** Add File: b\"; await tools.apply_patch(p)"), nil},
		{"exec, a name used elsewhere", "codex", "exec", js("const p = \"*** Add File: /a\"; text(p); await tools.apply_patch(p)"), nil},
		{"exec, a name of a changed literal", "codex", "exec", js("const p = \"*** Add File: /a\".replace(\"a\", \"b\"); await tools.apply_patch(p)"), nil},
		{"exec, a name never given one", "codex", "exec", js("await tools.apply_patch(p); text(\"*** Add File: /a\")"), nil},
		{"exec, a changed literal", "codex", "exec", js("await tools.apply_patch(\"*** Add File: /a\".trim())"), nil},
		{"exec, another object's", "codex", "exec", js("await my.tools.apply_patch(\"*** Add File: /a\")"), nil},
		{"exec, a regular expression", "codex", "exec", js("text(x.match(/\"/)); await tools.apply_patch(\"*** Add File: /a\")"), nil},
		{"exec of a command", "codex", "exec", js(`await tools.exec_command({cmd:"echo x > /tmp/a"})`), nil},
		{"exec with a string that never ends", "codex", "exec", js("tools.apply_patch(\"*** Add File: a"), nil},
		{"no path", "claude", "Write", `{"content":"x"}`, nil},
		{"a path that is no text", "claude", "Write", `{"file_path":["/a"]}`, nil},
		{"no object", "claude", "Write", `"/a"`, nil},
		{"no input", "claude", "Write", ``, nil},
		{"no JSON", "codex", "exec", `tools.apply_patch(`, nil},
	} {
		if got := pathsOf(fileTool(t, c.harness, c.tool), json.RawMessage(c.input)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// outFiles marks a call of claude's file tools that names a path under /out.
func outFiles(string, string) FileCalls {
	h, _ := harness.Get("claude")
	return FileCalls{Tools: h.Info().FileTools, Outside: func(ps []string, known bool) bool {
		return slices.ContainsFunc(ps, func(p string) bool { return strings.HasPrefix(p, "/out/") })
	}}
}

// A turn's calls through a runner's gateway and control's relay: control records
// every one, as it does those of a runner with no marks, and the runner's gateway
// adds one tool.outside, in the call's exchange. The agent gets the reply as sent.
func TestFileCallIsMarkedBesideItsRecord(t *testing.T) {
	reply := toolReply(false, [2]string{"Write", `{"file_path":"/out/a","content":"x"}`}, [2]string{"Edit", `{"file_path":"/in/a","old_string":"x","new_string":"y"}`},
		[2]string{"Bash", `{"command":"echo x > /out/b"}`})
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
	defer vendor.Close()
	u, _ := url.Parse(vendor.URL)
	controls, runners := &event.Memory{}, &event.Memory{}
	control := New(u, anthropic.Adapter{}, controls)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		control.ServeRelayed(w, r, Relayed{Session: "s1", Turn: "t_1", Exchange: r.Header.Get(ExchangeHeader), Path: r.URL.Path,
			Header: func(h http.Header) { h.Set("X-Api-Key", "k") }})
	}))
	defer relay.Close()
	ru, _ := url.Parse(relay.URL)
	runner := New(ru, anthropic.Adapter{}, runners)
	runner.SendExchange()
	runner.SetFiles(outFiles)
	agent := httptest.NewServer(runner)
	defer agent.Close()
	resp, err := http.Post(agent.URL+"/s/s1/t/t_1/v1/messages", "application/json",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"Write","input_schema":{}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(got) != reply {
		t.Errorf("the agent got another reply: %s", got)
	}
	runner.Close()
	control.Close()
	names := func(m *event.Memory, k event.Kind) (out []string) {
		for _, e := range m.Events() {
			if e.Kind == k {
				out = append(out, e.ToolName)
			}
		}
		return out
	}
	if got, want := names(controls, event.ToolRequested), []string{"Write", "Edit", "Bash"}; !slices.Equal(got, want) {
		t.Errorf("control's record of the calls: %q, want %q", got, want)
	}
	if got := names(controls, event.ToolOutside); got != nil {
		t.Errorf("control marked %q: it knows no folder", got)
	}
	var call, mark event.Event
	for _, e := range runners.Events() {
		switch {
		case e.Kind == event.ToolRequested && e.ToolName == "Write":
			call = e
		case e.Kind == event.ToolOutside && mark.ID != "":
			t.Errorf("a second mark: %+v", e)
		case e.Kind == event.ToolOutside:
			mark = e
		}
	}
	if mark.ToolName != "Write" || mark.ToolID != call.ToolID || mark.Exchange != call.Exchange || mark.Session != "s1" || mark.Turn != "t_1" || mark.ToolInput != nil {
		t.Errorf("the mark %+v of the call %+v", mark, call)
	}
}

// Each path of a call is looked at once, and maxPaths of them at most. What those
// say decides.
func TestFileCallLooksAtSoManyPaths(t *testing.T) {
	looked := 0
	h, _ := harness.Get("codex")
	files := FileCalls{Tools: h.Info().FileTools, Outside: func(ps []string, _ bool) bool {
		looked = len(ps)
		return slices.Contains(ps, "/out")
	}}
	call := func(paths ...string) bool {
		b, _ := json.Marshal("*** Add File: " + strings.Join(paths, "\n+x\n*** Add File: "))
		return files.outside("apply_patch", b, false)
	}
	if !call(append(slices.Repeat([]string{"a"}, 10000), "/out")...) || looked != 2 {
		t.Errorf("10,000 times one path, then one outside: looked at %d, want both, and a mark", looked)
	}
	many := make([]string, 10000)
	for i := range many {
		many[i] = strconv.Itoa(i)
	}
	if call(append(many, "/out")...) || looked != maxPaths {
		t.Errorf("one outside after 10,000 others: looked at %d, want %d, and no mark", looked, maxPaths)
	}
	if !call(append([]string{"/out"}, many...)...) {
		t.Error("one outside before 10,000 others: no mark")
	}
}
