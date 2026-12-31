package harness

import (
	"slices"
	"strings"
	"testing"
)

// In AgentBus's wall (Turn.InWall) a harness's own sandbox and its own
// permission checks are off: the wall is the limit, and nobody is there to
// answer a check. Outside it both stay as the harness has them, so a turn with
// no box is not also freed of its harness's own limits. Codex keeps edits off
// only with its own sandbox, which cannot start in the wall, so there it
// refuses a turn that may not edit rather than run it.
func TestOwnChecksOffOnlyInTheWall(t *testing.T) {
	off := map[string][]string{
		"claude": {"bypassPermissions", `{"sandbox":{"enabled":false}}`},
		"codex":  {"danger-full-access"},
		"agy":    {"--dangerously-skip-permissions"},
	}
	for name, words := range off {
		h, _ := Get(name)
		for _, inWall := range []bool{true, false} {
			a := h.Args(Turn{InWall: inWall, Writes: Writes{Edit: []string{"/f"}}, Prompt: "p"})
			for _, w := range words {
				if slices.Contains(a, w) != inWall {
					t.Errorf("%s, in the wall %v: %q in %q", name, inWall, w, a)
				}
			}
			if name == "agy" {
				if slices.Contains(a, "--sandbox") {
					t.Errorf("agy's own sandbox is asked for: %q", a)
				}
				if free, _, _ := agySettingsOf(t, a); free != inWall {
					t.Errorf("agy, in the wall %v: allowNonWorkspaceAccess %v", inWall, free)
				}
			}
		}
	}
}

// A turn with no box of a new agent (Turn.NoLimits) has its harness's own limits
// off as one in the wall has, with no rule of its folder, and nothing else of the wall: Claude Code still
// saves its session, which the next turn resumes. With no edit folder it keeps
// them all: codex stays read-only.
func TestOwnLimitsOffWithNoWall(t *testing.T) {
	edit := Writes{Edit: []string{"/f"}}
	for _, h := range All() {
		wall := h.Args(Turn{InWall: true, Writes: edit, Prompt: "p"})
		wall = slices.DeleteFunc(slices.Clone(wall), func(a string) bool { return a == "--no-session-persistence" })
		// And no rule names the folder: with no wall the folder is no limit.
		for i, a := range wall {
			wall[i] = strings.NewReplacer("Edit(//f/**),", "", "_file(/f)", "_file(*)").Replace(a)
		}
		if got := h.Args(Turn{NoLimits: true, Writes: edit, Prompt: "p"}); !slices.Equal(got, wall) {
			t.Errorf("%s: %q\nin the wall, but for its session: %q", h.Info().Name, got, wall)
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

// A turn with no edit folder keeps the harness's own denies of its edit tools,
// or, for codex in the wall, does not start.
func TestNoEditFolder(t *testing.T) {
	for _, inWall := range []bool{true, false} {
		turn := Turn{InWall: inWall, Prompt: "p"}
		a := claude{}.Args(turn)
		i := slices.Index(a, "--disallowedTools")
		if i < 0 {
			t.Fatal("no --disallowedTools")
		}
		denied := strings.Split(a[i+1], ",")
		for _, tool := range claudeEditTools {
			if !slices.Contains(denied, tool) {
				t.Errorf("in the wall %v: claude's %s is not denied: %q", inWall, tool, denied)
			}
		}
		if _, _, deny := agySettingsOf(t, agy{}.Args(turn)); !slices.Contains(deny, "write_file(*)") {
			t.Errorf("in the wall %v: agy denies %q, want write_file(*)", inWall, deny)
		}
		if why := (codex{}).Refuse(turn); (why == codexWalledNoEdit) != inWall {
			t.Errorf("in the wall %v: codex refuses %q", inWall, why)
		}
	}
	for _, h := range All() {
		for _, inWall := range []bool{true, false} {
			if why := h.Refuse(Turn{InWall: inWall, Writes: Writes{Edit: []string{"/f"}}, Prompt: "p"}); why != "" {
				t.Errorf("%s, in the wall %v: a turn that may edit is refused: %s", h.Info().Name, inWall, why)
			}
		}
	}
}
