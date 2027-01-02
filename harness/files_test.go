package harness

import (
	"slices"
	"strings"
	"testing"
)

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

// No path of an agent's file goes through a file the tool keeps, or is one: a folder
// made there would take the tool's login, its settings or its record away. Each login
// and record comes from the registry, so a new one is held to this too. The registry
// names no settings file, so those are here. A disk may take the letters of a name in
// any case, and one letter for two (APFS: ﬁ for fi, macOS 13.0.1, 2027-01-02).
func TestNoFileOfAToolIsAnAgentsFolder(t *testing.T) {
	settings := map[string][]string{
		"claude":   {"settings.json", "settings.local.json"},
		"codex":    {"config.toml"},
		"opencode": {"opencode.json", "opencode.jsonc"},
		"agy":      {"settings.json", "config/mcp_config.json", "antigravity-cli/settings.json"},
	}
	for _, h := range All() {
		i := h.Info()
		if i.NoModel {
			continue
		}
		var named []string
		if i.HomeLogin != nil {
			named = append(named, i.HomeLogin.Files...)
		}
		named = append(named, i.HomeLinks...)
		kept := slices.Clone(settings[i.Name])
		if len(kept) == 0 {
			t.Errorf("%s: name its settings file here", i.Name)
		}
		for _, f := range named {
			p, ok := strings.CutPrefix(f, i.ConfigDir+"/")
			if !ok {
				t.Errorf("%s: %s is not in its config folder", i.Name, f)
			}
			kept = append(kept, p)
		}
		if i.ModelsCache != "" {
			kept = append(kept, i.ModelsCache)
		}
		for _, f := range kept {
			for _, p := range []string{f, strings.ToUpper(f), strings.ToUpper(f[:1]) + f[1:], strings.ReplaceAll(f, "fi", "ﬁ"), strings.ReplaceAll(f, "s", "ſ")} {
				for _, below := range []string{"", "/a.md", "/b/c.md", "/skills/x/SKILL.md", "/skills/x/run.sh"} {
					if i.TakesFile(p + below) {
						t.Errorf("%s: %s taken", i.Name, p+below)
					}
				}
			}
		}
		// What is no file of the tool's stays the agent's to have.
		for _, p := range []string{i.Skills + "/my.skill/SKILL.md", i.Skills + "/my.skill/ref.v2/auth.json/a.md", i.Skills + "/my.skill/data.json",
			"memory/notes.md", "memory/v1.2.md", "v1.2.md/notes.md", "team-notes/deep/er/a.md", "agents/reviewer.md", "auth/notes.md", "settings/a.md", i.Instructions + "/note.md"} {
			if !i.TakesFile(p) {
				t.Errorf("%s: %s refused", i.Name, p)
			}
		}
	}
}
