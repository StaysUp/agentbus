package gateway

import (
	"slices"
	"strings"
	"testing"
)

// A subcommand that runs the command after it (uv run, npm exec): an always
// keeps that command, and an interpreter's script with it, as npx does.
func TestSuggestRuleKeepsRunnersCommand(t *testing.T) {
	b := &guardBody{rules: Rules{Unlisted: Ask}}
	for _, tc := range []struct{ held, rule, other string }{
		{"uv run pytest", "uv run pytest", "uv run rm -rf /work"},
		{"uv run pytest tests/unit", "uv run pytest", "uv run python -c 'import os'"},
		{"uv run scripts/check.py", "uv run scripts/check.py", "uv run scripts/other.py"},
		{"uv run python scripts/check.py", "uv run python scripts/check.py", "uv run python -c 'import os'"},
		{"poetry run pytest", "poetry run pytest", "poetry run rm -rf /work"},
		{"pipenv run pytest", "pipenv run pytest", "pipenv run rm -rf /work"},
		{"pdm run pytest", "pdm run pytest", "pdm run rm -rf /work"},
		{"npm exec prettier", "npm exec prettier", "npm exec rimraf /work"},
		{"pnpm exec prettier", "pnpm exec prettier", "pnpm exec rimraf /work"},
		{"pnpm dlx prettier", "pnpm dlx prettier", "pnpm dlx rimraf /work"},
		{"yarn exec prettier", "yarn exec prettier", "yarn exec rimraf /work"},
		{"yarn dlx prettier", "yarn dlx prettier", "yarn dlx rimraf /work"},
		{"bundle exec rspec", "bundle exec rspec", "bundle exec ruby -e 'exit'"},
	} {
		got := b.suggestRules(tc.held)
		if !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("suggestRules(%q) = %q, want [%q]", tc.held, got, tc.rule)
		}
		r := Rules{Allow: got, Unlisted: Ask}
		if d, _ := DecideCommand(r, tc.held); d != Allow {
			t.Errorf("after always on %q, the same command = %v, want Allow", tc.held, d)
		}
		if d, _ := DecideCommand(r, tc.other); d != Ask {
			t.Errorf("after always on %q, %q = %v, want Ask", tc.held, tc.other, d)
		}
	}
	// The command it runs is not read, or is code: no entry, never the runner
	// alone.
	for _, line := range []string{
		"uv run", "uv run --with x pytest", "uv run $CMD", "npm exec -- prettier",
		"uv run python -c 'import os'", "poetry run git -C repo status",
		// The guard reads what these run when they stand alone, but not after
		// a runner, where the entry would allow any command through them.
		"uv run sh ./script.sh", "uv run bash script.sh", "uv run /bin/sh ./script.sh",
		"uv run env FOO=1 pytest", "uv run timeout 5 pytest", "uv run sudo make",
		"uv run find . -name x",
		// A runner in a runner is not followed, however deep.
		"uv run npm exec prettier", strings.Repeat("uv run ", 1000) + "pytest",
		// Alone after a runner, these would allow any command or code after them.
		"uv run uv", "npm exec npm", "pnpm exec pnpm", "bundle exec bundle", "poetry run npx",
		"uv run uvx", "uv run bunx", "yarn exec pnpx", "uv run python", "uv run python3.12", "npm exec node",
		// The permissions API would refuse the entry (RuleUnreadIn).
		"uv run './scripts/check$prod.py'",
	} {
		if got := b.suggestRules(line); len(got) != 0 {
			t.Errorf("suggestRules(%.60q) = %.60q, want none", line, got)
		}
	}
	// Other subcommands of the same programs are as before.
	for line, want := range map[string]string{
		"npm run build": "npm run", "uv sync": "uv sync", "bundle install": "bundle install",
		"npx prettier .": "npx prettier",
		// A runner's other subcommands are kept after a runner too.
		"uv run uv sync": "uv run uv sync", "uv run npx prettier": "uv run npx prettier",
	} {
		if got := b.suggestRules(line); !slices.Equal(got, []string{want}) {
			t.Errorf("suggestRules(%q) = %q, want [%q]", line, got, want)
		}
	}
}
