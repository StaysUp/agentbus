package blobs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A status control did not send, such as a proxy's 404 while control
// restarts, is no answer from control when the client is told how to tell
// (Client.Answered): never "no such blob", nor a refusal that ends a turn's
// send. Control's own 404 still means the blob is not there.
func TestAStatusControlDidNotSendIsNoAnswer(t *testing.T) {
	const mark = "X-Test-Control"
	var marked bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if marked {
			w.Header().Set(mark, "1")
		}
		http.Error(w, "404 page not found", http.StatusNotFound)
	}))
	defer srv.Close()
	c := Client{URL: srv.URL, Token: "t", Answered: func(h http.Header) bool { return h.Get(mark) != "" }}
	h := strings.Repeat("a", 64)
	ctx := context.Background()
	if _, err := c.Open(ctx, h); !errors.Is(err, ErrUnreachable) {
		t.Errorf("open on a proxy's 404: %v, want ErrUnreachable", err)
	}
	if _, err := c.Missing(ctx, []string{h}); !errors.Is(err, ErrUnreachable) {
		t.Errorf("missing on a proxy's 404: %v, want ErrUnreachable", err)
	}
	if err := c.Put(ctx, h, strings.NewReader("x")); !errors.Is(err, ErrUnreachable) {
		t.Errorf("put on a proxy's 404: %v, want ErrUnreachable", err)
	}
	marked = true
	if _, err := c.Open(ctx, h); !errors.Is(err, ErrNotFound) {
		t.Errorf("open on control's own 404: %v, want ErrNotFound", err)
	}
}
