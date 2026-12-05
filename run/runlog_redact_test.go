package run

import (
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/logfile"
	"github.com/staysup/agentbus/redact"
)

// r2#3: a run's log is a file, so a credential this process handled is
// hidden in it, in the child's output and in its arguments (a harness's
// settings argument can carry the turn's stand-in). Made up.
func TestRunLogHidesKnown(t *testing.T) {
	const key = "FAKErunLog0123456789abcdef"
	redact.Known.Remember(key)
	var got string
	e := &Engine{cfg: Config{RunLog: func(_ string, b []byte) { got += string(b) }}}
	out := &logfile.Tail{Max: 1 << 10}
	out.Write([]byte("Error: Incorrect API key provided: " + key + "\n"))
	e.keepOutput(turn{harness: "claude", session: "s1"}, []string{"--settings", `{"env":{"ANTHROPIC_AUTH_TOKEN":"` + key + `"}}`}, 1, time.Now(), out)
	if got == "" || strings.Contains(got, "FAKErunLog") {
		t.Fatalf("the run log holds the key:\n%s", got)
	}
}

// r3#11: a run log whose start was cut drops the first word, which may be the
// end of a key the cut split: no part of the key is written.
func TestRunLogCutKeepsNoPartOfAKey(t *testing.T) {
	const key = "FAKErunLogCut0123456789abcdef"
	redact.Known.Remember(key)
	var got string
	e := &Engine{cfg: Config{RunLog: func(_ string, b []byte) { got += string(b) }}}
	out := &logfile.Tail{Max: RunOutputMax}
	out.Write([]byte(key + strings.Repeat("x", RunOutputMax-len(key)+8)))
	e.keepOutput(turn{harness: "claude", session: "s1"}, nil, 1, time.Now(), out)
	if strings.Contains(got, "6789abcdef") || strings.Contains(got, "FAKErunLog") {
		t.Fatalf("the run log holds part of the key:\n%.200s", got)
	}
}
