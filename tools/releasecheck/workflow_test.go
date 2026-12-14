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
	Defaults    map[string]any    `yaml:"defaults"`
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

// Only publish may read a secret or write to the repository. Another job may
// hold the read-only github.token only when it is listed in tokenReaders: one
// step, no action, no shell or defaults of its own, actions: read only, and a
// script equal to the one written here. A pattern of "commands that run code"
// cannot be complete (curl | /bin/bash, a custom shell: review of 2026-12-05),
// so the script is pinned, and changing it means changing this test in review.
func TestOnlyPublishHoldsATokenOrWrites(t *testing.T) {
	w, text := release(t)
	if len(w.Permissions) != 0 {
		t.Errorf("the workflow's permissions are %v, want {}", w.Permissions)
	}
	for k := range w.Env {
		if !workflowEnv[k] {
			t.Errorf("the workflow's env sets %s; every job inherits it, so only %v may be set", k, workflowEnv)
		}
	}
	if len(w.Defaults) != 0 {
		t.Errorf("the workflow sets defaults %v; a default shell would run beside a token", w.Defaults)
	}
	for name, j := range w.Jobs {
		if name == "publish" {
			continue
		}
		if strings.Contains(text[name], "secrets.") {
			t.Errorf("job %s names secrets.; only publish may read a secret", name)
		}
		if strings.Contains(text[name], "github.token") || strings.Contains(text[name], "GITHUB_TOKEN") {
			if pinned, ok := tokenReaders[name]; !ok {
				t.Errorf("job %s names a token and is not in tokenReaders; only publish may hold a token beside code", name)
			} else if text[name] != pinned {
				t.Errorf("job %s names a token and differs from its pinned text in tokenReaders:\n%s", name, text[name])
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

// runs matches a step that starts a program or a file.
var runs = regexp.MustCompile(`(^|[\s;|&(])(sh|bash|go|node|npm|npx|tar|unzip|chmod|make|python3?|source)\s|(^|\n|[;|&]\s*)\.\s|\./|\beval\b`)

// tokenReaders are the jobs other than publish that may hold the read-only
// github.token, each pinned as its whole text: every key of the job, so its
// env, container, services, shell and script are all fixed here. Pinning
// fields one by one missed a field each review round (a custom shell, then
// BASH_ENV and service containers, 2026-12-05); the whole job has no field
// left over. Changing the job means changing this test in review.
var tokenReaders = map[string]string{
	// Reads main's CI result for the tag's commit (2026-12-05).
	"gate": `if: github.event_name == 'push'
name: main's CI passed on this commit
needs: tag
permissions:
    actions: read
runs-on: ubuntu-24.04
steps:
    - env:
        GH_TOKEN: ${{ github.token }}
        REPO: ${{ github.repository }}
        SHA: ${{ github.sha }}
      name: Read main's CI result for the tag's commit
      run: |
        runs=$(gh api "repos/$REPO/actions/workflows/ci.yml/runs?branch=main&event=push&status=success&head_sha=$SHA&per_page=100" \
          --jq '[.workflow_runs[] | "\(.status)/\(.conclusion)"] | join(" ")')
        echo "main's CI runs on $SHA: ${runs:-none}"
        case " $runs " in
        *" completed/success "*) echo "main's CI passed on $SHA" ;;
        *) echo "::error::main's CI has no finished, successful run on $SHA. Wait for it to pass on main, then re-run this job."; exit 1 ;;
        esac
`,
}

// workflowEnv lists the only names the workflow's own env may set, since
// every job inherits it: a name such as BASH_ENV would run code beside a token.
var workflowEnv = map[string]bool{"GORELEASER_VERSION": true, "GORELEASER_SHA256": true}

// The job with the tokens has no checkout and no action of ours or of a
// toolchain, and runs nothing it downloaded: the review of 2026-12-02 found
// npm's install scripts beside the tokens, then a handed-over tarball unpacked
// over the checkout and run with go run.
func TestPublishRunsNoCode(t *testing.T) {
	w, _ := release(t)
	allowedUses := regexp.MustCompile(`^actions/download-artifact@[0-9a-f]{40}$`)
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

type ciWorkflow struct {
	On struct {
		PullRequest struct {
			Types []string `yaml:"types"`
		} `yaml:"pull_request"`
	} `yaml:"on"`
	Concurrency struct {
		CancelInProgress string `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]job `yaml:"jobs"`
}

// ciDraftGuardAllowed reports whether a job's if expression allows pushes
// (main's CI) and requires pull requests to be non-draft.
func ciDraftGuardAllowed(expr string) bool {
	cond := strings.Join(strings.Fields(expr), " ")
	// A job that reports on its needs runs under always(), so a skipped need
	// cannot skip it; the guard inside must still hold on its own.
	if inner, ok := strings.CutPrefix(cond, "always() && ("); ok && strings.HasSuffix(inner, ")") {
		cond = strings.TrimSuffix(inner, ")")
	}
	const pushPrefix = "github.event_name == 'push' || "
	const draftFalse = "github.event.pull_request.draft == false"
	if !strings.HasPrefix(cond, pushPrefix) {
		return false
	}
	rest := strings.TrimPrefix(cond, pushPrefix)
	if rest == draftFalse {
		return true
	}
	if !strings.HasPrefix(rest, "("+draftFalse+" && ") || !strings.HasSuffix(rest, ")") {
		return false
	}
	// Ensure the opening parenthesis closes at the very end and no ungrouped
	// "||" sits at depth 1 (since && binds tighter than ||), so no branch can
	// bypass the draft check.
	depth := 0
	inQuote := false
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\'' {
			if inQuote && i+1 < len(rest) && rest[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if depth == 1 && i+1 < len(rest) && rest[i] == '|' && rest[i+1] == '|' {
			return false
		}
		switch rest[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(rest)-1 {
				return false
			}
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0 && !inQuote
}

// Draft pull requests skip every CI job until marked ready for review, while
// pushes to main continue to run normally and converting an open PR to draft
// cancels in-flight runs via the concurrency group.
func TestCISkipsDraftPullRequests(t *testing.T) {
	var w ciWorkflow
	if err := yaml.Unmarshal(repoFile(t, ".github/workflows/ci.yml"), &w); err != nil {
		t.Fatal(err)
	}
	// Main's runs are kept (an expression); pull requests must still cancel.
	if c := w.Concurrency.CancelInProgress; c == "" || c == "false" {
		t.Error("ci.yml concurrency.cancel-in-progress is false; converting a PR to draft will not cancel in-flight runs")
	}
	haveTypes := map[string]bool{}
	for _, typ := range w.On.PullRequest.Types {
		haveTypes[typ] = true
	}
	for _, want := range []string{
		"opened",
		"synchronize",
		"reopened",
		"ready_for_review",
		"converted_to_draft",
		"labeled",
	} {
		if !haveTypes[want] {
			t.Errorf("ci.yml on.pull_request.types (%v) is missing %q", w.On.PullRequest.Types, want)
		}
	}
	if len(w.Jobs) == 0 {
		t.Fatal("ci.yml defines no jobs")
	}
	for name, j := range w.Jobs {
		if !ciDraftGuardAllowed(j.If) {
			t.Errorf("ci.yml job %q has if %q; want push allowed and pull requests guarded by github.event.pull_request.draft == false", name, j.If)
		}
	}
}

func TestCIDraftGuardExpression(t *testing.T) {
	cases := []struct {
		expr string
		want bool
	}{
		{"github.event_name == 'push' || github.event.pull_request.draft == false", true},
		{"github.event_name == 'push' || (github.event.pull_request.draft == false && contains(github.event.pull_request.labels.*.name, 'ci-macos'))", true},
		{"github.event_name == 'push' || (github.event.pull_request.draft == false && (contains(github.event.pull_request.labels.*.name, 'a') || contains(github.event.pull_request.labels.*.name, 'b')))", true},
		{"always() && (github.event_name == 'push' || github.event.pull_request.draft == false)", true},
		{"always() && github.event_name == 'push' || github.event.pull_request.draft == false", false},
		{"always()", false},
		{"", false},
		{"github.event_name == 'push' || contains(github.event.pull_request.labels.*.name, 'ci-macos')", false},
		{"github.event.pull_request.draft == false", false},
		{"github.event_name == 'push' && github.event.pull_request.draft == false", false},
		{"github.event_name == 'push' || github.event.pull_request.draft == false || contains(github.event.pull_request.labels.*.name, 'ci-macos')", false},
		{"github.event_name == 'push' || (github.event.pull_request.draft == false && true) || contains(github.event.pull_request.labels.*.name, 'ci-macos')", false},
		{"github.event_name == 'push' || (github.event.pull_request.draft == false && true || contains(github.event.pull_request.labels.*.name, 'ci-macos'))", false},
	}
	for _, tc := range cases {
		if got := ciDraftGuardAllowed(tc.expr); got != tc.want {
			t.Errorf("ciDraftGuardAllowed(%q) = %v, want %v", tc.expr, got, tc.want)
		}
	}
}
