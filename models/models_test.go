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
			code := map[string]int{"status:401": 401, "status:403": 403, "status:500": 500}[b]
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

func TestOpenRouterWithAndWithoutKey(t *testing.T) {
	f := newFake(t, map[string]string{"/api/v1/models": `{"data":[{"id":"deepseek/deepseek-v4.1-flash","name":"DeepSeek: V4.1 Flash"}]}`})
	for _, key := range []string{fakeKey, ""} {
		ms, err := OpenRouter(context.Background(), f.Client(), f.URL+"/api", key)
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
		_, err := OpenRouter(context.Background(), f.Client(), f.URL+"/api", fakeKey)
		if !errors.Is(err, want) || strings.Contains(err.Error(), fakeKey) {
			t.Fatalf("%s: %v", reply, err)
		}
	}
	if _, err := OpenRouter(context.Background(), http.DefaultClient, "http://127.0.0.1:1", fakeKey); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("unreachable: %v", err)
	}
}

// A local model endpoint's list: GET <base>/models, OpenAI's shape, with no
// key, whatever the base's own /v1 (Ollama's URL carries it, llama.cpp's
// often does not).
func TestLocalListsItsOwnModels(t *testing.T) {
	f := newFake(t, map[string]string{
		"/v1/models":          `{"object":"list","data":[{"id":"llama3.1"},{"id":"qwen3:30b"}]}`,
		"/proxy/v1/v1/models": `{"object":"list","data":[{"id":"llama3.1"}]}`,
	})
	for _, tc := range []struct{ base, wantPath, wantIDs string }{
		{f.URL, "/v1/models? auth=", "llama3.1,qwen3:30b"},
		{f.URL + "/", "/v1/models? auth=", "llama3.1,qwen3:30b"},
		{f.URL + "/proxy/v1", "/proxy/v1/v1/models? auth=", "llama3.1"},
	} {
		f.seen = nil
		ms, err := Local(context.Background(), f.Client(), tc.base)
		if err != nil || ids(ms) != tc.wantIDs {
			t.Fatalf("%s: %s %v", tc.base, ids(ms), err)
		}
		if len(f.seen) != 1 || f.seen[0] != tc.wantPath {
			t.Fatalf("%s: %v", tc.base, f.seen)
		}
	}
	// An endpoint that is down, or answers something else, gives fixed words.
	if _, err := Local(context.Background(), http.DefaultClient, "http://127.0.0.1:1/v1"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("unreachable: %v", err)
	}
	bad := newFake(t, map[string]string{"/v1/models": "not json"})
	if _, err := Local(context.Background(), bad.Client(), bad.URL); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("unreadable: %v", err)
	}
	for _, status := range []string{"status:401", "status:403"} {
		ref := newFake(t, map[string]string{"/v1/models": status})
		if _, err := Local(context.Background(), ref.Client(), ref.URL); !errors.Is(err, ErrLocalRefused) {
			t.Fatalf("%s: %v, want ErrLocalRefused", status, err)
		}
	}
	// Redirects from the local endpoint must not be followed to another service.
	target := newFake(t, map[string]string{"/secret": `{"data":[{"id":"x"}]}`})
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	t.Cleanup(redir.Close)
	if _, err := Local(context.Background(), redir.Client(), redir.URL); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("redirect: %v, want ErrUnreachable", err)
	}
	if len(target.seen) != 0 {
		t.Fatalf("redirect target was requested: %v", target.seen)
	}
	// A local endpoint names its model as llama.cpp's server does: the .gguf
	// file's absolute path, leading slash and all (localIDShape keeps it).
	// A dash-leading id is no name in any list. And the local list keeps no
	// id its own shape refuses — one an agent could not be saved on (that
	// shape is run.LocalModelShape, written out here, not imported): @ and
	// + are not part of it, nor is a 129th character.
	f2 := newFake(t, map[string]string{"/v1/models": `{"data":[{"id":"/Users/jane/models/qwen2.gguf"},{"id":"--x"},{"id":"a@b"},{"id":"` +
		strings.Repeat("x", 129) + `"}]}`})
	ms, err := Local(context.Background(), f2.Client(), f2.URL)
	if err != nil || ids(ms) != "/Users/jane/models/qwen2.gguf" {
		t.Fatalf("path-shaped id: %s %v", ids(ms), err)
	}
	// Other listers keep the strict shape: a leading slash is not a name
	// where the id becomes an argument.
	or := newFake(t, map[string]string{"/api/v1/models": `{"data":[{"id":"/Users/jane/models/qwen2.gguf"}]}`})
	ms, err = OpenRouter(context.Background(), or.Client(), or.URL+"/api", "")
	if err != nil || len(ms) != 0 {
		t.Fatalf("openrouter with a path-shaped id: %s %v", ids(ms), err)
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
	ms, err := Anthropic(context.Background(), f.Client(), f.URL, fakeKey)
	if err != nil || len(ms) != 2 || ms[0] != (Model{ID: "claude-a", Label: "A"}) || ms[1].ID != "claude-b" {
		t.Fatalf("anthropic: %v %v", ms, err)
	}
	ms, err = Gemini(context.Background(), f.Client(), f.URL, fakeKey)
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
