package run

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A first turn whose home is already there, but which ownHome refused on a
// passing error reading its record, does not start, and the home stays:
// Mkdir finds it there, so this turn made nothing, and its failed start
// removes nothing (Agy's review, 12-22, P3: made was set before Mkdir, and
// the failed start's defer removed the home with its conversation).
func TestFailedStartKeepsAHomeAlreadyThere(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder of mode 000")
	}
	// A compute runner, which makes a home for a first turn on a key.
	e, _, homes := homeEngine(t, false)
	const sess = "s_0123456789abcdef"
	conv := filepath.Join(homes, sess, ".gemini", "conversations", "c1.json")
	if err := os.MkdirAll(filepath.Dir(conv), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conv, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	made := e.cfg.HomesMade
	if err := os.MkdirAll(made, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(made, sess), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The record cannot be read for now: ownHome says no, and keeps it.
	if err := os.Chmod(made, 0); err != nil {
		t.Fatal(err)
	}
	_, err := e.Start(Request{Harness: "agy", NewSession: sess, Folder: realTemp(t), Prompt: "hi"})
	if err := os.Chmod(made, 0o700); err != nil {
		t.Fatal(err)
	}
	var rf *Refusal
	if !errors.As(err, &rf) {
		t.Fatalf("the turn: %v, want refused before it ran", err)
	}
	if _, err := os.Stat(conv); err != nil {
		t.Errorf("the conversation in the home already there: %v, want it kept", err)
	}
}
