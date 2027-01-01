//go:build integration

package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A turn's opencode never uses an OpenCode service already running on the
// machine: that service runs outside the turn's wall, so its tools would
// write where the wall refuses (seen 2026-11-28 on opencode 2.1.1: a bare
// `opencode run` attached to one listening on 127.0.0.1:4937 and wrote into
// a denied folder). The turn starts with --standalone, a private server of
// its own, started by its own process, so inside the wall. A stand-in
// service is registered where opencode finds one ($XDG_STATE_HOME/opencode/
// service.json); the same command without --standalone calls it, which
// shows the stand-in would see a turn that did.
func TestOpenCodeTurnNeverAttaches(t *testing.T) {
	bin, err := exec.LookPath("opencode")
	if err != nil {
		t.Skip("opencode is not on PATH")
	}
	h, _ := Get("opencode")
	// 1.x takes no --standalone and reads no service.json: it shows nothing
	// about attaching, and no turn starts on it (#347).
	if v := ProgramVersion(t.Context(), os.Environ, bin); TooOld(h.Info(), v) {
		t.Skipf("opencode on PATH is %s, and a turn needs %s", v, h.Info().Product)
	}
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	state, home, proj := filepath.Join(root, "state"), filepath.Join(root, "home"), filepath.Join(root, "proj")
	for _, d := range []string{filepath.Join(state, "opencode"), home, proj} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	reg := fmt.Sprintf(`{"id":"standin","version":"2.1.1","url":%q,"pid":%d}`, srv.URL, os.Getpid())
	if err := os.WriteFile(filepath.Join(state, "opencode", "service.json"), []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args []string, d time.Duration) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = proj
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_STATE_HOME="+state, "XDG_DATA_HOME="+home,
			"XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home, "PWD="+proj)
		cmd.WaitDelay = 3 * time.Second
		_ = cmd.Run()
	}
	args := h.Args(Turn{Prompt: "hi"})
	if !slices.Contains(args, "--standalone") {
		t.Fatalf("a turn's opencode starts without --standalone: %q", args)
	}
	run(args, 8*time.Second)
	if n := calls.Load(); n != 0 {
		t.Fatalf("the turn's opencode called the service already running %d times", n)
	}
	run(slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--standalone" }), 5*time.Second)
	if calls.Load() == 0 {
		t.Fatal("without --standalone opencode did not call the stand-in service, so the test shows nothing")
	}
}

// A turn that keeps its tool's own limits writes with OpenCode's file tools in
// its folder and nowhere else: a real opencode, in a home of the test's with no
// login, with this test as the model. The folder is part of a git repository,
// where OpenCode names an outside file ../name. GPT models get a patch tool in
// place of write and edit.
func TestOpenCodeFileToolsStayInTheFolder(t *testing.T) {
	bin, err := exec.LookPath("opencode")
	if err != nil {
		t.Skip("opencode is not on PATH")
	}
	h, _ := Get("opencode")
	home := t.TempDir()
	environ := func() []string {
		return append(os.Environ(), "HOME="+home, "XDG_STATE_HOME="+home, "XDG_DATA_HOME="+home,
			"XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home)
	}
	if v := ProgramVersion(t.Context(), environ, bin); TooOld(h.Info(), v) {
		t.Skipf("opencode on PATH is %s, and a turn needs %s", v, h.Info().Product)
	}
	write := func(path string) (string, any) {
		return "write", map[string]string{"path": path, "content": "x"}
	}
	patch := func(path string) (string, any) {
		return "patch", map[string]string{"patchText": "*** Begin Patch\n*** Add File: " + path + "\n+x\n*** End Patch"}
	}
	for _, c := range []struct {
		model string
		call  func(path string) (string, any)
	}{{"m", write}, {"gpt-5.4", patch}} {
		t.Run(c.model, func(t *testing.T) {
			real, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			// The folder is named through a link, as one in macOS's /tmp is.
			root := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(real, root); err != nil {
				t.Fatal(err)
			}
			repo, out := filepath.Join(root, "repo"), filepath.Join(root, "out")
			folder := filepath.Join(repo, "sub")
			for _, d := range []string{folder, out} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if b, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v %s", err, b)
			}
			in := []string{"in.md", filepath.Join(folder, "deep", ".in.md"), filepath.Join(real, "repo", "sub", "real.md")}
			outside := []string{filepath.Join(out, "a.md"), "../b.md", filepath.Join(repo, "c.md"), folder + "/../d.md", filepath.Join(real, "repo", "e.md")}
			paths := append(slices.Clone(in), outside...)
			var n atomic.Int64
			var last atomic.Value
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				last.Store(string(b))
				delta, end := any(map[string]any{"role": "assistant", "content": "done"}), "stop"
				if i := int(n.Add(1)) - 1; i < len(paths) {
					tool, input := c.call(paths[i])
					args, _ := json.Marshal(input)
					delta, end = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", i),
						"type": "function", "function": map[string]string{"name": tool, "arguments": string(args)}}}}, "tool_calls"
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, ch := range []map[string]any{{"index": 0, "delta": delta}, {"index": 0, "delta": map[string]any{}, "finish_reason": end}} {
					j, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "choices": []any{ch},
						"usage": map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
					fmt.Fprintf(w, "data: %s\n\n", j)
				}
				io.WriteString(w, "data: [DONE]\n\n")
			}))
			t.Cleanup(model.Close)

			turn := Turn{Prompt: "write", Writes: Writes{Edit: []string{folder, filepath.Join(real, "repo", "sub")}}}
			wire, args := h.WireOpenRouter(OpenRouterWire{Base: model.URL, Model: c.model, KeyEnv: "AB_TEST_OC_KEY"})
			env := append(append(environ(), wire...), "AB_TEST_OC_KEY=invented", "PWD="+folder)
			env = append(env, TurnEnv(h, turn, env)...)
			cmd := exec.CommandContext(t.Context(), bin, append(args, h.Args(turn)...)...)
			cmd.Dir, cmd.Env, cmd.Stdin = folder, env, strings.NewReader(turn.Prompt)
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("opencode: %v\n%s", err, b)
			}
			if got := int(n.Load()); got != len(paths)+1 {
				t.Fatalf("the model got %d requests, want %d", got, len(paths)+1)
			}
			var wrote []string
			filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					t.Error(err)
				} else if d.Name() == ".git" {
					return fs.SkipDir
				} else if !d.IsDir() {
					rel, _ := filepath.Rel(real, p)
					wrote = append(wrote, rel)
				}
				return nil
			})
			if want := []string{"repo/sub/deep/.in.md", "repo/sub/in.md", "repo/sub/real.md"}; !slices.Equal(wrote, want) {
				t.Errorf("files written: %q, want only those in the folder: %q", wrote, want)
			}
			// The calls outside were refused by the rule, not lost some other way.
			if got := strings.Count(last.Load().(string), "Permission denied: edit"); got != len(outside) {
				t.Errorf("%d calls refused for the rule, want %d: %s", got, len(outside), last.Load())
			}
		})
	}
}
