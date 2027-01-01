package api

import (
	"net/http"
	"strings"
	"testing"
)

// join asks to join as agentbus join does, with a code and no token.
func (e *env) join(t *testing.T, code string, set func(*http.Request)) (*http.Response, string) {
	t.Helper()
	r, err := http.NewRequest("POST", e.srv.URL+RunnerJoinPath, strings.NewReader(
		`{"name":"laptop","protocol":26,"capabilities":{"machine":"`+newBox+`"},"join_code":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	if set != nil {
		set(r)
	}
	return do(t, r)
}

// A machine's request to join is taken only from a program, and only as
// application/json: no web page can add a machine or read its token, one on
// this service's own address included, and a request refused so uses no code up.
// Its reply carries no Access-Control-Allow-Origin, and no preflight for it is
// answered.
func TestRunnerJoinRefusesOtherOrigins(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	code := joinCodeAs(t, e, token, "")
	for _, c := range []struct {
		what string
		set  func(*http.Request)
		want int
	}{
		{"another origin", func(r *http.Request) { r.Header.Set("Origin", "https://example.com") }, http.StatusForbidden},
		{"a cross-site fetch", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden},
		{"a null origin", func(r *http.Request) { r.Header.Set("Origin", "null") }, http.StatusForbidden},
		// A page whose origin names this service's own address: a host name
		// that resolves here passes any check of Origin against Host.
		{"a page on this address", func(r *http.Request) { r.Header.Set("Origin", "http://"+r.Host) }, http.StatusForbidden},
		{"a same-origin fetch", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") }, http.StatusForbidden},
		{"a form post", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, http.StatusUnsupportedMediaType},
		{"plain text", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, http.StatusUnsupportedMediaType},
		{"no content type", func(r *http.Request) { r.Header.Del("Content-Type") }, http.StatusUnsupportedMediaType},
	} {
		resp, raw := e.join(t, code, c.set)
		if resp.StatusCode != c.want {
			t.Errorf("%s: %d %s, want %d", c.what, resp.StatusCode, raw, c.want)
		}
		if v := resp.Header.Get("Access-Control-Allow-Origin"); v != "" {
			t.Errorf("%s: Access-Control-Allow-Origin %q", c.what, v)
		}
	}
	if n := len(machinesOf(t, e).Runners); n != 0 {
		t.Fatalf("machines after refused requests: %d", n)
	}
	// Which control this is, a page may not read either.
	which, _ := http.NewRequest("GET", e.srv.URL+RunnerJoinPath, nil)
	if resp, raw := do(t, which); resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("which control this is: %d %s", resp.StatusCode, raw)
	}
	which.Header.Set("Origin", "https://example.com")
	if resp, _ := do(t, which); resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("which control this is, asked by a page: %d", resp.StatusCode)
	}
	pre, _ := http.NewRequest("OPTIONS", e.srv.URL+RunnerJoinPath, nil)
	pre.Header.Set("Origin", "https://example.com")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	if resp, _ := do(t, pre); resp.StatusCode/100 == 2 || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("a preflight: %d, allow-origin %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	// agentbus join itself: no Origin, application/json.
	resp, raw := e.join(t, code, nil)
	if resp.StatusCode != http.StatusCreated || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("agentbus join: %d %s, allow-origin %q", resp.StatusCode, raw, resp.Header.Get("Access-Control-Allow-Origin"))
	}
}
