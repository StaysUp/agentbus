package models

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOpenRouterCatalogSeparatesPublicLifecycleFromAccountSelection(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path+"?"+r.URL.RawQuery)
		if (r.URL.Path == "/api/v1/models" || r.URL.Path == "/api/v1/models/user") && r.URL.Query().Get("supported_parameters") != "tools" {
			http.Error(w, "missing tool filter", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/models":
			// This public inventory is the authority for route expiry even
			// when the account-scoped response is affected by guardrails.
			w.Write([]byte(`{"data":[` +
				`{"id":"openai/gpt-6.3-astra","name":"GPT 6.3 Astra","expiration_date":"2027-02-01"},` +
				`{"id":"mistralai/mistral-medium-3-5","name":"Mistral Medium 3.5","expiration_date":null},` +
				`{"id":"mistralai/mistral-large-2512","name":"Mistral Large 3","expiration_date":null},` +
				`{"id":"mistralai/mistral-medium-3-5:batch","name":"Mistral Medium 3.5 Batch","expiration_date":null},` +
				`{"id":"mistralai/mistral-large-2512:batch","name":"Mistral Large 3 Batch","expiration_date":null},` +
				`{"id":"qwen/qwen3.5","name":"Qwen 3.5","expiration_date":null}]}`))
		case "/api/v1/models/user":
			if r.Header.Get("Authorization") != "Bearer "+fakeKey {
				http.Error(w, "wrong account key", http.StatusUnauthorized)
				return
			}
			// The key-scoped list still contains a public-expired route. The
			// expiry denylist must be applied independently of this response.
			w.Write([]byte(`{"data":[` +
				`{"id":"openai/gpt-6.3-astra","name":"GPT 6.3 Astra"},` +
				`{"id":"mistralai/mistral-medium-3-5","name":"Mistral Medium 3.5"},` +
				`{"id":"mistralai/mistral-large-2512","name":"Mistral Large 3"},` +
				`{"id":"mistralai/mistral-medium-3-5:batch","name":"Mistral Medium 3.5 Batch"},` +
				`{"id":"mistralai/mistral-large-2512:batch","name":"Mistral Large 3 Batch"},` +
				`{"id":"qwen/qwen3.5","name":"Qwen 3.5"}]}`))
		case "/api/v1/models/mistralai/mistral-medium-3-5/endpoints":
			w.Write([]byte(`{"data":{"endpoints":[{"provider_name":"Mistral"}]}}`))
		case "/api/v1/models/mistralai/mistral-large-2512/endpoints":
			w.Write([]byte(`{"data":{"endpoints":[{"provider_name":"Mistral"},{"provider_name":"Amazon Bedrock"}]}}`))
		case "/api/v1/models/mistralai/mistral-medium-3-5:batch/endpoints":
			w.Write([]byte(`{"data":{"endpoints":[{"provider_name":"Mistral"}]}}`))
		case "/api/v1/models/mistralai/mistral-large-2512:batch/endpoints":
			w.Write([]byte(`{"data":{"endpoints":[{"provider_name":"Mistral"}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	catalog, err := OpenRouterCatalog(context.Background(), server.Client(), withKey(server.Client(), "Authorization", fakeKey), server.URL+"/api", true)
	if err != nil {
		t.Fatal(err)
	}
	if ids(catalog.Models) != "mistralai/mistral-large-2512=Mistral Large 3,qwen/qwen3.5=Qwen 3.5" {
		t.Fatalf("selectable account routes: %s; calls: %v", ids(catalog.Models), calls)
	}
	wantExcluded := map[string]string{
		"openai/gpt-6.3-astra":               "2027-02-01",
		"mistralai/mistral-medium-3-5":       "2027-04-30",
		"mistralai/mistral-medium-3-5:batch": "2027-04-30",
		"mistralai/mistral-large-2512:batch": "2027-04-30",
	}
	if len(catalog.Excluded) != len(wantExcluded) {
		t.Fatalf("excluded routes: %+v", catalog.Excluded)
	}
	for _, excluded := range catalog.Excluded {
		if date, ok := wantExcluded[excluded.ID]; !ok || date != excluded.Date || excluded.Reason == "" {
			t.Errorf("unexpected exclusion: %+v", excluded)
		}
		delete(wantExcluded, excluded.ID)
	}
	if len(wantExcluded) != 0 {
		t.Fatalf("missing exclusions: %v", wantExcluded)
	}
	if len(calls) != 6 || !strings.Contains(calls[0], "supported_parameters=tools") || calls[1] != "/api/v1/models/user?supported_parameters=tools" {
		t.Fatalf("catalog calls and exact-host checks: %v", calls)
	}
}

func TestOpenRouterCatalogUsesPublicListWithoutAKey(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
			t.Errorf("public request unexpectedly used account endpoint or credential: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Write([]byte(`{"data":[{"id":"openai/gpt-6.3-astra","name":"GPT 6.3 Astra","expiration_date":null}]}`))
	}))
	defer server.Close()
	catalog, err := OpenRouterCatalog(context.Background(), server.Client(), server.Client().Do, server.URL, false)
	if err != nil || calls != 1 || ids(catalog.Models) != "openai/gpt-6.3-astra=GPT 6.3 Astra" {
		t.Fatalf("public catalog: calls=%d catalog=%+v err=%v", calls, catalog, err)
	}
}

func TestOpenRouterCatalogKeepsPublisherRouteWhenEndpointHostIsUnverified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[{"id":"mistralai/mistral-medium-3-5","name":"Mistral Medium 3.5","expiration_date":null}]}`))
			return
		}
		if r.URL.Path == "/v1/models/mistralai/mistral-medium-3-5/endpoints" {
			http.Error(w, "endpoint inventory temporarily unavailable", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	catalog, err := OpenRouterCatalog(context.Background(), server.Client(), server.Client().Do, server.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	if ids(catalog.Models) != "mistralai/mistral-medium-3-5=Mistral Medium 3.5" || len(catalog.Excluded) != 0 {
		t.Fatalf("an unverified serving host is not proof of native retirement: %+v", catalog)
	}
}

func TestXAIUsesAuthenticatedLanguageModelCatalogAndPreservesSourceMetadata(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer "+fakeKey {
			http.Error(w, "wrong endpoint or key", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Write([]byte(`{"data":[{"id":"grok-4.7","context_length":262144},{"id":"grok-latest","context_length":262144},{"id":"grok-4.6","context_length":131072},{"id":"grok-imagine-image","context_length":1024}]}`))
		case "/v1/language-models":
			w.Write([]byte(`{"models":[` +
				`{"id":"grok-4.7","aliases":["grok-latest","grok-4.6"],"input_modalities":["text","image"],"output_modalities":["text"],"capabilities":{"reasoning_effort":["low","high"]}},` +
				`{"id":"grok-4.6","aliases":[],"input_modalities":["text"],"output_modalities":["text"]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	got, err := XAI(context.Background(), withKey(server.Client(), "Authorization", fakeKey), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if ids(got) != "grok-4.7,grok-4.6,grok-latest=grok-latest (alias for grok-4.7)" {
		t.Fatalf("xAI IDs and aliases: %s", ids(got))
	}
	if got[0].ContextLength != 262144 || !contains(got[0].Capabilities, "vision") || !contains(got[0].Thinking, "high") {
		t.Fatalf("source metadata lost: %+v", got[0])
	}
	if got[1].ContextLength != 131072 || got[2].ContextLength != got[0].ContextLength {
		t.Fatalf("context length was not joined from exact canonical IDs: %+v", got)
	}
	if len(calls) != 2 || calls[0] != "/v1/models" || calls[1] != "/v1/language-models" {
		t.Fatalf("xAI catalog calls: %v", calls)
	}
}

func TestLifecycleCacheDoesNotReturnOldSelectableIDsAfterRefreshFails(t *testing.T) {
	calls := 0
	cache := &Cache{}
	fetch := func() (List, error) {
		calls++
		if calls > 1 {
			return List{}, ErrUnreachable
		}
		return List{Models: []Model{{ID: "current"}}, Excluded: []ExcludedModel{{ID: "old", Reason: "expired"}}}, nil
	}
	first := cache.GetFreshCatalog("or", FromAPI, false, fetch)
	if ids(first.Models) != "current" || len(first.Excluded) != 1 {
		t.Fatalf("initial catalog: %+v", first)
	}
	failed := cache.GetFreshCatalog("or", FromAPI, true, fetch)
	if len(failed.Models) != 0 || len(failed.Excluded) != 0 || failed.FetchedAt != nil || failed.Error != ErrUnreachable.Error() {
		t.Fatalf("refresh error must not expose an old selectable snapshot: %+v", failed)
	}
}

func TestPolicyDeniedLifecycleReadDoesNotReturnAnExpiredCachedSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cache := &Cache{Now: func() time.Time { return now }}
	cached := cache.GetFreshCatalog("provider/xai", FromProvider, false, func() (List, error) {
		return List{Models: []Model{{ID: "current-model"}}}, nil
	})
	if ids(cached.Models) != "current-model" {
		t.Fatalf("initial catalog: %+v", cached)
	}
	now = now.Add(MaxAge)
	kept := cache.KeptFresh("provider/xai", FromProvider)
	if len(kept.Models) != 0 || kept.FetchedAt != nil || kept.Error != ErrStale.Error() {
		t.Fatalf("a caller forbidden from refreshing must not see an expired lifecycle snapshot: %+v", kept)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
