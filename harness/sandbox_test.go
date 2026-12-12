package harness

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The two facts of a walled turn, read apart by every harness: InWall turns
// the harness's own sandbox off (Copy and Sandbox), NoChecks turns its own
// permission checks off (Copy only). A Sandbox turn whose rules forbid
// tool:edit (no edit rule) keeps the harness's own edit refusal; a Copy turn
// has none. Codex keeps edits off only with its own sandbox, which cannot
// start in the wall, so it refuses such a turn rather than run it.
func TestSandboxKeepsTheVendorsChecks(t *testing.T) {
	noEdit := func(copyTurn bool) Turn {
		return Turn{InWall: true, NoChecks: copyTurn, Allow: []string{"git status"}, Prompt: "p"}
	}

	t.Run("claude", func(t *testing.T) {
		for _, copyTurn := range []bool{false, true} {
			a := claude{}.Args(noEdit(copyTurn))
			i := slices.Index(a, "--settings")
			if i < 0 || a[i+1] != `{"sandbox":{"enabled":false}}` {
				t.Errorf("copy %t: its own sandbox is not off in the wall: %q", copyTurn, a)
			}
			if bypass := slices.Contains(a, "bypassPermissions"); bypass != copyTurn {
				t.Errorf("copy %t: bypassPermissions %t: %q", copyTurn, bypass, a)
			}
			edits := strings.Contains(strings.Join(a, " "), "Edit(")
			if edits {
				t.Errorf("copy %t: a turn with no edit rule allows edits: %q", copyTurn, a)
			}
		}
		if (claude{}).Refuse(noEdit(false)) != "" {
			t.Error("claude refuses a Sandbox turn that may not edit: its own checks keep it")
		}
	})

	t.Run("codex", func(t *testing.T) {
		if why := (codex{}).Refuse(noEdit(false)); why != codexWalledNoEdit {
			t.Errorf("a Sandbox codex turn that may not edit: refusal %q, want %q", why, codexWalledNoEdit)
		}
		edit := noEdit(false)
		edit.Writes = Writes{Edit: []string{"/f"}}
		if why := (codex{}).Refuse(edit); why != "" {
			t.Errorf("a Sandbox codex turn that may edit is refused: %q", why)
		}
		copyTurn := noEdit(true)
		copyTurn.Writes = Writes{Edit: []string{"/f"}}
		if why := (codex{}).Refuse(copyTurn); why != "" {
			t.Errorf("a Copy codex turn is refused: %q", why)
		}
		if why := (codex{}).Refuse(Turn{Prompt: "p"}); why != "" {
			t.Errorf("a Direct codex turn that may not edit is refused: %q (its read-only sandbox keeps it)", why)
		}
	})

	t.Run("opencode", func(t *testing.T) {
		for _, copyTurn := range []bool{false, true} {
			b, err := json.Marshal(opencodePermission(noEdit(copyTurn)))
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			if copyTurn {
				if string(b) != `{"*":"allow","task":"deny"}` {
					t.Errorf("a Copy turn's map %s, want every action allowed but its own subagents", b)
				}
				continue
			}
			bash, _ := m["bash"].(map[string]any)
			if _, all := m["*"]; all || m["edit"] != "deny" || bash["*"] != "deny" || bash["git status *"] != "allow" {
				t.Errorf("a Sandbox turn's map %s, want edits denied and only git status allowed", b)
			}
		}
	})

	t.Run("agy", func(t *testing.T) {
		for _, copyTurn := range []bool{false, true} {
			a := agy{}.Args(noEdit(copyTurn))
			if skip := slices.Contains(a, "--dangerously-skip-permissions"); skip != copyTurn {
				t.Errorf("copy %t: --dangerously-skip-permissions %t", copyTurn, skip)
			}
			if slices.Contains(a, "--sandbox") {
				t.Errorf("copy %t: agy's own sandbox is asked for in the wall: %q", copyTurn, a)
			}
			off, _, deny := agySettingsOf(t, a)
			if off != copyTurn {
				t.Errorf("copy %t: allowNonWorkspaceAccess %t", copyTurn, off)
			}
			if !copyTurn && !slices.Contains(deny, "write_file(*)") {
				t.Errorf("a Sandbox agy turn that may not edit denies %q, want write_file(*)", deny)
			}
		}
	})

	t.Run("gemini", func(t *testing.T) {
		for _, copyTurn := range []bool{false, true} {
			a := gemini{}.Args(noEdit(copyTurn))
			i := slices.Index(a, "--approval-mode")
			want := "default"
			if copyTurn {
				want = "yolo"
			}
			if i < 0 || a[i+1] != want {
				t.Errorf("copy %t: approval mode %q, want %s", copyTurn, a, want)
			}
			if slices.Contains(a, "--sandbox") || slices.Contains(a, "-s") {
				t.Errorf("copy %t: the Gemini CLI's own sandbox is asked for in the wall: %q", copyTurn, a)
			}
			if allowed := slices.Contains(a, "--allowed-tools"); allowed == copyTurn {
				t.Errorf("copy %t: --allowed-tools %t: %q", copyTurn, allowed, a)
			}
			if env := (gemini{}).TurnEnv(noEdit(copyTurn), nil); !slices.Contains(env, "GEMINI_SANDBOX=false") {
				t.Errorf("copy %t: its own sandbox is not off in the wall: %q", copyTurn, env)
			}
		}
		if tr := noEdit(false); (gemini{}).Refuse(Turn{OwnHome: true, InWall: tr.InWall, Allow: tr.Allow, Prompt: tr.Prompt}) != "" {
			t.Error("gemini refuses a Sandbox turn that may not edit: its default approval mode keeps it")
		}
	})
}
