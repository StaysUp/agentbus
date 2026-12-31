//go:build integration

package harness

import (
	"context"
	"os"
	"testing"
	"time"
)

// No probe in these tests ends by the clock: on a busy machine a stand-in tool
// took longer than ProbeTimeout to start, and a signed-in home read unknown
// (macOS, 2026-12-30). A command that never ends is ended by the test binary's
// -timeout.
func TestMain(m *testing.M) {
	probeLimit = func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx)
	}
	os.Exit(m.Run())
}
