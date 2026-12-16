//go:build integration

package harness

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
