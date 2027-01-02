package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// The refusal names its program by a path the person can run, since the folder an
// install puts it in is often not on PATH.
func TestUpgradeProgramIsNamedByItsPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agent$cash")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bin, tool := filepath.Join(dir, "agentbus"), filepath.Join(dir, "upgrade080")
	for _, b := range []string{bin, ""} {
		if got := upgradeProgram("upgrade080", b); got != "upgrade080" {
			t.Errorf("none beside %q: %s, want the bare name", b, got)
		}
	}
	if err := os.WriteFile(tool, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := upgradeProgram("upgrade080", bin); got != "'"+tool+"'" {
		t.Errorf("one beside it: %s, want '%s'", got, tool)
	}
}

// The command names each folder so that a shell passes it on as it is: in double
// quotes, a $ in a folder's name would send the upgrade to another folder.
func TestTheUpgradeCommandNamesItsFolder(t *testing.T) {
	home := filepath.Join(t.TempDir(), "agent$cash it's")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := queue.OpenFile(filepath.Join(home, "events.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE old (x)`)
	if cerr := db.Close(); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
	want := "(upgrade080 '" + strings.ReplaceAll(home, "'", `'\''`) + "')"
	if err := recordsUpgraded(home); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want it to hold %s", err, want)
	}
}
