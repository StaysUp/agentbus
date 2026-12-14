.PHONY: test gate

# Unit tests: seconds. Tests that start child processes or wait on real time
# carry the integration build tag and run in the gate.
test:
	go test ./...

# GATE_JSON, when set, keeps every test event of the gate (go test -json) in that file. CI sets it.
GATE_JSON ?=

# The gate: run before every commit. CI runs the same steps.
# -timeout is per test binary: 40m since 2026-11-29, as cmd/agentbus alone ran past 20m on a loaded Mac.
# tools/gatetest runs go test and lists the slowest tests after it (#195).
gate:
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || { echo "make gate: run it inside a git checkout (it lists the Go files with git ls-files)"; exit 1; }
	@out=$$(gofmt -l $$(git ls-files '*.go') </dev/null); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags integration ./...
	go run ./tools/gatetest test -json "$(GATE_JSON)" -- -race -tags integration -timeout 40m ./...
	# The launch golden again with the temp folder at /tmp, as on Linux: a mask
	# that differs there fails here too (c86277a passed on the Mac, failed in CI).
	# A Copy turn's wall does not allow writing /tmp: there it is left to CI,
	# whose Linux gate runs every test with /tmp as its temp folder.
	@if d=$$(mktemp -d /tmp/agentbus-gate.XXXXXX 2>/dev/null); then rmdir "$$d"; \
		echo "TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden\$$' ./cmd/agentbus"; \
		TMPDIR=/tmp go test -tags integration -count=1 -run '^TestLaunchGolden$$' ./cmd/agentbus; \
	else echo "make gate: skipped the launch golden with TMPDIR=/tmp: /tmp is not writable here (a Copy turn's wall); CI's Linux gate runs it with /tmp as the temp folder"; fi
	go build ./cmd/agentbus
