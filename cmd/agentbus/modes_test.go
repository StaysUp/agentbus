package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each mode takes its own flags, and a line it does not take exits 2 with
// the reason.
func TestModeFlags(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := func(k string) string {
		switch k {
		case "AGENTBUS_HOME":
			return home
		case runnerHomeEnv:
			return home + "-runner"
		}
		return ""
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"down"}, "usage:"},
		{[]string{"runner"}, "-server must be the server's URL"},
		{[]string{"runner", "-server", "ftp://x"}, "-server must be the server's URL"},
		{[]string{"runner", "-server", "http://127.0.0.1:1", "-gateway", "other"}, "-gateway server is the only value"},
		{[]string{"runner", "-server", "http://127.0.0.1:1", "-gateway", "local"}, "-gateway local was removed in 0.5.10"},
		{[]string{"runner", "-server", "http://127.0.0.1:1", "-max-runs", "2"}, "not defined: -max-runs"},
		{[]string{"server", "-max-runs", "2"}, "not defined: -max-runs"},
	} {
		var b bytes.Buffer
		if code := run(c.args, env, &b, &b); code != 2 || !strings.Contains(b.String(), c.want) {
			t.Errorf("%v: exit %d, %q; want 2 and %q", c.args, code, b.String(), c.want)
		}
	}
	// A runner that never joined says to run agentbus join, and starts
	// nothing. -enroll-token-file, the old way to join, is refused by name.
	var b bytes.Buffer
	if code := run([]string{"runner", "-server", "http://127.0.0.1:1"}, env, &b, &b); code != 1 ||
		!strings.Contains(b.String(), "run agentbus join") {
		t.Errorf("not signed in: exit %d, %q", code, b.String())
	}
	b.Reset()
	os.WriteFile(filepath.Join(home, "enroll_token"), []byte("abe_x\n"), 0o600)
	if code := run([]string{"runner", "-server", "http://127.0.0.1:1", "-enroll-token-file", filepath.Join(home, "enroll_token")}, env, &b, &b); code != 2 ||
		!strings.Contains(b.String(), "-enroll-token-file was removed") {
		t.Errorf("-enroll-token-file: exit %d, %q", code, b.String())
	}
	b.Reset()
	if code := run([]string{"runner", "-server", "http://127.0.0.1:1"}, env, &b, &b); code != 1 || !strings.Contains(b.String(), "run agentbus join") {
		t.Errorf("an enroll_token in the data folder was used: exit %d, %q", code, b.String())
	}
	if _, err := os.Stat(filepath.Join(home, "events.db")); err == nil {
		t.Error("a runner that could not start opened a store")
	}
}

// An unrecognised command is an error, not a request for usage. Name it
// before the usage, and quote control characters rather than printing them.
func TestUnknownCommand(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "unused")
	for _, h := range []string{home, "relative"} {
		// Nothing about an unknown command needs the data folder, even
		// when AGENTBUS_HOME is not a path a service would accept.
		env := func(k string) string {
			if k == "AGENTBUS_HOME" {
				return h
			}
			return ""
		}
		for _, c := range []struct {
			command string
			want    string
		}{
			{"doctor", `agentbus: unknown command "doctor"`},
			{"satrt", `agentbus: unknown command "satrt"`},
			{"bad\ncommand", `agentbus: unknown command "bad\ncommand"`},
		} {
			var out, errb bytes.Buffer
			if code := run([]string{c.command}, env, &out, &errb); code != 2 || out.Len() != 0 || errb.String() != c.want+"\n"+usage+"\n" {
				t.Errorf("AGENTBUS_HOME=%q, %q: exit %d, stdout %q, stderr %q; want 2, empty stdout and %q before usage", h, c.command, code, out.String(), errb.String(), c.want)
			}
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("unknown command touched the data folder: %v", err)
	}
}

// The usage text lists the commands a person runs, and nothing for agents:
// no agentbus api (retired in 0.6.12) and no agentbus connect.
func TestUsageGroups(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if code := run(nil, os.Getenv, &b, &b); code != 2 || b.String() != usage+"\n" {
		t.Fatalf("exit %d, %q", code, b.String())
	}
	if strings.Contains(usage, "agentbus api") || strings.Contains(usage, "For agents") {
		t.Fatalf("usage names agentbus api: %q", usage)
	}
	if strings.Contains(usage, "connect") {
		t.Fatalf("usage names connect: %q", usage)
	}
}

// agentbus connect is removed: one line pointing to the cockpit's Connect,
// exit 2, and nothing made in the data folder.
func TestConnectRemoved(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	env := func(k string) string {
		if k == "AGENTBUS_HOME" {
			return home
		}
		return ""
	}
	for _, args := range [][]string{{"connect"}, {"connect", "claude"}, {"connect", "codex", "-x"}} {
		var out, errb bytes.Buffer
		if code := run(args, env, &out, &errb); code != 2 || out.Len() != 0 ||
			errb.String() != "agentbus connect was removed in 0.5: log in to the tool on the machine that runs it (claude auth login, codex login, or run agy), or give the agent an API key: set the secret model/<name> with PUT /api/v0/secrets/model/<name>.\n" {
			t.Errorf("%v: exit %d, %q %q", args, code, out.String(), errb.String())
		}
	}
	if _, err := os.Stat(home); err == nil {
		t.Error("agentbus connect made the data folder")
	}
}

// The -gateway local refusal and agentbus connect say how a plan turn gets
// its login since 0.6.11, in the same words, and neither names the removed
// Connect step or agentbus connect as a way to do it.
func TestRemovedCommandsSayLogIn(t *testing.T) {
	t.Parallel()
	for name, msg := range map[string]string{"gatewayLocalRemoved": gatewayLocalRemoved, "connectRemoved": connectRemoved} {
		if !strings.Contains(msg, logIn) || strings.Contains(msg, "Connect step") {
			t.Errorf("%s: %q", name, msg)
		}
	}
	if strings.Contains(gatewayLocalRemoved, "agentbus connect") {
		t.Errorf("gatewayLocalRemoved still names the removed agentbus connect: %q", gatewayLocalRemoved)
	}
}

// agentbus api is retired (0.6.12): an agent calls the API through its
// call_api tool. One line saying so, exit 2, and no call goes anywhere, with
// or without the variables a turn had before.
func TestAPICommandRetired(t *testing.T) {
	t.Parallel()
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	env := func(k string) string {
		return map[string]string{"AGENTBUS_URL": srv.URL, "AGENTBUS_TOKEN": "abt_test"}[k]
	}
	for _, args := range [][]string{{"api", "GET", "/api/v0/turns"}, {"api"}} {
		var out, errb bytes.Buffer
		if code := run(args, env, &out, &errb); code != 2 || out.Len() != 0 || errb.String() != apiRetired+"\n" || called {
			t.Fatalf("%v: exit %d, %q %q, called %v", args, code, out.String(), errb.String(), called)
		}
	}
	if !strings.Contains(apiRetired, "call_api") {
		t.Errorf("the retirement does not name call_api: %q", apiRetired)
	}
}
