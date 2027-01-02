package run

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"
)

// The rules come from the top down, each under its key's id, then the role. Over
// 64 KiB the turn does not start, and no text is cut.
func TestToldText(t *testing.T) {
	rules := []Rules{{"key_a", "first\n"}, {"key_e", " "}, {"key_b", "second"}}
	want := "Rules from the key key_a, which is above yours:\n\nfirst\n\nRules from the key key_b, which is above yours:\n\nsecond\n\n" +
		`You are the AgentBus agent "B". What you are for: role`
	if got := toldText(rules, "B", "role"); got != want {
		t.Errorf("told %q, want %q", got, want)
	}
	room := MaxTold - len(toldText([]Rules{{"key_a", "x"}}, "B", "role")) + 1
	if why := ToldTooMuch([]Rules{{"key_a", strings.Repeat("x", room)}}, "B", "role"); why != "" {
		t.Errorf("64 KiB: %s", why)
	}
	if why := ToldTooMuch([]Rules{{"key_a", strings.Repeat("x", room+1)}}, "B", "role"); !strings.Contains(why, "65537") || !strings.Contains(why, "65536") {
		t.Errorf("a byte more: %q", why)
	}
}

// A message no machine can hand to a program ends the turn saying it is the size.
func TestAMessageTooLongSaysSo(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0", strings.Repeat("x", 4<<20))
	code, msg, _ := (&runs{}).start(cmd, cmd.Start, "s", "t", nil, nil)
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(msg, "longer than this machine can hand to the tool") {
		t.Errorf("%d %q", code, msg)
	}
}
