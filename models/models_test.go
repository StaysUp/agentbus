package models

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A fake key: no one's credential.
const fakeKey = "fake-list-models-key-0000111122223333"

// fakeVendor answers each path from replies, and keeps each request's path,
// query and the headers that carry a key.
type fakeVendor struct {
	*httptest.Server
	seen []string
}

func newFake(t *testing.T, replies map[string]string) *fakeVendor {
	f := &fakeVendor{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.seen = append(f.seen, r.URL.Path+"?"+r.URL.RawQuery+" auth="+r.Header.Get("Authorization"))
		b, ok := replies[r.URL.Path+"?"+r.URL.RawQuery]
		if !ok {
			b, ok = replies[r.URL.Path]
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(b, "status:") {
			code := map[string]int{"status:401": 401, "status:500": 500}[b]
			w.WriteHeader(code)
			w.Write([]byte(`{"error":{"message":"the key ` + fakeKey + ` is wrong"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(b))
	}))
	t.Cleanup(f.Close)
	return f
}

func ids(ms []Model) string {
	var s []string
	for _, m := range ms {
		if m.Label != "" {
			s = append(s, m.ID+"="+m.Label)
		} else {
			s = append(s, m.ID)
		}
	}
	return strings.Join(s, ",")
}

// withKey is a Do that puts key in header (a bearer when header is
// Authorization), as the caller's secret store does; no key, none.
func withKey(c *http.Client, header, key string) Do {
	return func(r *http.Request) (*http.Response, error) {
		switch {
		case key == "":
		case header == "Authorization":
			r.Header.Set(header, "Bearer "+key)
		default:
			r.Header.Set(header, key)
		}
		return c.Do(r)
	}
}

func TestOpenRouterWithAndWithoutKey(t *testing.T) {
	f := newFake(t, map[string]string{"/api/v1/models": `{"data":[{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek: V4.1 Flash"}]}`})
	for _, key := range []string{fakeKey, ""} {
		ms, err := OpenRouter(context.Background(), withKey(f.Client(), "Authorization", key), f.URL+"/api")
		if err != nil || ids(ms) != "deepseek/deepseek-v4.1-flash=DeepSeek: V4.1 Flash" {
			t.Fatalf("%s %v", ids(ms), err)
		}
	}
	if !strings.Contains(f.seen[0], "auth=Bearer "+fakeKey) || !strings.HasSuffix(f.seen[1], "auth=") {
		t.Fatalf("headers: %v", f.seen)
	}
}

// A refused key, a vendor that fails, and a reply that is not the list give
// fixed words: never the vendor's body, which can quote the key.
func TestErrorsAreFixedWords(t *testing.T) {
	for reply, want := range map[string]error{"status:401": ErrRefused, "status:500": ErrUnreachable, "not json": ErrUnreadable} {
		f := newFake(t, map[string]string{"/api/v1/models": reply})
		_, err := OpenRouter(context.Background(), withKey(f.Client(), "Authorization", fakeKey), f.URL+"/api")
		if !errors.Is(err, want) || strings.Contains(err.Error(), fakeKey) {
			t.Fatalf("%s: %v", reply, err)
		}
	}
	if _, err := OpenRouter(context.Background(), withKey(http.DefaultClient, "Authorization", fakeKey), "http://127.0.0.1:1"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("unreachable: %v", err)
	}
}

// Only "id<TAB>label" lines are read from a harness's own listing.
func TestLines(t *testing.T) {
	out := "Signed in as someone@example.com\n\ngemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)\r\ngemini-4-argon-medium\tGemini 4 Argon\n" +
		"no tab here\n\tno id\nbad id\tx\ngemini-4-argon-medium\tagain\n"
	if got := ids(Lines([]byte(out))); got != "gemini-3.8-flash-medium=Gemini 3.8 Flash (Medium),gemini-4-argon-medium=Gemini 4 Argon" {
		t.Fatalf("%s", got)
	}
}

func TestCacheFetchesHourlyOrOnDemand(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	c := &Cache{Now: func() time.Time { return now }}
	calls := 0
	var fail error
	fetch := func() ([]Model, error) {
		calls++
		if fail != nil {
			return nil, fail
		}
		return []Model{{ID: "m" + string(rune('0'+calls))}}, nil
	}
	l := c.Get("api/claude", FromAPI, false, fetch)
	if calls != 1 || ids(l.Models) != "m1" || l.FetchedAt == nil || !l.FetchedAt.Equal(now) || l.Source != FromAPI {
		t.Fatalf("first: %+v", l)
	}
	now = now.Add(59 * time.Minute)
	if l = c.Get("api/claude", FromAPI, false, fetch); calls != 1 || ids(l.Models) != "m1" {
		t.Fatalf("within the hour: %d %+v", calls, l)
	}
	if l = c.Get("api/claude", FromAPI, true, fetch); calls != 2 || ids(l.Models) != "m2" {
		t.Fatalf("on demand: %d %+v", calls, l)
	}
	now = now.Add(MaxAge)
	fail = ErrUnreachable
	if l = c.Get("api/claude", FromAPI, false, fetch); calls != 3 || ids(l.Models) != "m2" || l.Error != ErrUnreachable.Error() {
		t.Fatalf("a failed fetch keeps the list: %+v", l)
	}
	c.Forget("api/")
	if l = c.Get("api/claude", FromAPI, false, fetch); calls != 4 || len(l.Models) != 0 || l.FetchedAt != nil || l.Error == "" {
		t.Fatalf("forgotten, failing: %+v", l)
	}
	fail = nil
	if l = c.Get("api/claude", FromAPI, false, fetch); calls != 5 || ids(l.Models) != "m5" {
		t.Fatalf("a failed first fetch is tried again: %+v", l)
	}
}

// Anthropic's and the Gemini API's lists are read page by page, with the
// key in the header each vendor reads and never in the query; the Gemini
// list keeps only models that take generateContent, without "models/".
func TestVendorListsFollowPages(t *testing.T) {
	var seen []string
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery+" x-api-key="+r.Header.Get("X-Api-Key")+" goog="+r.Header.Get("X-Goog-Api-Key"))
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/v1/models" && q.Get("after_id") == "" && q.Get("lifecycle[]") == "active":
			w.Write([]byte(`{"data":[{"id":"claude-a","display_name":"A","lifecycle":"active"},{"id":"claude-old","lifecycle":"deprecated"}],"has_more":true,"last_id":"claude-a"}`))
		case r.URL.Path == "/v1/models" && q.Get("after_id") == "claude-a" && q.Get("lifecycle[]") == "active":
			w.Write([]byte(`{"data":[{"id":"claude-b","lifecycle":"active"},{"id":"claude-retired","lifecycle":"retired"}],"has_more":false,"last_id":"claude-b"}`))
		case r.URL.Path == "/v1beta/models" && q.Get("pageToken") == "":
			w.Write([]byte(`{"models":[{"name":"models/gemini-a","supportedGenerationMethods":["generateContent"]}],"nextPageToken":"p2"}`))
		case r.URL.Path == "/v1beta/models" && q.Get("pageToken") == "p2":
			w.Write([]byte(`{"models":[{"name":"models/embed-b","supportedGenerationMethods":["embedContent"]},{"name":"models/gemini-c","displayName":"C","supportedGenerationMethods":["generateContent"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer f.Close()
	ms, err := Anthropic(context.Background(), withKey(f.Client(), "X-Api-Key", fakeKey), f.URL)
	if err != nil || len(ms) != 2 || ms[0].ID != "claude-a" || ms[0].Label != "A" || ms[1].ID != "claude-b" {
		t.Fatalf("anthropic: %v %v", ms, err)
	}
	if !strings.Contains(seen[0], "lifecycle%5B%5D=active") {
		t.Fatalf("Anthropic request did not ask for active models: %v", seen)
	}
	ms, err = Gemini(context.Background(), withKey(f.Client(), "X-Goog-Api-Key", fakeKey), f.URL)
	if err != nil || len(ms) != 2 || ms[0].ID != "gemini-a" || ms[1].ID != "gemini-c" || ms[1].Label != "C" {
		t.Fatalf("gemini: %v %v", ms, err)
	}
	for _, s := range seen {
		if strings.Contains(s, "?"+fakeKey) || strings.Contains(s, "key="+fakeKey+"&") || (!strings.Contains(s, "x-api-key="+fakeKey) && !strings.Contains(s, "goog="+fakeKey)) {
			t.Errorf("call %s", s)
		}
	}
	if len(seen) != 4 {
		t.Errorf("calls %v", seen)
	}
}

func TestOpenAIUsesItsShutdownDateAndOwnPagination(t *testing.T) {
	var seen []string
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("after") == "gpt-6.2-sol" {
			w.Write([]byte(`{"data":[{"id":"gpt-6.1-legacy","shutdown_date":"2026-12-20"},{"id":"gpt-6.1","shutdown_date":null}],"has_more":false,"last_id":"gpt-6.1"}`))
			return
		}
		w.Write([]byte(`{"data":[` +
			`{"id":"gpt-6.3-astra","shutdown_date":null},` +
			`{"id":"gpt-6.2-sol","shutdown_date":"2027-02-01"},` +
			`{"id":"gpt-5.5","shutdown_date":"2026-12-01"}` +
			`],"has_more":true,"last_id":"gpt-6.2-sol"}`))
	}))
	defer f.Close()
	got, err := OpenAI(context.Background(), f.Client().Do, f.URL)
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "gpt-6.1,gpt-6.3-astra" {
		t.Fatalf("OpenAI should exclude every exact ID with a non-null shutdown_date: %s", ids(got))
	}
	if len(seen) != 2 || !strings.Contains(seen[0], "limit=10000") || !strings.Contains(seen[1], "after=gpt-6.2-sol") {
		t.Fatalf("OpenAI cursor pagination: %v", seen)
	}
}

func TestGeminiLifecycleUsesExactDeveloperAPIIDsOnly(t *testing.T) {
	f := newFake(t, map[string]string{"/v1beta/models": `{"models":[` +
		`{"name":"models/gemini-4-argon","displayName":"Argon","supportedGenerationMethods":["generateContent"]},` +
		`{"name":"models/gemini-4-carbon","displayName":"Carbon","supportedGenerationMethods":["generateContent"]},` +
		`{"name":"models/gemini-3.7-flash","displayName":"Flash 3.7","supportedGenerationMethods":["generateContent"]},` +
		`{"name":"models/gemini-3.8-flash","displayName":"Flash 3.8","supportedGenerationMethods":["generateContent"]},` +
		`{"name":"models/gemini-3.1-flash-lite","displayName":"Flash Lite","supportedGenerationMethods":["generateContent"]},` +
		`{"name":"models/gemini-2.5-flash-lite","displayName":"Flash Lite 2.5","supportedGenerationMethods":["generateContent"]},` +
		`{"name":"models/text-embedding-9","displayName":"Embedding","supportedGenerationMethods":["embedContent"]}]}`})
	got, err := Gemini(context.Background(), f.Client().Do, f.URL)
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "gemini-4-carbon=Carbon,gemini-3.8-flash=Flash 3.8,gemini-2.5-flash-lite=Flash Lite 2.5" {
		t.Fatalf("Gemini exact deprecation filter: %s", ids(got))
	}
	if googleGeminiShutdownDate("gemini-3.1-flash-lite") == "" || googleGeminiShutdownDate("gemini-2.5-flash-lite") != "" {
		t.Fatal("Gemini deprecated and active model identities were conflated")
	}
}
