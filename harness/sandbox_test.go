package harness

import (
	"slices"
	"strings"
	"testing"
)

// With its limits off (Turn.NoLimits, with an edit folder) a harness's own
// sandbox and its own permission checks are off: nobody is there to answer a
// check. With them on both stay as the harness has them.
func TestOwnChecksOffOnlyWithLimitsOff(t *testing.T) {
	off := map[string][]string{
		"claude": {"bypassPermissions", `{"sandbox":{"enabled":false}}`},
		"codex":  {"danger-full-access"},
		"agy":    {"--dangerously-skip-permissions"},
	}
	for name, words := range off {
		h, _ := Get(name)
		for _, noLimits := range []bool{true, false} {
			a := h.Args(Turn{NoLimits: noLimits, Writes: Writes{Edit: []string{"/f"}}, Prompt: "p"})
			for _, w := range words {
				if slices.Contains(a, w) != noLimits {
					t.Errorf("%s, limits off %v: %q in %q", name, noLimits, w, a)
				}
			}
			if name == "agy" {
				if slices.Contains(a, "--sandbox") {
					t.Errorf("agy's own sandbox is asked for: %q", a)
				}
				if free, _, _ := agySettingsOf(t, a); free != noLimits {
					t.Errorf("agy, limits off %v: allowNonWorkspaceAccess %v", noLimits, free)
				}
			}
		}
	}
}

// A turn of a new agent (Turn.NoLimits) has its harness's own limits off,
// with no rule of its folder: the folder is no limit. Claude Code still saves
// its session, which the next turn resumes. With no edit folder it keeps them
// all: codex stays read-only.
func TestOwnLimitsOffWithNoWall(t *testing.T) {
	edit := Writes{Edit: []string{"/f"}}
	for _, h := range All() {
		got := strings.Join(h.Args(Turn{NoLimits: true, Writes: edit, Prompt: "p"}), "\x00")
		if strings.Contains(got, "Edit(//f/**)") || strings.Contains(got, "_file(/f)") || strings.Contains(got, "--no-session-persistence") {
			t.Errorf("%s: %q, want no rule of its folder and its session saved", h.Info().Name, got)
		}
		if got, want := h.Args(Turn{NoLimits: true, Prompt: "p"}), h.Args(Turn{Prompt: "p"}); !slices.Equal(got, want) {
			t.Errorf("%s, no edit folder: %q, want its limits kept: %q", h.Info().Name, got, want)
		}
		if why := h.Refuse(Turn{NoLimits: true, Prompt: "p"}); why != "" {
			t.Errorf("%s, no edit folder: refused: %s", h.Info().Name, why)
		}
	}
	free := Turn{NoLimits: true, Writes: edit, Tools: "http://127.0.0.1:9"}
	b, _ := opencodePermission(free).MarshalJSON()
	if string(b) != `{"*":"allow","task":"deny"}` || (opencode{}).WantsToolNames(free) {
		t.Errorf("opencode: %s, asks for the tools' names %v", b, (opencode{}).WantsToolNames(free))
	}
	if held := (Turn{NoLimits: true, Tools: "http://127.0.0.1:9"}); !(opencode{}).WantsToolNames(held) {
		t.Error("opencode, no edit folder: does not ask for the tools' names it must allow one by one")
	}
}

// A turn with no edit folder keeps the harness's own denies of its edit
// tools, and no harness refuses a turn, with an edit folder or none.
func TestNoEditFolder(t *testing.T) {
	turn := Turn{Prompt: "p"}
	a := claude{}.Args(turn)
	i := slices.Index(a, "--disallowedTools")
	if i < 0 {
		t.Fatal("no --disallowedTools")
	}
	denied := strings.Split(a[i+1], ",")
	for _, tool := range claudeEditTools {
		if !slices.Contains(denied, tool) {
			t.Errorf("claude's %s is not denied: %q", tool, denied)
		}
	}
	if _, _, deny := agySettingsOf(t, agy{}.Args(turn)); !slices.Contains(deny, "write_file(*)") {
		t.Errorf("agy denies %q, want write_file(*)", deny)
	}
	for _, h := range All() {
		for _, w := range []Writes{{}, {Edit: []string{"/f"}}} {
			if why := h.Refuse(Turn{Writes: w, Prompt: "p"}); why != "" {
				t.Errorf("%s, edit %v: refused: %s", h.Info().Name, w.Edit, why)
			}
		}
	}
}
