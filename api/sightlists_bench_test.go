package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// The lists on a control with 20,000 sessions and 200 keys, each session of one
// turn and of one of the keys: asked with the root key, which sees them all, and
// with one of the 200, which sees its own hundred.
func BenchmarkListsOfManyKeys(b *testing.B) {
	const sessions, keys = 20000, 199 // and the root, MaxKeys in all
	dir := b.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		b.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { q.Close(); st.Close() })
	root, err := q.CreateKey(queue.DefaultTeam, "root", policy.Root(), nil, HashOf(token), time.Now())
	if err != nil {
		b.Fatal(err)
	}
	ks := queueKeys{q, root.ID}
	var made []string
	for i := range keys - 1 {
		k, err := q.CreateKey(queue.DefaultTeam, fmt.Sprintf("k%d", i), policy.Spec{}, queue.PersonBy(queue.Cause{}, ks.first, "", ""), HashOf(fmt.Sprintf("tok%d", i)), time.Now())
		if err != nil {
			b.Fatal(err)
		}
		made = append(made, k.ID)
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cost, done, code := 0.01, true, 0
	var batch []event.Event
	for i := range sessions {
		s, t, key := fmt.Sprintf("s_%05d", i), fmt.Sprintf("t_%05d", i), made[i%len(made)]
		for n, e := range []event.Event{
			{Kind: event.SessionCreated, Session: s, Workspace: s, Owners: []string{key}},
			{Kind: event.TurnStarted, Session: s, Turn: t, Text: "do it", Harness: "claude", Workspace: s, KeyID: key},
			{Kind: event.RunStarted, Session: s, Turn: t, Hold: "h_" + t, Harness: "claude"},
			{Kind: event.ModelResponded, Session: s, Turn: t, Usage: &event.Usage{InputTokens: 10, OutputTokens: 2}, CostUSD: &cost, CostComplete: &done, KeyID: key},
			{Kind: event.RunEnded, Session: s, Turn: t, Hold: "h_" + t, ExitCode: &code},
		} {
			e.ID, e.Time = fmt.Sprintf("e-%d-%d", i, n), t0.Add(time.Duration(i)*time.Second)
			batch = append(batch, e)
		}
		if len(batch) >= 5000 {
			if _, err := st.AppendOnceAll(batch); err != nil {
				b.Fatal(err)
			}
			batch = batch[:0]
		}
	}
	a, err := New(Config{Store: st, Keys: ks, Port: "1", BaseURL: "http://127.0.0.1:1", Queue: q})
	if err != nil {
		b.Fatal(err)
	}
	get := func(b *testing.B, bearer, path string) {
		r := httptest.NewRequest("GET", "http://127.0.0.1:1"+path, nil)
		r.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		if a.ServeHTTP(w, r); w.Code != http.StatusOK {
			b.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, who := range []struct{ name, bearer string }{{"root", token}, {"child", "tok7"}} {
		for _, path := range []string{"/api/v0/sessions?limit=100", "/api/v0/turns?limit=100", "/api/v0/costs?by=session&limit=100", "/api/v0/workspaces"} {
			get(b, who.bearer, path) // the first fold
			b.Run(who.name+path, func(b *testing.B) {
				for range b.N {
					get(b, who.bearer, path)
				}
			})
		}
	}
}
