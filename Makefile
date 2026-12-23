.PHONY: test gate gate-rest gate-group gate-groups

# Unit tests: seconds. Tests that start child processes or wait on real time
# carry the integration build tag and run in the gate.
test:
	go test ./...

# The test load, set here only, from the machine's CPUs (getconf answers on
# macOS and Linux). A test of the gate is several processes at once: its
# control, its runners and their agents, under -race, with SQLite most of
# the CPU. So the load is counted in tests per CPU.
#
# TEST_P: test packages at once, one per CPU (go test's own default for -p,
# written here so the whole load is in one place).
# TEST_PARALLEL: tests marked t.Parallel at once in each package: half the
# CPUs, at least 2 and at most 4.
#
# On a 10-core Mac that is -p 10 -parallel 4, as before: 10 cmd/agentbus
# tests at once starved control past a runner's 45-second wait and failed
# two tests; 4 at a time ran the package in 556s, against 1655s one at a
# time (2026-12-15). macOS CI has 3 cores, and it ran -p 3 -parallel 4: up
# to 12 tests on 3 CPUs in gate-rest, and 4 in each group. A wait with a
# timeout of its own then ran past it (a runner's 5-second probe of a fake
# CLI, whose changed answer landed in TestRunRefusals), and api ran 1785 to
# 2284s of its 40-minute -timeout. Now 3 cores run -p 3 -parallel 2, and 4
# cores (Ubuntu CI) -p 4 -parallel 2. Override NCPU to try another load.
NCPU := $(shell getconf _NPROCESSORS_ONLN 2>/dev/null || echo 2)
TEST_P := $(NCPU)
HALF_NCPU := $(shell expr $(NCPU) / 2)
TEST_PARALLEL := $(shell if [ $(HALF_NCPU) -lt 2 ]; then echo 2; elif [ $(HALF_NCPU) -gt 4 ]; then echo 4; else echo $(HALF_NCPU); fi)
TEST_LOAD := -p $(TEST_P) -parallel $(TEST_PARALLEL)

# The gate: run before every commit. CI runs the same steps.
# -timeout is per test binary: 40m since 2026-11-29, as cmd/agentbus alone ran past 20m on a loaded Mac.
gate:
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || { echo "make gate: run it inside a git checkout (it lists the Go files with git ls-files)"; exit 1; }
	@out=$$(gofmt -l $$(git ls-files '*.go') </dev/null); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags integration ./...
	go test -race -tags integration -timeout 40m $(TEST_LOAD) ./...
	# The launch golden again with the temp folder at /tmp, as on Linux: a mask
	# that differs there fails here too (c86277a passed on the Mac, failed in CI).
	# A Copy turn's wall does not allow writing /tmp: there it is left to CI,
	# whose Linux gate runs every test with /tmp as its temp folder.
	@if d=$$(mktemp -d /tmp/agentbus-gate.XXXXXX 2>/dev/null); then rmdir "$$d"; \
		echo "TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden\$$' ./cmd/agentbus"; \
		TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden$$' ./cmd/agentbus; \
	else echo "make gate: skipped the launch golden with TMPDIR=/tmp: /tmp is not writable here (a Copy turn's wall); CI's Linux gate runs it with /tmp as the temp folder"; fi
	go build ./cmd/agentbus

# CI runs the gate in parts (.github/workflows/ci.yml on Linux, macos.yml on
# macOS), so no one go test runs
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
	go test -race -tags integration -timeout 40m $(TEST_LOAD) $$(go list -tags integration ./... | grep -vx "$$(go list -tags integration $(GROUPED))")
	@if d=$$(mktemp -d /tmp/agentbus-gate.XXXXXX 2>/dev/null); then rmdir "$$d"; \
		echo "TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden\$$' ./cmd/agentbus"; \
		TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden$$' ./cmd/agentbus; \
	else echo "make gate-rest: skipped the launch golden with TMPDIR=/tmp: /tmp is not writable here (a Copy turn's wall); CI's Linux gate runs it with /tmp as the temp folder"; fi
	go build ./cmd/agentbus

gate-group:
	@case "$(G)" in ''|*[!0-9]*) echo "make gate-group: name the group, G=1 to $(TEST_GROUPS)"; exit 2;; esac
	@run=$$(go run ./tools/testgroups -n $(TEST_GROUPS) -g $(G) -tags integration $(GROUPED)) || exit 1; \
		echo "go test -race -tags integration -timeout 40m $(TEST_LOAD) -run <group $(G) of $(TEST_GROUPS)> $(GROUPED)"; \
		go test -race -tags integration -timeout 40m $(TEST_LOAD) -run "$$run" $(GROUPED)

# Every group, one after another, each its own go test: macos.yml runs
# this in one job, as GitHub gives this plan few macOS machines at once. A
# failed group does not stop the next.
gate-groups:
	@failed=; for g in $$(seq 1 $(TEST_GROUPS)); do $(MAKE) --no-print-directory gate-group G=$$g || failed="$$failed $$g"; done; \
		if [ -n "$$failed" ]; then echo "make gate-groups: group(s)$$failed failed"; exit 1; fi
