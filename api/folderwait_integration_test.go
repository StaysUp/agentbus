//go:build integration

package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

// A machine's runner that takes a folder check late still checks it: the
// test's stack waits for what the test does (stackEnv, SetFolderLimit), so
// the sweep of a loaded machine ends no check a test waits on (TestAskCaps
// got "did not take the folder check within 15 seconds" under load,
// 2026-12-22). The runner's takes are held, and the queue's clock moved past
// queue.FolderWait and swept, before the check goes out.
func TestFolderCheckSlowRunner(t *testing.T) {
	t.Parallel()
	held, release := make(chan struct{}, 1), make(chan struct{})
	wrap := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v0/runner/take" {
				select {
				case held <- struct{}{}:
				default:
				}
				<-release
			}
			h.ServeHTTP(w, r)
		})
	}
	wire := func(string, string, run.Access) (run.Launch, error) { return run.Launch{Path: "/bin/true"}, nil }
	e := stackEnv(t, stack{wire: wire, wrap: wrap})
	// Registered after the stack, so it runs first: a test that fails
	// before the release frees the held handler, and the stack's server
	// closes at once.
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	testwait.Recv(t, "the runner's first take", held)
	in, _ := json.Marshal(map[string]any{"kind": "folder.check", "machine": e.fr.Machine(), "input": map[string]string{"folder": t.TempDir()}})
	code, a, raw := postAction(t, e, string(in))
	if code != http.StatusAccepted {
		t.Fatalf("folder.check: %d %s", code, raw)
	}
	e.away.Add(int64(queue.FolderWait + time.Second))
	if _, err := e.q.Sweep(); err != nil {
		t.Fatal(err)
	}
	close(release)
	testwait.Until(t, "the folder check", func() bool { a = readAction(t, e, a.ID); return a.State != ActionQueued })
	if a.State != ActionDone || actionResult[FolderCheckResult](t, a).FolderRef == "" {
		t.Fatalf("a folder check its runner took late: %+v", a)
	}
}
