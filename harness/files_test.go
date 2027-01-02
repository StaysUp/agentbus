package harness

import "testing"

// Each tool takes its instruction file, its skills' files and .md files. A
// login, a setting and a file of another tool's skills are no agent's to give.
func TestTakesFile(t *testing.T) {
	for name, want := range map[string]struct{ instructions, skills string }{
		"claude":   {"CLAUDE.md", "skills"},
		"codex":    {"AGENTS.md", "skills"},
		"agy":      {"GEMINI.md", "config/skills"},
		"opencode": {"AGENTS.md", "skills"},
	} {
		h, ok := Get(name)
		if !ok {
			t.Fatal(name)
		}
		i := h.Info()
		for _, p := range []string{want.instructions, want.skills + "/review/SKILL.md", want.skills + "/review/scripts/run.sh", want.skills + "/review/logo.png", "memory/notes.md"} {
			if !i.TakesFile(p) {
				t.Errorf("%s: %s refused", name, p)
			}
		}
		for _, p := range []string{"settings.json", "auth.json", "config.toml", "oauth_creds.json", "opencode.json", want.skills, want.skills + "/", want.skills + "/run.sh",
			want.skills + "//run.sh", want.skills + "/review/", "Skills/review/run.sh", "plugins/x/run.sh", want.skills + "x/review/run.sh", "config/mcp_config.json"} {
			if i.TakesFile(p) {
				t.Errorf("%s: %s taken", name, p)
			}
		}
	}
	// Every harness that runs an agent says both; a command line takes none.
	for _, h := range All() {
		i := h.Info()
		if (i.Instructions == "" || i.Skills == "") != i.NoModel {
			t.Errorf("%s: instructions %q, skills %q", i.Name, i.Instructions, i.Skills)
		}
		if i.NoModel && i.TakesFile("CLAUDE.md") {
			t.Errorf("%s takes a file", i.Name)
		}
	}
}
