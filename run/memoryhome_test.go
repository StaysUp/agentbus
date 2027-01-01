package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
)

// A home made anew, after the person moved the earlier one away, is given the
// agent's memory files: the record of what was given belongs to one home. The
// earlier home stays as it was.
func TestAHomeMadeAnewGetsItsMemory(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	homes := AgentHomes{Dir: filepath.Join(d, "agents"), Made: filepath.Join(d, "made")}
	agent := ids.AgentID("a_0123456789abcdef")
	give := func() (string, []string) {
		t.Helper()
		dir, why := homes.Make(agent)
		if why != "" {
			t.Fatal(why)
		}
		w, err := homefiles.WriteTexts(dir, ".claude", homes.memoryRecord(agent), map[string]string{"a.md": "text"})
		if err != nil {
			t.Fatal(err)
		}
		return dir, w
	}
	dir, w := give()
	if len(w) != 1 {
		t.Fatalf("a first home got %v", w)
	}
	if _, w := give(); len(w) != 0 {
		t.Fatalf("the same home got %v again", w)
	}
	old := filepath.Join(d, "moved")
	if err := os.Rename(dir, old); err != nil {
		t.Fatal(err)
	}
	if _, w := give(); len(w) != 1 {
		t.Errorf("a home made anew got %v, want a.md", w)
	}
	for _, h := range []string{dir, old} {
		if b, err := os.ReadFile(filepath.Join(h, ".claude", "a.md")); err != nil || string(b) != "text" {
			t.Errorf("%s: %q %v", h, b, err)
		}
	}
}
