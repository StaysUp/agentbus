package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/run"
)

// What AgentBus 0.7.7 answered a runner of protocol 27, read off the published
// program (2026-12-30): these words are in every release since 0.6.0.
const (
	refusal077 = "this runner speaks another runner protocol than control (26): run the same agentbus release on both"
	guide077   = "# AgentBus 0.7.7: the guide\n\nThis guide is for an agent inside a turn"
)

// oldPlane is a control that refuses each take and beat with why and answers
// guide on /docs/llms.txt. fits makes it take every beat.
type oldPlane struct {
	why, guide  string
	unmarked    bool
	fits        atomic.Bool
	guides      atomic.Int32
	guideHadKey atomic.Bool
}

func (p *oldPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/docs/llms.txt" {
		p.guides.Add(1)
		if r.Header.Get("Authorization") != "" {
			p.guideHadKey.Store(true)
		}
		if p.guide == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		io.WriteString(w, p.guide)
		return
	}
	if !p.unmarked {
		markControl(w)
	}
	if p.fits.Load() {
		json.NewEncoder(w).Encode(jobs.RunnerBeatReply{Protocol: jobs.ProtocolVersion})
		return
	}
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(jobs.JobError{Error: p.why})
}

func newerRefusal() string {
	return strings.Replace(refusal077, "26", fmt.Sprint(jobs.ProtocolVersion+1), 1)
}

// Control is older only when it says so: by the older protocol its refusal
// names, or on a 2xx by its release. Another 400 is never read as it, and the
// line holds nothing of a reply but a release.
func TestOldControlOf(t *testing.T) {
	const first = ": upgrade control first"
	for name, tc := range map[string]struct {
		status             int
		version, why, mine string
		guide, want        string
	}{
		"0.7.7": {400, "", refusal077, "0.7.8", guide077, "AgentBus 0.7.7, older than this one (0.7.8)"},
		// 0.7.8 hands a runner that reports no wall no boxed turn, and says nothing of
		// it: a runner of this release must be refused there (jobs.ProtocolVersion, 28).
		"0.7.8": {400, "", strings.Replace(refusal077, "26", "27", 1), "0.8.0", strings.Replace(guide077, "0.7.7", "0.7.8", 1), "AgentBus 0.7.8, older than this one (0.8.0)"},
		// 0.8.0 and 0.8.1 refuse a whole report that says a login ended, as they have
		// no such field: a runner that can say so must be refused there by its
		// protocol (jobs.ProtocolVersion, 29).
		"0.8.1":                      {400, "", strings.Replace(refusal077, "26", "28", 1), "0.8.2", strings.Replace(guide077, "0.7.7", "0.8.1", 1), "AgentBus 0.8.1, older than this one (0.8.2)"},
		"no guide":                   {400, "", refusal077, "0.7.8", "", "older than this AgentBus (0.7.8)"},
		"a source build":             {400, "", refusal077, "dev", guide077, "AgentBus 0.7.7, older than this AgentBus"},
		"neither known":              {400, "", refusal077, "dev", "# AgentBus dev: the guide\n", "older than this AgentBus"},
		"a guide of the same":        {400, "", refusal077, "0.7.8", "# AgentBus 0.7.8: the guide\n", "older than this AgentBus (0.7.8)"},
		"a guide with other text":    {400, "", refusal077, "0.7.8", "# AgentBus 0.7.7\x1b[31m: the guide\n", "older than this AgentBus (0.7.8)"},
		"a page that is no guide":    {400, "", refusal077, "0.7.8", "<html>0.7.7</html>", "older than this AgentBus (0.7.8)"},
		"a newer control":            {400, "", newerRefusal(), "0.7.8", guide077, ""},
		"another 400":                {400, "", "generation must be 0 or more, and 1 or more with capabilities", "0.7.8", guide077, ""},
		"a 400 that quotes it":       {400, "", "x " + refusal077, "0.7.8", guide077, ""},
		"a 400 with more after it":   {400, "", refusal077 + " x", "0.7.8", guide077, ""},
		"a 400 with no number":       {400, "", strings.Replace(refusal077, "26", "x", 1), "0.7.8", guide077, ""},
		"an empty 400":               {400, "", "", "0.7.8", guide077, ""},
		"the words with a 401":       {401, "", refusal077, "0.7.8", guide077, ""},
		"the words with a 500":       {500, "", refusal077, "0.7.8", guide077, ""},
		"no answer":                  {0, "", "", "0.7.8", guide077, ""},
		"a 200 of an older release":  {200, "0.7.7", "", "0.7.8", "", "AgentBus 0.7.7, older than this one (0.7.8)"},
		"a 201 with no release":      {201, "", "", "0.7.8", "", "older than this AgentBus (0.7.8)"},
		"a 200 of the same release":  {200, "0.7.8", "", "0.7.8", "", ""},
		"a 200 to a source build":    {200, "0.7.7", "", "dev", "", ""},
		"a 200 of a newer release":   {200, "0.8.0", "", "0.7.8", "", ""},
		"a 200 of a build of source": {200, "dev", "", "0.7.8", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := &oldPlane{guide: tc.guide}
			srv := httptest.NewServer(p)
			defer srv.Close()
			got := OldControlOf(context.Background(), srv.Client(), srv.URL, tc.status, tc.version, tc.why, tc.mine)
			if tc.want == "" {
				if got != nil || p.guides.Load() != 0 {
					t.Fatalf("said %v after %d reads of the guide, want nothing", got, p.guides.Load())
				}
				return
			}
			want := "control at " + srv.URL + " is " + tc.want + first
			if got == nil || got.Error() != want {
				t.Fatalf("said %v\nwant %s", got, want)
			}
			if p.guideHadKey.Load() {
				t.Error("the guide was asked for with a token")
			}
		})
	}
}

