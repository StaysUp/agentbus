package runner

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/staysup/agentbus/store"
)

// timeoutErr is a transport's error for a request whose time ran out, as
// http.Client's Timeout makes one.
type timeoutErr struct{}

func (timeoutErr) Error() string {
	return "timeout awaiting response headers with a header quoted: secret"
}
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

type failing struct{ err error }

func (f failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// A trim that keeps a turn because control gave no usable answer names why
// in fixed wording: a timeout, a refused connection, a reply it could not
// read. It said "control could not be asked" for all of them, and a turn
// kept for a slow control read as one kept for an absent one (2026-12-16).
func TestAskFailedNamesWhy(t *testing.T) {
	garbled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer garbled.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedURL := "http://" + closed.Addr().String()
	closed.Close()
	stopped, cancel := context.WithCancel(context.Background())
	cancel()

	for _, c := range []struct {
		name   string
		ctx    context.Context
		client *http.Client
		url    string
		want   string
	}{
		{"timed out", context.Background(), &http.Client{Transport: failing{timeoutErr{}}}, "http://control.invalid", "control did not answer in time"},
		{"no connection made", context.Background(), &http.Client{Transport: failing{&net.OpError{Op: "dial", Net: "tcp", Err: timeoutErr{}}}}, "http://control.invalid", "control could not be reached"},
		{"refused", context.Background(), http.DefaultClient, refusedURL, "control refused the connection"},
		{"unreadable", context.Background(), http.DefaultClient, garbled.URL, "control's reply could not be read"},
		{"stopped", stopped, http.DefaultClient, garbled.URL, "the runner stopped waiting for control"},
	} {
		var lacking store.Lacking
		_, err := callErr(c.ctx, c.client, c.url+"/api/v0/runner/record/held", "token", struct{}{}, &lacking, nil)
		if err == nil {
			t.Fatalf("%s: no error", c.name)
		}
		if got := askFailed(err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A reply to the held question that is empty, or not a Lacking, is no
// answer: the turn is kept, never read as one control lacks nothing of. A
// check control stopped once answered an empty 200 (Fable
// t_7de2f8c9c8e28cc5 P1).
func TestHeldTakesNoEmptyReplyAsHeld(t *testing.T) {
	for _, reply := range []string{"", "null x", "[1]", "null", "{}", `{"error":"x"}`, `{"events":null}`, `{"checked":0}`, `{"checked":2}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(reply))
		}))
		r := &Runner{cfg: Config{Queue: srv.URL}, short: http.DefaultClient}
		ok, why := r.held(context.Background(), "s", "t", store.TurnHolding{Events: []store.HeldEvent{{ID: "e", Kind: "turn.started"}}})
		srv.Close()
		if ok || why != "control's reply could not be read" {
			t.Errorf("reply %q: held %v, %q; want kept, the reply unreadable", reply, ok, why)
		}
	}
}
