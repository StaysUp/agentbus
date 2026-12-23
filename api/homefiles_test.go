package api

import (
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// A caller of GET /api/v0/folders/{id}/home-files keeps its limit: a home
// job no runner answers is a 504 once queue.FolderWait has passed on the
// queue's clock, the one the sweep ends the job by. The clock stands still
// unless the test moves it, so nothing here depends on wall time.
func TestFolderHomeFilesWaitsItsLimit(t *testing.T) {
	t.Parallel()
	start := time.Now()
	var at atomic.Int64
	at.Store(start.UnixNano())
	// looked counts the route's reads of the clock (awaitHome), told by its
	// caller: a read there is the route judging its limit.
	var looked atomic.Int64
	now := func() time.Time {
		pcs := make([]uintptr, 16)
		frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
		for f, more := frames.Next(); more; f, more = frames.Next() {
			if strings.HasSuffix(f.Function, ".(*API).awaitHome") {
				looked.Add(1)
				break
			}
		}
		return time.Unix(0, at.Load())
	}
	e := newJobsEnvAt(t, now)
	ref, _ := e.folderRef(t, t.TempDir()) // the machine's runner is online, and takes nothing
	type answer struct {
		code int
		body string
	}
	got := make(chan answer, 1)
	r := e.req(t, "GET", "/api/v0/folders/"+ref+"/home-files", nil)
	go func() {
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			got <- answer{0, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		got <- answer{resp.StatusCode, string(b)}
	}()

	// The home job is made at start, by the clock that stands there.
	testwait.Until(t, "the home job", func() bool {
		js, err := e.q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindHome}, 10)
		return err == nil && len(js) == 1
	})

	// Just short of the limit: the route reads the clock, finds the limit
	// not passed, and reads it again, still waiting. A limit shorter than
	// queue.FolderWait answers here instead, and the test fails.
	at.Store(start.Add(queue.FolderWait - time.Nanosecond).UnixNano())
	looked.Store(0)
	var early *answer
	testwait.Until(t, "the route to look at the clock twice short of the limit", func() bool {
		select {
		case a := <-got:
			early = &a
			return true
		default:
		}
		return looked.Load() >= 2
	})
	if early != nil {
		t.Fatalf("an answer before the limit: %d %s", early.code, early.body)
	}

	at.Store(start.Add(queue.FolderWait).UnixNano())
	a := testwait.Recv(t, "the answer at the limit", got)
	if a.code != http.StatusGatewayTimeout || !strings.Contains(a.body, homeSlow) {
		t.Fatalf("at the limit: %d %s, want 504", a.code, a.body)
	}
}
