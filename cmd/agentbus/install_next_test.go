package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #145: the install's last lines name the exact next command, up -open,
// which opens the cockpit signed in; never a bare up, which only prints the
// one-use link. #165: by the path of the binary just installed, never a bare
// agentbus, which may be another one earlier on PATH, or none.
func TestInstallSaysUpOpenNext(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	sh := string(b)
	for _, want := range []string{`say "Next: $profiled up -open"`, `say "Next: '$quoted_bin' up -open"`} {
		if !strings.Contains(sh, want) {
			t.Errorf("install.sh does not end with %s", want)
		}
	}
	if strings.Contains(sh, `up"`+"\n") {
		t.Error("install.sh still says a bare up as the next step")
	}
	if strings.Contains(sh, `"Next: agentbus `) {
		t.Error("install.sh still says a bare agentbus as the next step")
	}
}
