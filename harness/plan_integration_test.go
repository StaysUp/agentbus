//go:build integration

package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The probe keeps only the account key of the status command's output: a
// fake claude whose status names an account reports the key and no value.
func TestProbeReportsTheAccountKeyOnly(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo '2.1.333 (Claude Code)'; exit 0; fi\n" +
		"echo '{\"loggedIn\":true,\"email\":\"someone@example.com\",\"orgId\":\"org-uuid-1\"}'\nexit ${FAKE_EXIT:-0}\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	h, _ := Get("claude")
	look := func(string) (string, error) { return bin, nil }
	rep := Probe(context.Background(), h.Info(), look, func() []string { return []string{"PATH=/usr/bin:/bin"} })
	if rep.Login != LoginYes || rep.Account == "" || rep.Account != AccountKey(h.Info(), `{"email":"someone@example.com","orgId":"org-uuid-1"}`) {
		t.Fatalf("report %+v", rep)
	}
	if strings.Contains(rep.Account+rep.Version, "someone") || strings.Contains(rep.Account, "org-uuid") {
		t.Fatal("the report holds a value of the status output")
	}
	// Logged out: no key.
	rep = Probe(context.Background(), h.Info(), look, func() []string { return []string{"PATH=/usr/bin:/bin", "FAKE_EXIT=1"} })
	if rep.Login != LoginNo || rep.Account != "" {
		t.Fatalf("logged out: %+v", rep)
	}
}
