package api

// Mail from a turn token: the tree rule (inBranch) decides which sessions it
// may address, the same rule a turn's work for a session is asked. A key
// keeps its own reach.

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// turnMailEnv is an API over seedReach's record, with a Copy turn of s_asker
// (token tok-copy) and a Direct turn of s_d (tok-direct) to send with.
func turnMailEnv(t *testing.T) *env {
	t.Helper()
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	seedReach(t, st)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, ids.OwnerID(st.Owner()))
	if err != nil {
		t.Fatal(err)
	}
	grants := map[string]run.Grant{
		"tok-copy":   {Session: "s_asker", Turn: "t_copy", Root: "s_asker"},
		"tok-direct": {Session: "s_d", Turn: "t_direct", Root: "s_d"},
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Keys: keysOf(token), Participants: q, Queue: q, Port: port,
		BaseURL: "http://127.0.0.1:" + port, Settings: db, RunnerTokens: fakeTurns(st, grants)})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close(); db.Close() })
	return &env{srv: srv, api: a, store: st, port: port}
}

// A turn's mail to a session is admitted by the tree rule: its own session
// and one its session opened, not a sibling in its workspace, and for a
// Direct turn not a session outside its branch. A key reaches the session
// the Direct turn could not.
func TestMailFromTurnAsksTheTreeRule(t *testing.T) {
	t.Parallel()
	e := turnMailEnv(t)
	for _, c := range []struct {
		name, cred, to string
		want           int
	}{
		{"copy turn: its own session", "tok-copy", "s_asker", http.StatusCreated},
		{"copy turn: a session its session opened", "tok-copy", "s_mine", http.StatusCreated},
		{"copy turn: a sibling in its workspace", "tok-copy", "s_sib", http.StatusForbidden},
		{"direct turn: its own session", "tok-direct", "s_d", http.StatusCreated},
		{"direct turn: a session outside its branch", "tok-direct", "s_e", http.StatusForbidden},
		{"key: the session the direct turn could not reach", token, "s_e", http.StatusCreated},
	} {
		code, raw := postMail(t, e, c.cred, `{"to":"`+c.to+`","body":"hello"}`)
		if code != c.want {
			t.Errorf("%s: %d %s; want %d", c.name, code, raw, c.want)
		}
		if c.want == http.StatusForbidden && !strings.Contains(raw, mailBranchRefused) {
			t.Errorf("%s: %s; want %q", c.name, raw, mailBranchRefused)
		}
	}
}
