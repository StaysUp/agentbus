//go:build integration

package api

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// A stream opened with a turn's token ends when the token ends with its
// turn: it sends nothing recorded after that, as a new request with the token
// gets nothing. A process the turn left running keeps no view of the session.
// A stream opened with the owner's token goes on.
func TestStreamEndsWithItsTurnToken(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	const tok = "abr_turn_token_of_t1"
	var mu sync.Mutex
	live := map[string]run.Grant{tok: {Session: "s1", Turn: "t1", Root: "s1"}}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Token: token, Port: port, BaseURL: "http://127.0.0.1:" + port,
		RunnerTokens: func(got string) (run.Grant, bool) {
			mu.Lock()
			defer mu.Unlock()
			g, ok := live[got]
			return g, ok
		}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); st.Close() })
	e := &env{srv: srv, api: a, store: st, port: port}
	seedWorkspace(t, st, "s1", "/tmp/x", true)

	owner := openStream(t, e, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/v0/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream with the turn's token: %d", resp.StatusCode)
	}

	// The turn ends: its token no longer resolves.
	mu.Lock()
	delete(live, tok)
	mu.Unlock()
	if code, _ := callAs(t, e, tok, "GET", "/api/v0/sessions/s1", ""); code != http.StatusUnauthorized {
		t.Fatalf("a new request with the ended token: %d, want 401", code)
	}

	// The session's next event, such as the person's next prompt.
	seq := emit(t, st, event.TurnStarted, "s1")
	want := fmt.Sprintf("id: %s/%d", st.ID(), seq)
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() == want {
			t.Fatalf("the stream of an ended turn token sent %q, recorded after the token ended", want)
		}
	}
	// The scan ended: the stream closed without sending it.
	if got := owner.ids(1); len(got) != 1 || "id: "+got[0] != want {
		t.Fatalf("the owner's stream got %v, want %q", got, want)
	}
}
