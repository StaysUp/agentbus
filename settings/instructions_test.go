package settings

import (
	"path/filepath"
	"strings"
	"testing"
)

// storeInstructions puts body as the instructions' row, as an older release
// would have left it.
func storeInstructions(t *testing.T, d *DB, body map[string]string) {
	t.Helper()
	tx, err := d.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := putSetting(tx, SettingInstructions, body, fixedNow()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// A store holding a default an older release wrote reads as today's default:
// those texts told a Direct turn it worked in a copy. A person's own text is
// kept as it is.
func TestPastDefaultInstructionsReadAsDefault(t *testing.T) {
	if len(pastDefaults) == 0 || pastDefaults[0] == DefaultInstructions {
		t.Fatal("the last default is not listed as a past one")
	}
	d := openTestDB(t, t.TempDir())
	for _, past := range pastDefaults {
		storeInstructions(t, d, map[string]string{"text": past})
		if text, _, err := d.Instructions(); err != nil || text != DefaultInstructions {
			t.Errorf("stored %.40q: read %q %v", past, text, err)
		}
	}
	// Set to a past default, the store keeps no text: the default it is.
	storeInstructions(t, d, map[string]string{"text": "Be brief.\n"})
	_, v, _ := d.Instructions()
	if _, err := d.SetInstructions(pastDefaults[0], v); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, d, SettingInstructions); got != "{}" {
		t.Errorf("after a past default: %s", got)
	}
	// A person's edit of the old default is theirs: kept, word for word.
	own := strings.Replace(pastDefaults[0], "{tools}", "Be brief.\n{tools}", 1)
	storeInstructions(t, d, map[string]string{"text": own})
	if text, _, _ := d.Instructions(); text != own {
		t.Errorf("an edited default: %q", text)
	}

	dir := t.TempDir()
	write(t, filepath.Join(dir, InstructionsFile), pastDefaults[0])
	if text, _, err := NewFiles(dir).Instructions(); err != nil || text != DefaultInstructions {
		t.Errorf("instructions.md with a past default: %q %v", text, err)
	}
}

// The upgrade from files imports an instructions.md holding a past default as
// the default: no text stored, and the change names no key.
func TestUpgradeImportsPastDefaultInstructions(t *testing.T) {
	dir := home(t)
	write(t, filepath.Join(dir, InstructionsFile), pastDefaults[0])
	d, _, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if text, _, _ := d.Instructions(); text != DefaultInstructions {
		t.Fatalf("instructions %q", text)
	}
	if got := stored(t, d, SettingInstructions); got != "{}" {
		t.Errorf("stored %s", got)
	}
	cs, _, _ := d.Changes()
	for _, c := range cs {
		if c.File == InstructionsFile && len(c.Keys) != 0 {
			t.Errorf("change %+v", c)
		}
	}
}

// The version a save returns is the one the next save checks against. A past
// default saved reads as today's default, so the save's version is the
// default's: a client that sends it back can save its next edit, and the
// edit is never refused as stale when nothing changed in between.
func TestPastDefaultInstructionsVersionMatchesNextSave(t *testing.T) {
	d := openTestDB(t, t.TempDir())
	own := "Be brief.\n{tools}\n"

	// Stored by an older release, read, then edited with the read version.
	storeInstructions(t, d, map[string]string{"text": pastDefaults[0]})
	_, readV, _ := d.Instructions()
	if _, err := d.SetInstructions(own, readV); err != nil {
		t.Fatalf("edit with the read version: %v", err)
	}

	// Saved by a client, then edited with the version the save returned.
	_, v, _ := d.Instructions()
	saved, err := d.SetInstructions(pastDefaults[0], v)
	if err != nil {
		t.Fatal(err)
	}
	if _, readV, _ := d.Instructions(); saved != readV {
		t.Errorf("the save returned %s, a read returns %s", saved, readV)
	}
	if _, err := d.SetInstructions(own, saved); err != nil {
		t.Fatalf("edit with the save's version: %v", err)
	}
	if text, _, _ := d.Instructions(); text != own {
		t.Errorf("after the edit: %q", text)
	}

	// instructions.md: the version is the file's bytes, on a read and a save.
	f := NewFiles(t.TempDir())
	saved, err = f.SetInstructions(pastDefaults[0], Any)
	if err != nil {
		t.Fatal(err)
	}
	if _, readV, _ := f.Instructions(); saved != readV {
		t.Errorf("file: the save returned %s, a read returns %s", saved, readV)
	}
	if _, err := f.SetInstructions(own, saved); err != nil {
		t.Fatalf("file: edit with the save's version: %v", err)
	}
}

// The tool server's instructions describe the tools only. The turn's mode,
// its folder and whether it may apply are the turn context's to say, once.
func TestToolServerInstructionsNameNoMode(t *testing.T) {
	got := strings.ToLower(ToolServerInstructions())
	for _, word := range []string{"mode", "direct", "copy", "sandbox", "folder", "apply", "applies"} {
		if strings.Contains(got, word) {
			t.Errorf("names %q: %s", word, got)
		}
	}
	if !strings.Contains(got, "call_api get /docs/llms.txt") {
		t.Errorf("does not point to the guide: %s", got)
	}
}

// Each mode has its line, and the default text has a place for it.
func TestModeText(t *testing.T) {
	if !strings.Contains(DefaultInstructions, "{mode}") || !strings.Contains(DefaultInstructions, "{tools}") {
		t.Fatalf("default: %q", DefaultInstructions)
	}
	for _, m := range []string{ModeDirect, ModeCopy, ModeSandbox} {
		if got := ModeText(m); got == "" || strings.Contains(got, "\n") {
			t.Errorf("%s: %q", m, got)
		}
	}
}
