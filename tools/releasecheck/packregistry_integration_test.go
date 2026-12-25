//go:build integration

package releasecheck

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pack-registry.sh at a ref packs the registry only when it has every
// package tools/release-packages.txt names, this version reads every file,
// and the tests' copies are the registry's own files. Otherwise it says what
// is wrong and packs nothing. 0.7.2 almost shipped with no integration: the
// GitHub package was in the test data and not in the registry (2026-12-23).
func TestPackRegistry(t *testing.T) {
	// The real agentbus of this checkout does the check. The script starts it
	// with go run in its own root, which here is a scratch folder, so a go on
	// PATH hands that one call to the built binary.
	bin := t.TempDir()
	agentbus := filepath.Join(bin, "agentbus")
	build := exec.Command("go", "build", "-o", agentbus, "./cmd/agentbus")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	write(t, filepath.Join(bin, "go"), fmt.Sprintf(`#!/bin/sh
[ "$1 $2 $3 $4" = "run ./cmd/agentbus packages check" ] || { echo "fake go: $*" >&2; exit 2; }
shift 2
exec '%s' "$@"
`, agentbus))
	if err := os.Chmod(filepath.Join(bin, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	github := string(repoFile(t, "packages/testdata/registry/integrations/github.yaml"))
	browser := string(repoFile(t, "packages/testdata/registry/integrations/browseros.yaml"))
	agent := string(repoFile(t, "packages/testdata/registry/agents/test_plain.yaml"))
	named := func(name string) string {
		return strings.Replace(agent, `"package": "test_plain"`, `"package": "`+name+`"`, 1)
	}
	const (
		gh       = "integrations/github.yaml"
		bos      = "integrations/browseros.yaml"
		reviewer = "agents/reviewer.yaml"
	)

	for _, c := range []struct {
		name   string
		change map[string]string // the registry's files: new text, or "" to take one out
		list   string            // the list's text, for one other than the repository's
		from   bool              // pack with --from, a registry of your own
		want   string            // what it says when it stops; "" when it packs
	}{
		{name: "good"},
		{name: "one missing", change: map[string]string{gh: ""},
			want: "the registry at v9.9.9 lacks packages a release must hold: integration github (tools/release-packages.txt)"},
		{name: "every missing one is named", change: map[string]string{gh: "", reviewer: ""},
			want: "must hold: agent reviewer, integration github ("},
		{name: "unreadable", change: map[string]string{reviewer: strings.Replace(named("reviewer"), "{", `{"not_a_field": 1, `, 1)},
			want: "agents/reviewer.yaml: not_a_field"},
		{name: "unreadable and on no list", change: map[string]string{"agents/extra.yaml": "package: ["},
			want: "agents/extra.yaml: "},
		{name: "a line this release never applies", change: map[string]string{reviewer: strings.Replace(named("reviewer"), "{", `{"needs": {"policy": {"forbid": [{"action": "aplyWorkspace"}]}}, `, 1)},
			want: `agents/reviewer.yaml: warning: needs.policy.forbid[0].action: "aplyWorkspace" is no action`},
		{name: "the tests' copy is older", change: map[string]string{gh: github + "\n# newer\n"},
			want: "packages/testdata/registry/integrations/github.yaml is not the file in the registry at v9.9.9"},
		{name: "a list that names nothing", list: "# none\n", want: "tools/release-packages.txt names no package"},
		{name: "a list line of no kind", list: "integrations github\n", want: "'integrations github' is not a kind and a name"},
		{name: "a list with no last newline", list: "agent absent", want: "must hold: agent absent ("},
		{name: "a registry of your own", change: map[string]string{gh: ""}, from: true},
		{name: "a registry of your own, unreadable", change: map[string]string{reviewer: "package: ["}, from: true,
			want: "agents/reviewer.yaml: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, reg := t.TempDir(), t.TempDir()
			list := c.list
			if list == "" {
				list = string(repoFile(t, "tools/release-packages.txt"))
			}
			write(t, filepath.Join(root, "tools", "pack-registry.sh"), string(repoFile(t, "tools/pack-registry.sh")))
			write(t, filepath.Join(root, "tools", "release-packages.txt"), list)
			write(t, filepath.Join(root, "packages", "dist", ".keep"), "")
			write(t, filepath.Join(root, "packages", "testdata", "registry", gh), github)
			write(t, filepath.Join(root, "packages", "testdata", "registry", bos), browser)
			// A made-up package has no original to match.
			write(t, filepath.Join(root, "packages", "testdata", "registry", "agents", "test_plain.yaml"), agent)

			files := map[string]string{gh: github, bos: browser, reviewer: named("reviewer"),
				"agents/builder.yaml": named("builder"), "agents/designer.yaml": named("designer")}
			for f, text := range c.change {
				files[f] = text
			}
			write(t, filepath.Join(reg, "README.md"), "a registry\n")
			packed := 0
			for f, text := range files {
				if text != "" {
					write(t, filepath.Join(reg, f), text)
					packed++
				}
			}
			args := []string{filepath.Join(root, "tools", "pack-registry.sh"), "v9.9.9"}
			if c.from {
				args = []string{args[0], "--from", reg}
			} else {
				git(t, reg, "init", "-q")
				git(t, reg, "add", ".")
				git(t, reg, "commit", "-q", "-m", "packages")
				git(t, reg, "tag", "v9.9.9")
				// A branch of the tag's name, with nothing a pack takes.
				git(t, reg, "checkout", "-q", "-b", "v9.9.9")
				git(t, reg, "rm", "-q", "-r", ".")
				git(t, reg, "commit", "-q", "--allow-empty", "-m", "not the release")
				t.Setenv("REGISTRY_REPO", reg)
			}

			out, err := run(t, root, args...)
			got, globErr := filepath.Glob(filepath.Join(root, "packages", "dist", "*", "*"))
			if globErr != nil {
				t.Fatal(globErr)
			}
			if c.want == "" {
				if err != nil || len(got) != packed {
					t.Fatalf("%v, packed %v, want %d packages\n%s", err, got, packed, out)
				}
				return
			}
			if err == nil || !strings.Contains(out, c.want) {
				t.Errorf("%v, want it to stop and say %q:\n%s", err, c.want, out)
			}
			if len(got) != 0 {
				t.Errorf("it packed %v", got)
			}
		})
	}
}
