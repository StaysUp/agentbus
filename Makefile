.PHONY: test gate

# Unit tests: seconds. Tests that start child processes or wait on real time
# carry the integration build tag and run in the gate.
test:
	go test ./...

# The gate: run before every commit. CI runs the same steps.
#
# A -race binary sleeps atexit_sleep_ms (1000 by default) before it exits 0.
# Tests re-run their own binary as the fake agent and as runners, hundreds of
# times, so that second was a fifth of cmd/agentbus's time (2026-11-30, go
# 1.27.1: 21.8 min, 17.8 without it). Races are still reported as they happen.
gate:
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || { echo "make gate: run it inside a git checkout (it lists the Go files with git ls-files)"; exit 1; }
	@out=$$(gofmt -l $$(git ls-files '*.go') </dev/null); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags integration ./...
	GORACE="$${GORACE:+$$GORACE }atexit_sleep_ms=0" go test -race -tags integration -timeout 20m ./...
	go build ./cmd/agentbus
