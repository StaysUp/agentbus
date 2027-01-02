//go:build integration

package main

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"
)

// A join from a page on another origin is refused by a real up, with no
// Access-Control-Allow-Origin on its reply, and its code still works after. A real
// agentbus join with no code asks nothing of up, and says where one is made.
func TestJoinAcrossProcessesAndNoOtherOrigin(t *testing.T) {
	t.Parallel() // its own up, runner and data folders
	f := newUpFixture(t)
	up1, x := f.up(t, "up1")
	defer up1.stop(t)

	code := joinCodeOf(t, x, "")
	r, _ := http.NewRequest("POST", x.base+"/api/v0/runner/join",
		strings.NewReader(`{"name":"page","protocol":26,"capabilities":{"machine":"con_00000000000000aa"},"join_code":"`+code+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://example.com")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("a join from another origin: %d, allow-origin %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}

	join := func(env ...string) (string, error) {
		cmd := exec.Command(f.bin, "join", x.base, addOnly, "-name", "box")
		cmd.Env = append(append(ownEnv(t).Environ(), runnerHomeEnv+"="+t.TempDir()), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := join(); err == nil || !strings.Contains(out, "on the Machines page, with Add machine") {
		t.Fatalf("join with no code: %v\n%s", err, out)
	}
	if out, err := join(joinCodeEnv + "=" + code); err != nil {
		t.Fatalf("join with the code the page sent: %v\n%s", err, out)
	}
}