// A runner left up says that control is older once, however many beats are
// refused, and again only when control went back again after it fit. An own
// beat refused for another reason is logged as before.
func TestARunnerSaysOnceThatControlIsOlder(t *testing.T) {
	for _, unmarked := range []bool{false, true} { // true: a control before 0.7.2
		p := &oldPlane{why: refusal077, guide: guide077, unmarked: unmarked}
		srv := httptest.NewServer(p)
		defer srv.Close()
		var said, logged []string
		r := &Runner{started: true, token: "tok", cfg: Config{Engine: &run.Engine{}, Queue: srv.URL, HTTP: srv.Client(), Version: "0.7.8",
			Say:  func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) },
			Logf: func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }}}
		beats := func(ok bool) {
			t.Helper()
			for range 3 {
				r.ask = true // a report is owed, so each beat is sent
				if got, st := r.beat(context.Background()); got != ok || !ok && st != http.StatusBadRequest {
					t.Fatalf("beat answered %v %d, want %v", got, st, ok)
				}
			}
		}
		line := "control at " + srv.URL + " is AgentBus 0.7.7, older than this one (0.7.8): upgrade control first. This runner waits, and goes on by itself then"
		beats(false)
		if len(said) != 1 || said[0] != line || len(logged) != 1 || logged[0] != line || p.guides.Load() != 1 {
			t.Fatalf("unmarked %v: said %q, logged %q, %d reads of the guide; want the line once", unmarked, said, logged, p.guides.Load())
		}
		p.fits.Store(true)
		beats(true)
		p.fits.Store(false)
		beats(false)
		if len(said) != 2 || len(logged) != 2 {
			t.Fatalf("control went back twice: said %q, logged %q", said, logged)
		}
		if unmarked {
			continue
		}
		p.fits.Store(true)
		beats(true)
		p.fits.Store(false)
		p.why = "generation must be 0 or more, and 1 or more with capabilities"
		beats(false)
		if len(said) != 2 || len(logged) != 5 || logged[4] != "runner.report_failed status=400" {
			t.Fatalf("another 400: said %q, logged %q", said, logged)
		}
		if p.why = newerRefusal(); r.olderControl(context.Background(), 400, "", p.why) != nil {
			t.Error("a control of a newer protocol was read as older")
		}
	}
}
