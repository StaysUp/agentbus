//go:build integration

package run

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/redact"
)

// r2#2, the runner's part: a key in a command's environment is known before
// the command starts, so what it prints is hidden where it is written or
// sent. Made up.
func TestCommandEnvKeysAreKnown(t *testing.T) {
	const key = "FAKEcommandEnv0123456789abcdef"
	t.Setenv("FAKE_SERVICE_API_KEY", key)
	end := RunCommand(t.Context(), Command{Line: "true", Dir: t.TempDir(), Grace: time.Second, OutputMax: 100}, nil)
	if !end.Started {
		t.Fatal("not started")
	}
	if got := redact.Known.Hide("printed " + key); got != "printed [hidden]" {
		t.Fatalf("not known: %q", got)
	}
}
