package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/staysup/agentbus/event"
)

// lastResponded is the last event mem holds, a model.responded.
func lastResponded(t *testing.T, mem *event.Memory) event.Event {
	t.Helper()
	evs := waitFor(t, mem, 2)
	last := evs[len(evs)-1]
	if last.Kind != event.ModelResponded {
		t.Fatalf("last event %+v, want model.responded", last)
	}
	return last
}

// The cost cap reads a call as free only when the gateway itself marks it
// unsent (event.Event Unsent), never from the error text, which can be a
// vendor's own (reviews of #315).
func TestUnsentIsMarkedOnACallNoVendorGot(t *testing.T) {
	// A failed dial.
	down := httptest.NewServer(http.NotFoundHandler())
	addr := down.URL
	down.Close()
	srv, _, mem, _ := relayFor(t, addr, nil)
	relayedPost(t, srv.URL).Body.Close()
	if e := lastResponded(t, mem); e.Error != Unreached || !e.Unsent {
		t.Errorf("failed dial %+v, want Unsent", e)
	}

	// A refusal control gives in the vendor's place, as for a credential it
	// cannot read.
	called := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer upstream.Close()
	srv, _, mem, _ = relayFor(t, upstream.URL, &Refusal{Status: http.StatusForbidden, ContentType: "application/json",
		Body: []byte(`{"error":"control could not read its credentials"}`)})
	relayedPost(t, srv.URL).Body.Close()
	if e := lastResponded(t, mem); called || !e.Unsent {
		t.Errorf("credential refusal %+v, vendor called %t, want Unsent and not called", e, called)
	}
}

// A reply the vendor sent is not unsent, whatever its text says: a vendor
// error reply, one whose message is the gateway's own wording, and a
// completed reply without usage.
func TestUnsentIsNotMarkedOnAVendorReply(t *testing.T) {
	for name, reply := range map[string]struct {
		status int
		body   string
	}{
		"error reply":           {529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`},
		"error text of ours":    {502, `{"type":"error","error":{"type":"api_error","message":"` + Unreached + `"}}`},
		"completed, no usage":   {200, `{"type":"message","content":[{"type":"text","text":"hi"}]}`},
		"request cut, vendor's": {400, `{"type":"error","error":{"type":"invalid_request_error","message":"` + RequestCut + `"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(reply.status)
				io.WriteString(w, reply.body)
			}))
			defer upstream.Close()
			srv, _, mem, _ := relayFor(t, upstream.URL, nil)
			resp := relayedPost(t, srv.URL)
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if e := lastResponded(t, mem); e.Unsent {
				t.Errorf("a vendor's reply %+v is marked Unsent", e)
			}
		})
	}
}
