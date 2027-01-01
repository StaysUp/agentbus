package models

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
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

func TestOllamaListsOnlyInstalledCompletionAndToolModels(t *testing.T) {
	var seen []string
	var seenMu sync.Mutex
	record := func(s string) {
		seenMu.Lock()
		seen = append(seen, s)
		seenMu.Unlock()
	}
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" || r.Header.Get("X-Goog-Api-Key") != "" {
			t.Errorf("Ollama discovery sent a credential: %v", r.Header)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			record("GET /api/tags")
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"models":[{"name":"qwen3.8:27b"},{"name":"nomic-embed-text:latest"},{"name":"text-only:latest"},{"name":"no-details:latest"},{"name":"mistral:latest"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/show":
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode /api/show request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			record("POST /api/show " + body.Model)
			w.Header().Set("Content-Type", "application/json")
			switch body.Model {
			case "qwen3.8:27b":
				io.WriteString(w, `{"capabilities":["completion","tools","vision","thinking"]}`)
			case "nomic-embed-text:latest":
				io.WriteString(w, `{"capabilities":["embedding"]}`)
			case "text-only:latest":
				io.WriteString(w, `{"capabilities":["completion"]}`)
			case "no-details:latest":
				http.NotFound(w, r)
			case "mistral:latest":
				io.WriteString(w, `{"capabilities":["tools","completion"]}`)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer f.Close()

	got, err := Ollama(context.Background(), f.Client(), f.URL)
	if err != nil {
		t.Fatal(err)
	}
	if want := "qwen3.8:27b,mistral:latest"; ids(got) != want {
		t.Fatalf("installed completion+tool models = %s, want %s", ids(got), want)
	}
	seenMu.Lock()
	gotSeen := slices.Clone(seen)
	seenMu.Unlock()
	slices.Sort(gotSeen)
	wantSeen := []string{
		"GET /api/tags",
		"POST /api/show mistral:latest",
		"POST /api/show no-details:latest",
		"POST /api/show nomic-embed-text:latest",
		"POST /api/show qwen3.8:27b",
		"POST /api/show text-only:latest",
	}
	if !slices.Equal(gotSeen, wantSeen) {
		t.Fatalf("catalogue and exact model detail reads = %v, want %v", gotSeen, wantSeen)
	}
}

func TestOllamaUnreachableAndMalformedCatalogsAreFixedErrors(t *testing.T) {
	if _, err := Ollama(context.Background(), http.DefaultClient, "http://127.0.0.1:1"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("unreachable Ollama: %v", err)
	}
	f := newFake(t, map[string]string{"/api/tags": "not json"})
	if _, err := Ollama(context.Background(), f.Client(), f.URL); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("malformed tags reply: %v", err)
	}
	f = newFake(t, map[string]string{
		"/api/tags": `{"models":[{"name":"qwen3.8:27b"}]}`,
		"/api/show": "status:500",
	})
	if _, err := Ollama(context.Background(), f.Client(), f.URL); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("unreachable model metadata: %v", err)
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
		case r.URL.Path == "/v1/models" && q.Get("after_id") == "":
			w.Write([]byte(`{"data":[{"id":"claude-a","display_name":"A"}],"has_more":true,"last_id":"claude-a"}`))
		case r.URL.Path == "/v1/models" && q.Get("after_id") == "claude-a":
			w.Write([]byte(`{"data":[{"id":"claude-b"}],"has_more":false,"last_id":"claude-b"}`))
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
	if err != nil || len(ms) != 2 || ms[0] != (Model{ID: "claude-a", Label: "A"}) || ms[1].ID != "claude-b" {
		t.Fatalf("anthropic: %v %v", ms, err)
	}
	ms, err = Gemini(context.Background(), withKey(f.Client(), "X-Goog-Api-Key", fakeKey), f.URL)
	if err != nil || len(ms) != 2 || ms[0].ID != "gemini-a" || ms[1] != (Model{ID: "gemini-c", Label: "C"}) {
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
