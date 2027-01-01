//go:build integration

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A turn's tool server file holds its token, so it goes in the runner's
// ToolsFiles (reported privately 2026-12-17), never the shared temp folder. A
// turn on an engine with no ToolsFiles does not start.
func TestToolsFilesGoWhereNoOtherTurnReads(t *testing.T) {
	tmp := realDir(t)
	t.Setenv("TMPDIR", tmp)
	d := t.TempDir()
	e, data := toolsEngine(t, d)
	turn, err := e.Start(Request{Harness: "agy", Folder: realDir(t), Prompt: "hi", Token: testTurnKey, APIURL: testAPIURL})
	if err != nil {
		t.Fatal(err)
	}
	<-turn.Done()
	args, _ := os.ReadFile(filepath.Join(d, "args"))
	dir := ""
	lines := strings.Split(string(args), "\n")
	for i, a := range lines {
		if a == "--add-dir" && i+1 < len(lines) {
			dir = lines[i+1]
		}
	}
	if b, _ := os.ReadFile(filepath.Join(d, "tools")); !strings.Contains(string(b), testTurnKey) {
		t.Fatalf("the agent read no tool server file with its token from %q", dir)
	}
	if want := filepath.Join(data, "tools") + string(filepath.Separator); !strings.HasPrefix(dir, want) {
		t.Errorf("the tool server folder %s is not in %s", dir, want)
	}
	if strings.HasPrefix(dir, tmp) {
		t.Errorf("the tool server folder %s is in the shared temp folder", dir)
	}
	// With no ToolsFiles, an agy turn does not start.
	e2, _ := toolsEngine(t, t.TempDir())
	e2.cfg.ToolsFiles = ""
	if _, err := e2.Start(Request{Harness: "agy", Folder: realDir(t), Prompt: "hi", Token: testTurnKey, APIURL: testAPIURL}); err == nil {
		t.Fatal("an agy turn started with no folder for its tool server file")
	}
}
