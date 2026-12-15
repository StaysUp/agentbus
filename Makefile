.PHONY: test gate gate-rest gate-group gate-groups

# Unit tests: seconds. Tests that start child processes or wait on real time
# carry the integration build tag and run in the gate.
test:
	go test ./...

# Tests marked t.Parallel run at most this many at a time in each package.
# Go's default is the number of CPUs: on a 10-core Mac, 10 cmd/agentbus tests
# at once under -race, each with its control, runners and agents, starved
# control past a runner's 45-second wait and failed two tests; 4 at a time
# ran the package in 556s, against 1655s one at a time (2026-12-15). CI's
# machines have 3 or 4 CPUs, so it changes little there.
TEST_PARALLEL := 4

# The gate: run before every commit. CI runs the same steps.
# -timeout is per test binary: 40m since 2026-11-29, as cmd/agentbus alone ran past 20m on a loaded Mac.
gate:
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || { echo "make gate: run it inside a git checkout (it lists the Go files with git ls-files)"; exit 1; }
	@out=$$(gofmt -l $$(git ls-files '*.go') </dev/null); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags integration ./...
	go test -race -tags integration -timeout 40m -parallel $(TEST_PARALLEL) ./...
	# The launch golden again with the temp folder at /tmp, as on Linux: a mask
	# that differs there fails here too (c86277a passed on the Mac, failed in CI).
	# A Copy turn's wall does not allow writing /tmp: there it is left to CI,
	# whose Linux gate runs every test with /tmp as its temp folder.
	@if d=$$(mktemp -d /tmp/agentbus-gate.XXXXXX 2>/dev/null); then rmdir "$$d"; \
		echo "TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden\$$' ./cmd/agentbus"; \
		TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden$$' ./cmd/agentbus; \
	else echo "make gate: skipped the launch golden with TMPDIR=/tmp: /tmp is not writable here (a Copy turn's wall); CI's Linux gate runs it with /tmp as the temp folder"; fi
	go build ./cmd/agentbus

# CI runs the gate in parts (.github/workflows/ci.yml), so no one go test runs
# near its -timeout: gate-rest is the gate without the tests of $(GROUPED), and
# gate-group G=k runs group k of those, with its own -timeout. tools/testgroups
# puts each test in one group by a hash of its name. Locally, make gate runs
# every test as before. (2026-12-14: cmd/agentbus ran past 40m on macOS.)
TEST_GROUPS := 5
GROUPED := ./cmd/agentbus

gate-rest:
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || { echo "make gate-rest: run it inside a git checkout (it lists the Go files with git ls-files)"; exit 1; }
	@out=$$(gofmt -l $$(git ls-files '*.go') </dev/null); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags integration ./...
	go run ./tools/testgroups -n $(TEST_GROUPS) -check -tags integration $(GROUPED)
	go test -race -tags integration -timeout 40m -parallel $(TEST_PARALLEL) $$(go list -tags integration ./... | grep -vx "$$(go list -tags integration $(GROUPED))")
	@if d=$$(mktemp -d /tmp/agentbus-gate.XXXXXX 2>/dev/null); then rmdir "$$d"; \
		echo "TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden\$$' ./cmd/agentbus"; \
		TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden$$' ./cmd/agentbus; \
	else echo "make gate-rest: skipped the launch golden with TMPDIR=/tmp: /tmp is not writable here (a Copy turn's wall); CI's Linux gate runs it with /tmp as the temp folder"; fi
	go build ./cmd/agentbus

gate-group:
	@case "$(G)" in ''|*[!0-9]*) echo "make gate-group: name the group, G=1 to $(TEST_GROUPS)"; exit 2;; esac
	@run=$$(go run ./tools/testgroups -n $(TEST_GROUPS) -g $(G) -tags integration $(GROUPED)) || exit 1; \
		echo "go test -race -tags integration -timeout 40m -parallel $(TEST_PARALLEL) -run <group $(G) of $(TEST_GROUPS)> $(GROUPED)"; \
		go test -race -tags integration -timeout 40m -parallel $(TEST_PARALLEL) -run "$$run" $(GROUPED)

# Every group, one after another, each its own go test: macOS CI runs this in
# one job, as GitHub gives this plan few macOS machines at once. A failed group
# does not stop the next.
gate-groups:
	@failed=; for g in $$(seq 1 $(TEST_GROUPS)); do $(MAKE) --no-print-directory gate-group G=$$g || failed="$$failed $$g"; done; \
		if [ -n "$$failed" ]; then echo "make gate-groups: group(s)$$failed failed"; exit 1; fi
