package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/event"
)

// What the person reads at the add, what an agent reads at a later call and
// what is recorded each say how the service refused, with the service's
// status in the event and none of its words anywhere. The add keeps
// "nothing was added", which a cockpit reads as safe to try again. Before
// 2026-12-23 a refused token read as a service not reached.
func TestIntegrationSaysHowTheServiceRefused(t *testing.T) {
	const words = "SERVICEWORDS"
	for _, c := range []struct {
		name   string
		status int // 0 drops the connection
		want   string
	}{
		{"token refused", 401, "the integration's service refused the token (401)"},
		{"request refused", 403, "the integration's service refused the request (403)"},
		{"no answer", 0, "the integration's service could not be reached: no answer came from it"},
		{"not read", 500, "the integration's service answered in a way AgentBus does not read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, f := integrationEnv(t)
			var refuse atomic.Bool
			refuse.Store(true)
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !refuse.Load() {
					f.srv.Config.Handler.ServeHTTP(w, r)
					return
				}
				if c.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Www-Authenticate", words)
				w.WriteHeader(c.status)
				io.WriteString(w, words+" "+r.Header.Get("Authorization"))
			}))
			defer front.Close()
			completed := func(what string) {
				t.Helper()
				evs := intEvents(t, e, event.IntegrationCompleted)
				last := evs[len(evs)-1]
				if last.Status != c.status || !strings.HasPrefix(last.Error, c.want) || strings.Contains(last.Error, words) {
					t.Errorf("%s recorded status %d, error %q", what, last.Status, last.Error)
				}
			}
			clean := func(what, raw string) {
				t.Helper()
				if strings.Contains(raw, words) || strings.Contains(raw, intMarked) {
					t.Errorf("%s holds the service's words", what)
				}
			}

			code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, front.URL))
			if code != http.StatusBadGateway || !strings.Contains(raw, "nothing was added: "+c.want) {
				t.Errorf("the add: %d %s", code, raw)
			}
			clean("the add", raw)
			completed("the add")

			refuse.Store(false)
			if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, front.URL)); code != http.StatusCreated {
				t.Fatalf("the add tried again: %d %s", code, raw)
			}
			refuse.Store(true)
			_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gh_get_me","arguments":{}}}`)
			var text string
			if parts, _ := dig(v, "result", "content").([]any); len(parts) == 1 {
				text, _ = dig(parts[0], "text").(string)
			}
			if dig(v, "result", "isError") != true || !strings.Contains(text, "did not complete: "+c.want) {
				t.Errorf("the agent's call: %v", v)
			}
			clean("the agent's call", text)
			completed("the agent's call")
		})
	}
}
