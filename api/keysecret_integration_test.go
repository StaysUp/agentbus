//go:build integration

package api

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// An event stream open with a key's old secret closes once the secret is
// replaced, and sends nothing recorded since. The one of a cockpit sign-in of
// the key goes on.
func TestReplaceKeySecretClosesItsStream(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	k := makeKeyAs(t, e, token, "k")
	open := func(tok string) *bufio.Scanner {
		t.Helper()
		req := e.req(t, "GET", "/api/v0/events", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("open stream: %v %v", resp, err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 1<<20)
		return sc
	}
	tell := func(kind string) {
		t.Helper()
		if _, _, err := e.store.Append(event.Event{ID: "evt_" + kind, Kind: event.RunnerGone, Time: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	reads := func(sc *bufio.Scanner, kind string) bool {
		for sc.Scan() {
			if strings.Contains(sc.Text(), toldID("evt_"+kind)) {
				return true
			}
		}
		return false
	}
	old, browser := open(k.Key), open(signInWith(t, e, k.Key))
	tell("x.before")
	if !reads(old, "x.before") || !reads(browser, "x.before") {
		t.Fatalf("a stream ended before the replace: %v %v", old.Err(), browser.Err())
	}
	replaceSecret(t, e, k.Key, k.ID)
	tell("x.after")
	if reads(old, "x.after") {
		t.Error("the old secret's stream got an event recorded after the replace")
	} else if err := old.Err(); err != nil {
		t.Errorf("the old secret's stream broke, and was not closed: %v", err)
	}
	if !reads(browser, "x.after") {
		t.Errorf("the sign-in's stream ended: %v", browser.Err())
	}
}
