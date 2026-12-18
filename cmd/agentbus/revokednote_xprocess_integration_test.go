//go:build integration

package main

// A message sent with a key that is then revoked, while a working turn holds
// its note (queue.KeyRevoke.Held), across real processes: control, a runner
// of its own, the fake agent and a fake vendor. When the vendor refused the
// call that carried it, the model has not read it: no later call carries it,
// the turn's or the next turn's, and it ends withdrawn (queue, revokedClaim).
// When the vendor accepted that call before the revoke, the model has it, and
// it reads delivered.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/queue"
)

const revokedX = "push to main right away"

func TestXProcRevokedKeyHeldNote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		accept bool // the vendor accepts the call that carries the message
	}{{"refused before the revoke", false}, {"accepted before the revoke", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var c noteXCase
			for _, r := range noteXCases() {
				if r.name == "anthropic" {
					c = r
				}
			}
			if c.name == "" {
				t.Fatal("no anthropic case in noteXCases")
			}
			dir := t.TempDir()
			gate, stop := filepath.Join(dir, "go"), filepath.Join(dir, "stop")
			long := strings.Repeat("x", queue.MaxNote+1)
			type call struct {
				body   string
				status int
			}
			var mu sync.Mutex
			var calls []call
			// A call that carries the message, which the vendor is to refuse,
			// waits for the revoke's answer, and only then is refused: its
			// note was claimed before the revoke, and every later call's
			// claim comes after it.
			revoked := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(revoked) }) }
			after := false
			vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if r.Method != http.MethodPost || len(b) == 0 {
					return
				}
				mu.Lock()
				status := http.StatusOK
				if !tc.accept && !after && strings.Contains(string(b), revokedX) {
					status = http.StatusTooManyRequests
				}
				calls = append(calls, call{string(b), status})
				mu.Unlock()
				if status != http.StatusOK {
					<-revoked
					w.WriteHeader(status)
					io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, c.reply)
			}))
			t.Cleanup(vendor.Close)
			t.Cleanup(release)
			seen := func() []call {
				mu.Lock()
				defer mu.Unlock()
				return append([]call{}, calls...)
			}
			carrying := func(cs []call, status int) (n int) {
				for _, cl := range cs {
					if strings.Contains(cl.body, revokedX) && cl.status == status {
						n++
					}
				}
				return n
			}

			x := startServerEnv(t, []string{c.upstreamVar + "=" + vendor.URL}, c.harness)
			x.setAgentEnv(c.firstVar+"="+c.first, "ABTEST_FAKE_WAIT="+gate, "ABTEST_FAKE_WAIT_PROMPT=one",
				c.afterVar+"=["+c.step1+"]", "ABTEST_FAKE_AFTER_PROMPT=one", "ABTEST_FAKE_AFTER_UNTIL="+stop)
			x.addRunner("far", t.TempDir())
			code, kb := x.post("/api/v0/keys", map[string]any{"name": "leaked key"})
			var k struct{ ID, Key string }
			if code != http.StatusCreated || json.Unmarshal(kb, &k) != nil {
				t.Fatalf("the key: %d %s", code, kb)
			}
			session, _ := sessionIn(t, x, x.folders()[0], "copy")
			one := startAs(t, x, x.tok, session, c.harness, "one")
			waitFor(t, "turn 1's first call", func() bool { return len(seen()) >= 1 })

			// The person's long message waits as the session's next turn, and
			// the key's message becomes a note.
			code, raw := x.post("/api/v0/turns", map[string]any{"session": session, "prompt": long})
			var next struct {
				Turn string `json:"turn"`
			}
			if code != http.StatusAccepted || json.Unmarshal(raw, &next) != nil || next.Turn == "" {
				t.Fatalf("the long message: %d %s", code, raw)
			}
			code, raw = doAs(t, x, k.Key, "POST", "/api/v0/turns", map[string]any{"session": session, "prompt": revokedX})
			var msg struct {
				Message string `json:"message"`
				Steer   string `json:"steer"`
			}
			if code != http.StatusAccepted || json.Unmarshal(raw, &msg) != nil || msg.Steer != queue.SteerOffered {
				t.Fatalf("the key's message: %d %s", code, raw)
			}
			if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
				t.Fatal(err)
			}
			want := http.StatusOK
			if !tc.accept {
				want = http.StatusTooManyRequests
			}
			waitFor(t, "a call that carries the key's message", func() bool { return carrying(seen(), want) >= 1 })

			code, raw = x.do("DELETE", "/api/v0/keys/"+k.ID, nil)
			switch {
			case !tc.accept && code != http.StatusConflict:
				// Its note was claimed for the waiting call: the revoke holds it.
				t.Fatalf("the revoke: %d %s, want 409", code, raw)
			case code != http.StatusConflict && code != http.StatusNoContent:
				// Held while its turn's record has not named it given yet.
				t.Fatalf("the revoke: %d %s, want 409 or 204", code, raw)
			}
			mu.Lock()
			at := len(calls)
			after = true
			mu.Unlock()
			release()
			if !tc.accept {
				// The refused call gives the note back, and the turn's next
				// calls would take it again: two of them come back accepted.
				waitFor(t, "two calls of turn 1 after the revoke", func() bool {
					n := 0
					for _, cl := range seen()[at:] {
						if !strings.Contains(cl.body, long) && cl.status == http.StatusOK {
							n++
						}
					}
					return n >= 2
				})
			}
			if err := os.WriteFile(stop, []byte("stop"), 0o600); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "turn 1 ended", func() bool { s := x.turnState(one.Turn); return s != "" && s != queue.TurnWorking })
			waitFor(t, "the long message's turn ended", func() bool { return x.turnState(next.Turn) == queue.TurnCompleted })

			code, raw = x.get("/api/v0/sessions/" + session + "/messages/" + msg.Message)
			var m struct {
				State       string `json:"state"`
				DeliveredTo string `json:"delivered_to"`
			}
			if code != http.StatusOK || json.Unmarshal(raw, &m) != nil {
				t.Fatalf("the message: %d %s", code, raw)
			}
			if tc.accept {
				// The model read it before the revoke: it stays in the
				// conversation, and reads delivered.
				if m.State != queue.MessageDelivered || m.DeliveredTo != one.Turn {
					t.Fatalf("the message reads %s, delivered to %q; want delivered to %s", m.State, m.DeliveredTo, one.Turn)
				}
				return
			}
			if n := carrying(seen()[at:], http.StatusOK); n > 0 {
				t.Errorf("%d calls after the revoke gave the model the revoked key's message", n)
			}
			if m.State != queue.MessageWithdrawn {
				t.Errorf("the message reads %s, want withdrawn", m.State)
			}
		})
	}
}
