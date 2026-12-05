// Package releasecheck holds the rules of the release workflow
// (.github/workflows/release.yml) as tests. The main one: the job that holds a
// token runs no code, neither the repository's nor anything another job made.
package releasecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type workflow struct {
	Permissions map[string]string `yaml:"permissions"`
	Env         map[string]string `yaml:"env"`
	Jobs        map[string]job    `yaml:"jobs"`
}

type job struct {
	If          string            `yaml:"if"`
	Permissions map[string]string `yaml:"permissions"`
	Environment string            `yaml:"environment"`
	Uses        string            `yaml:"uses"`
	Steps       []step            `yaml:"steps"`
}

type step struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

func repoFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func release(t *testing.T) (workflow, map[string]string) {
	t.Helper()
	b := repoFile(t, ".github/workflows/release.yml")
	var w workflow
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	// Each job's own text, to find what it names wherever it names it.
	var raw struct {
		Jobs map[string]any `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	text := map[string]string{}
	for name, j := range raw.Jobs {
		out, err := yaml.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		text[name] = string(out)
	}
	return w, text
}

// Only publish may read a secret or write to the repository.
func TestOnlyPublishHoldsATokenOrWrites(t *testing.T) {
	w, text := release(t)
	if len(w.Permissions) != 0 {
		t.Errorf("the workflow's permissions are %v, want {}", w.Permissions)
	}
	for name, j := range w.Jobs {
		if name == "publish" {
			continue
		}
		for _, s := range []string{"secrets.", "github.token", "GITHUB_TOKEN"} {
			if strings.Contains(text[name], s) {
				t.Errorf("job %s names %s; only publish may hold a token", name, s)
			}
		}
		if j.Environment != "" {
			t.Errorf("job %s uses environment %s; only publish may", name, j.Environment)
		}
		for scope, level := range j.Permissions {
			if level != "read" && level != "none" {
				t.Errorf("job %s has %s: %s; only publish may write", name, scope, level)
			}
		}
	}
	p, ok := w.Jobs["publish"]
	if !ok {
		t.Fatal("no publish job")
	}
	if p.Environment != "release" {
		t.Errorf("publish's environment is %q, want release", p.Environment)
	}
	if len(p.Permissions) != 1 || p.Permissions["contents"] != "write" {
		t.Errorf("publish's permissions are %v, want contents: write only", p.Permissions)
	}
}

// The job with the tokens has no checkout and no action of ours or of a
// toolchain, and runs nothing it downloaded: the review of 2026-12-02 found
// npm's install scripts beside the tokens, then a handed-over tarball unpacked
// over the checkout and run with go run.
func TestPublishRunsNoCode(t *testing.T) {
	w, _ := release(t)
	allowedUses := regexp.MustCompile(`^actions/download-artifact@[0-9a-f]{40}$`)
	runs := regexp.MustCompile(`(^|[\s;|&(])(sh|bash|go|node|npm|npx|tar|unzip|chmod|make|python3?|source)\s|(^|\n|[;|&]\s*)\.\s|\./|\beval\b`)
	for i, s := range w.Jobs["publish"].Steps {
		if s.Uses != "" && !allowedUses.MatchString(s.Uses) {
			t.Errorf("publish step %d uses %s; it may only download the build's files", i, s.Uses)
		}
		if runs.MatchString(s.Run) {
			t.Errorf("publish step %q runs a program or a file: %q", s.Name, s.Run)
		}
	}
}

// Every action outside this repository is pinned by a full commit, in every
// workflow and in our own actions.
func TestActionsArePinnedByCommit(t *testing.T) {
	pinned := regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$`)
	uses := regexp.MustCompile(`(?m)^\s*(?:-\s+)?uses:\s*(\S+)`)
	for _, f := range []string{
		".github/workflows/release.yml",
		".github/workflows/ci.yml",
		".github/actions/release-prep/action.yml",
	} {
		found := uses.FindAllStringSubmatch(string(repoFile(t, f)), -1)
		if len(found) == 0 {
			t.Errorf("%s uses no action; the test reads the wrong file", f)
		}
		for _, m := range found {
			u := strings.Trim(m[1], `"'`)
			if strings.HasPrefix(u, "./") {
				continue
			}
			if !pinned.MatchString(u) {
				t.Errorf("%s uses %s, not pinned by a full commit", f, u)
			}
		}
	}
}

// goreleaser is fetched by its asset and checked against a sum kept here.
func TestGoreleaserIsPinnedBySum(t *testing.T) {
	w, text := release(t)
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(w.Env["GORELEASER_VERSION"]) {
		t.Errorf("GORELEASER_VERSION is %q, want an exact version", w.Env["GORELEASER_VERSION"])
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(w.Env["GORELEASER_SHA256"]) {
		t.Errorf("GORELEASER_SHA256 is %q, want a sha256", w.Env["GORELEASER_SHA256"])
	}
	if !strings.Contains(text["build"], `sha256sum -c`) {
		t.Error("the build job does not check goreleaser's sum")
	}
}

// goreleaser takes the pushed tag as the version, so another tag on the same
// commit (an rc, say) is never the one published.
func TestBuildNamesThePushedTag(t *testing.T) {
	w, _ := release(t)
	for _, s := range w.Jobs["build"].Steps {
		if regexp.MustCompile(`goreleaser"? release`).MatchString(s.Run) {
			if s.Env["GORELEASER_CURRENT_TAG"] != "${{ needs.tag.outputs.tag }}" {
				t.Errorf("goreleaser runs with GORELEASER_CURRENT_TAG %q", s.Env["GORELEASER_CURRENT_TAG"])
			}
			if !strings.Contains(s.Run, "--skip=before,publish") {
				t.Errorf("goreleaser may publish from the build job: %q", s.Run)
			}
			return
		}
	}
	t.Error("the build job has no goreleaser release step")
}

// Publish waits for the tag check, the gate and the build.
func TestPublishNeedsTheGate(t *testing.T) {
	// Only publish's needs: the other jobs name one job, as a string.
	var raw struct {
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(repoFile(t, ".github/workflows/release.yml"), &raw); err != nil {
		t.Fatal(err)
	}
	var p struct {
		Needs []string `yaml:"needs"`
	}
	node := raw.Jobs["publish"]
	if err := node.Decode(&p); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"tag", "gate", "build"} {
		found := false
		for _, have := range p.Needs {
			found = found || have == n
		}
		if !found {
			t.Errorf("publish does not need %s (needs %v)", n, p.Needs)
		}
	}
}

// A dry run (workflow_dispatch) builds only: the gate and publish run on a
// tag push alone.
func TestDryRunPublishesNothing(t *testing.T) {
	w, _ := release(t)
	for _, name := range []string{"gate", "publish"} {
		if got := w.Jobs[name].If; got != "github.event_name == 'push'" {
			t.Errorf("job %s runs if %q, want only on a tag push", name, got)
		}
	}
}
