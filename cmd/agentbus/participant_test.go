package main

// The participant CLI's tests: every verb against a
// data folder as the service leaves it, in-process, with no wall-clock wait.
// The queue and the record are the real ones: a test here exercises the
// same code the operator's terminal does.

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
)

// participantHome makes a data folder with a record the way the service
// does (its owner row included).
func participantHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return home
}

// participantRun runs the participant command against a fresh data folder.
// getenv answers nothing: the command runs outside a turn.
func participantRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return participantRunAt(t, participantHome(t), args...)
}

// participantRunAt runs the participant command against home.
func participantRunAt(t *testing.T, home string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runParticipant(args, home, func(string) string { return "" }, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// participantID digs the pax_ id out of a command's output.
func participantID(t *testing.T, out string) string {
	t.Helper()
	for _, f := range strings.Fields(out) {
		f = strings.Trim(f, "(),.")
		if strings.HasPrefix(f, "pax_") {
			return f
		}
	}
	t.Fatalf("no participant id in output %q", out)
	return ""
}

// participantCred digs the abx_ credential out of a command's output.
func participantCred(t *testing.T, out string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if f := strings.TrimSpace(line); strings.HasPrefix(f, "abx_") {
			return f
		}
	}
	t.Fatalf("no credential in output %q", out)
	return ""
}

func TestParticipantAddRotateRevoke(t *testing.T) {
	home := participantHome(t)
	code, out, errOut := participantRunAt(t, home, "add", "carrie")
	if code != 0 {
		t.Fatalf("add: code %d: %s", code, errOut)
	}
	id := participantID(t, out)
	cred := participantCred(t, out)
	if !strings.Contains(out, "carrie") {
		t.Errorf("add: output does not name the participant: %q", out)
	}

	code, out, errOut = participantRunAt(t, home, "list")
	if code != 0 {
		t.Fatalf("list: code %d: %s", code, errOut)
	}
	if !strings.Contains(out, id) || !strings.Contains(out, "carrie") {
		t.Errorf("list: the new participant is missing from %q", out)
	}
	if !strings.Contains(out, "never used") {
		t.Errorf("list: a participant never used should say so: %q", out)
	}

	code, out, errOut = participantRunAt(t, home, "rotate", id)
	if code != 0 {
		t.Fatalf("rotate: code %d: %s", code, errOut)
	}
	cred2 := participantCred(t, out)
	if cred2 == cred {
		t.Error("rotate: the new credential is the old one")
	}

	code, out, errOut = participantRunAt(t, home, "revoke", id)
	if code != 0 {
		t.Fatalf("revoke: code %d: %s", code, errOut)
	}
	if !strings.Contains(out, "revoked") {
		t.Errorf("revoke: output does not say revoked: %q", out)
	}

	code, out, _ = participantRunAt(t, home, "list")
	if code != 0 || !strings.Contains(out, "No participants") {
		t.Fatalf("list after revoke: code %d, output %q", code, out)
	}

	code, _, errOut = participantRunAt(t, home, "rotate", id)
	if code != 1 || !strings.Contains(errOut, "no participant "+id) {
		t.Errorf("rotate after revoke: code %d, stderr %q", code, errOut)
	}
}

func TestParticipantScope(t *testing.T) {
	home := participantHome(t)
	_, out, errOut := participantRunAt(t, home, "add", "carrie")
	if errOut != "" {
		t.Fatalf("add: %s", errOut)
	}
	id := participantID(t, out)

	code, _, errOut := participantRunAt(t, home, "allow", id, "--session", "sprint-1")
	if code != 0 {
		t.Fatalf("allow: code %d: %s", code, errOut)
	}
	code, out, _ = participantRunAt(t, home, "list")
	if code != 0 {
		t.Fatalf("list: code %d", code)
	}
	if !strings.Contains(out, `"sprint-1"`) {
		t.Errorf("list: the scope does not hold the session: %q", out)
	}

	code, out, _ = participantRunAt(t, home, "withdraw", id, "--session", "sprint-1")
	if code != 0 {
		t.Fatalf("withdraw: code %d", code)
	}
	code, out, _ = participantRunAt(t, home, "list")
	if strings.Contains(out, "sprint-1") {
		t.Errorf("list after withdraw: the scope still holds the session: %q", out)
	}
}

func TestParticipantRefusals(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no verb", nil, "usage: agentbus participant add"},
		{"unknown verb", []string{"mail"}, "unknown command"},
		{"add without a name", []string{"add"}, "one argument"},
		{"bad name", []string{"add", "bad/name"}, "a name needs"},
		{"allow without a session", []string{"allow", "pax_0000000000000000"}, "-session SESSION is required"},
		{"bad session ref", []string{"allow", "pax_0000000000000000", "--session", "bad/session"}, "a session reference needs"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, _, errOut := participantRun(t, tc.args...)
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Errorf("code %d, stderr %q, want it to contain %q", code, errOut, tc.want)
			}
		})
	}
}

func TestParticipantNoRecord(t *testing.T) {
	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := runParticipant([]string{"list"}, home, func(string) string { return "" }, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "cannot be read") {
		t.Errorf("code %d, stderr %q, want the fixed wording about the record", code, stderr.String())
	}
}

func TestParticipantInTurn(t *testing.T) {
	home := participantHome(t)
	var stdout, stderr bytes.Buffer
	code := runParticipant([]string{"add", "carrie"}, home, func(string) string { return "a turn's token" }, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "not inside a turn") {
		t.Errorf("code %d, stderr %q, want the in-turn refusal", code, stderr.String())
	}
}
