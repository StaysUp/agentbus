package blobs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// CutTransport answers every call 200 with its headers, then cuts the body
// part way, as a connection that drops mid-reply does.
type CutTransport struct{}

func (CutTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		r.Body.Close()
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(io.MultiReader(strings.NewReader(`{"missing":["`), errReader{})), Request: r}, nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A reply cut after its headers is no answer: the caller sends again, as for
// a control that did not answer (review t_f1724c4b98986fcb P1: it was another
// error, and a turn ended finished with no changeset).
func TestCutReplyIsUnreachable(t *testing.T) {
	c := Client{URL: "http://control", Token: "t", HTTP: &http.Client{Transport: CutTransport{}}}
	_, err := c.Missing(context.Background(), []string{strings.Repeat("a", 64)})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a cut reply: %v, want ErrUnreachable", err)
	}
}

// A request cut off on its way got no answer either: control says so with a
// 408 (package jobs, whole), so a turn's end tries again. Any other refusal is
// control's answer.
func TestCutRequestIsUnreachable(t *testing.T) {
	for status, unreachable := range map[int]bool{http.StatusRequestTimeout: true, http.StatusBadRequest: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		_, err := Client{URL: srv.URL, HTTP: srv.Client()}.Missing(context.Background(), []string{"h"})
		srv.Close()
		if err == nil || errors.Is(err, ErrUnreachable) != unreachable {
			t.Errorf("answered %d: %v, want ErrUnreachable %v", status, err, unreachable)
		}
	}
}
