// Package models is the list of models an agent's access can use now, from
// each source's own contract: OpenRouter's public/account route catalogs and
// endpoint metadata; Anthropic's lifecycle-aware Models API; OpenAI's
// shutdown-aware Models API; the Gemini Developer API plus its exact-ID
// deprecation schedule; xAI's authenticated language-model catalog; and
// subscription catalogs read by the runner on the machine where the CLI and
// login live (Codex and Antigravity). Claude Code uses its documented moving
// family aliases. Control never reads a subscription login or runs its CLI.
//
// Each list is kept with the time it was fetched and fetched again at most
// once an hour, or when the person asks (Lister.List with refresh).
//
// A key is never logged, put in an error or returned. Errors are fixed
// wording: a vendor's reply body is never passed on.
//
// It imports nothing of the module.
package models

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrServer is a harness's own listing that did not list its models: it
// could not be started, it ended, or it printed no list. In fixed words: what
// the harness printed is never passed on.
var ErrServer = errors.New("the harness could not list its models just now")

// Model is one model an access offers.
type Model struct {
	ID            string   `json:"id" doc:"The exact model ID passed unchanged to the harness or provider."`
	Label         string   `json:"label,omitempty" doc:"A secondary display name supplied by the catalog source."`
	Capabilities  []string `json:"capabilities,omitempty" doc:"Capabilities explicitly reported by the source, such as completion, tools, vision or embedding."`
	Thinking      []string `json:"thinking,omitempty" doc:"Reasoning or thinking levels explicitly reported by the source."`
	ContextLength int64    `json:"context_length,omitempty" doc:"Context length explicitly reported by the source."`
	AvailableOn   []string `json:"available_on,omitempty" doc:"Runner names whose own subscription catalogs reported this ID."`
}

// ExcludedModel explains why one exact source ID is not offered for new
// assignments. It is metadata, not a rewrite of the ID or a remote deletion.
type ExcludedModel struct {
	ID     string `json:"id" doc:"The exact model or route ID excluded from new selection."`
	Label  string `json:"label,omitempty" doc:"The source-provided display label, when available."`
	Reason string `json:"reason" doc:"The source-specific reason for excluding this exact ID."`
	Date   string `json:"date,omitempty" doc:"The source's announced deprecation or shutdown date, when supplied."`
}

// List is the models of one harness on one access.
type List struct {
	Models   []Model         `json:"models" doc:"The models, in the source's order or sorted by id. Empty when the source has none yet or could not be read."`
	Excluded []ExcludedModel `json:"excluded,omitempty" doc:"Exact IDs excluded from new selection, with the source-specific reason and date."`
	// Source says where the list came from, for a screen.
	Source    string     `json:"source" doc:"Where the list comes from: api (OpenRouter or a vendor's official API, with a key sent by the credential store); provider (a configured provider's own catalog); command (a harness's own API-key listing, when required); runner (the subscription catalog read by the CLI on its runner); fixed (a documented moving family alias or other harness-owned constant)."`
	FetchedAt *time.Time `json:"fetched_at,omitempty" doc:"When the list was fetched or reported. Absent for a fixed list and for one never fetched."`
	Error     string     `json:"error,omitempty" doc:"Why the list is empty or could not be refreshed, in fixed words. A lifecycle-sensitive catalog is not served past its freshness limit when a refresh is not allowed or fails."`
}

// Source kinds.
const (
	FromAPI      = "api"
	FromCommand  = "command"
	FromRunner   = "runner"
	FromProvider = "provider"
	FromFixed    = "fixed"
)

// MaxAge is how long a fetched list is used before it is fetched again.
const MaxAge = time.Hour

// MaxModels bounds one list.
const MaxModels = 2000

// idShape is a model name a list may hold: it becomes an agent's --model,
// so it is the shape a model may have (run.ModelShape is the check that
// counts; this keeps out anything that is plainly not a name).
var idShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)

// labelOK is a label fit to show: one short line of printable text.
func labelOK(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	for _, r := range s {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// keep is ms with every model whose id is not a name left out, labels that
// cannot be shown dropped, duplicates removed, at most MaxModels.
func keep(ms []Model) []Model {
	out := make([]Model, 0, len(ms))
	seen := map[string]bool{}
	for _, m := range ms {
		if !idShape.MatchString(m.ID) || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		if !labelOK(m.Label) || m.Label == m.ID {
			m.Label = ""
		}
		out = append(out, m)
		if len(out) == MaxModels {
			break
		}
	}
	return out
}

// Errors, in fixed words.
var (
	ErrRefused     = errors.New("the vendor refused the key; set it again with PUT /api/v0/secrets/model/<name>")
	ErrUnreachable = errors.New("the vendor's list of models could not be reached just now")
	ErrUnreadable  = errors.New("the vendor's list of models could not be read")
	ErrStale       = errors.New("the model catalog is older than its freshness limit and could not be refreshed")
)

// maxBody bounds one reply of a list-models call.
const maxBody = 16 << 20

// Do sends one list-models call and gives back the reply. The caller's Do
// puts the key on the call, if there is one: these functions never hold it.
type Do func(*http.Request) (*http.Response, error)

// get is one GET of u with the headers of set, sent by do, decoded into v.
func get(ctx context.Context, do Do, u string, set func(http.Header), v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ErrUnreachable
	}
	req.Header.Set("Accept", "application/json")
	set(req.Header)
	resp, err := do(req)
	if err != nil {
		return ErrUnreachable
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrRefused
	case resp.StatusCode != http.StatusOK:
		return ErrUnreachable
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(b) > maxBody || json.Unmarshal(b, v) != nil {
		return ErrUnreadable
	}
	return nil
}

// OpenRouter is the public-catalog convenience wrapper for callers that do
// not need account-specific /models/user selection or the exclusion reasons.
// It still goes through the full tool-filtered, lifecycle-aware catalog so a
// caller cannot accidentally bypass route expiration or verified host checks.
func OpenRouter(ctx context.Context, do Do, base string) ([]Model, error) {
	catalog, err := OpenRouterCatalog(ctx, http.DefaultClient, do, base, false)
	if err != nil {
		return nil, err
	}
	return catalog.Models, nil
}

// maxPages bounds how many pages of one list-models call are read.
const maxPages = 10

// Anthropic lists the models of Anthropic's API, base such as
// https://api.anthropic.com: GET /v1/models, 1000 a page, following
// has_more and last_id, with the key in x-api-key (do puts it there), as
// Claude Code itself sends an API key (measured, Claude Code 2.1.321), and
// anthropic-version (platform.claude.com/docs/en/api/models-list, read
// 2026-11-13).
func Anthropic(ctx context.Context, do Do, base string) ([]Model, error) {
	var out []Model
	after := ""
	for range maxPages {
		var page struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
				Lifecycle   string `json:"lifecycle"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		// Anthropic's lifecycle filter is specific to Anthropic. The default
		// list can include deprecated and retired records; new-agent choices
		// should include only records Anthropic calls active.
		q := url.Values{"limit": {"1000"}, "lifecycle[]": {"active"}}
		if after != "" {
			q.Set("after_id", after)
		}
		err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1/models?"+q.Encode(), func(h http.Header) {
			h.Set("Anthropic-Version", "2023-06-01")
		}, &page)
		if err != nil {
			return nil, err
		}
		for _, d := range page.Data {
			if d.Lifecycle != "active" {
				continue
			}
			out = append(out, Model{ID: d.ID, Label: d.DisplayName})
		}
		if !page.HasMore || page.LastID == "" || page.LastID == after {
			break
		}
		after = page.LastID
	}
	return keep(out), nil
}

// OpenAI lists the authenticated organization's models. OpenAI's own
// shutdown_date is the lifecycle signal: a non-null date means Deprecated,
// even when the announced shutdown is in the future and requests still work.
// This new-agent catalog excludes every announced deprecation. This policy
// belongs only to OpenAI and is not reused for other providers.
func OpenAI(ctx context.Context, do Do, base string) ([]Model, error) {
	var out []Model
	after := ""
	for range maxPages {
		var page struct {
			Data []struct {
				ID           string  `json:"id"`
				ShutdownDate *string `json:"shutdown_date"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		q := url.Values{"limit": {"10000"}, "order": {"desc"}}
		if after != "" {
			q.Set("after", after)
		}
		if err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1/models?"+q.Encode(), func(http.Header) {}, &page); err != nil {
			return nil, err
		}
		for _, d := range page.Data {
			if d.ShutdownDate != nil {
				continue
			}
			out = append(out, Model{ID: d.ID})
		}
		if !page.HasMore || page.LastID == "" || page.LastID == after {
			break
		}
		after = page.LastID
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return keep(out), nil
}

// Gemini lists the models of the Gemini API, base such as
// https://generativelanguage.googleapis.com: GET /v1beta/models, 1000 a
// page, following nextPageToken, with the key in x-goog-api-key (do puts it
// there), never in the query
// (aistudio.google.com/api-reference/models/list-models, read 2026-11-13). Only models whose supportedGenerationMethods hold
// generateContent, the call agy makes; "models/" is taken off each name.
func Gemini(ctx context.Context, do Do, base string) ([]Model, error) {
	var out []Model
	token := ""
	for range maxPages {
		var page struct {
			Models []struct {
				Name        string   `json:"name"`
				DisplayName string   `json:"displayName"`
				Methods     []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			Next string `json:"nextPageToken"`
		}
		q := url.Values{"pageSize": {"1000"}}
		if token != "" {
			q.Set("pageToken", token)
		}
		err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1beta/models?"+q.Encode(), func(http.Header) {}, &page)
		if err != nil {
			return nil, err
		}
		for _, m := range page.Models {
			id, ok := strings.CutPrefix(m.Name, "models/")
			if !ok || !slices.Contains(m.Methods, "generateContent") || googleGeminiNotSelectable(id) || googleGeminiShutdownDate(id) != "" {
				continue
			}
			out = append(out, Model{ID: id, Label: m.DisplayName})
		}
		if page.Next == "" || page.Next == token {
			break
		}
		token = page.Next
	}
	return keep(out), nil
}

// googleGeminiShutdownDate is deliberately restricted to the Gemini
// Developer API. Google's deprecation schedule may list a model before its
// shutdown date; AgentBus excludes it from new assignments as soon as Google
// announces deprecation. Do not apply this table to Antigravity, Vertex AI,
// or OpenRouter routes: those are different catalogs and lifecycle contracts.
// Source: https://ai.google.dev/gemini-api/docs/deprecations (checked 2026-12-24).
func googleGeminiShutdownDate(id string) string {
	return map[string]string{
		"gemini-4-argon":                          "2026-12-15",
		"gemini-3-pro-preview":                    "2026-03-09",
		"gemini-3.1-flash-lite-preview":           "2026-05-25",
		"gemini-3.1-flash-lite":                   "2027-05-07",
		"gemini-2.5-pro":                          "2026-12-01",
		"gemini-2.5-computer-use-preview-10-2025": "2026-07-28",
		"gemini-2.5-pro-preview-03-25":            "2025-12-02",
		"gemini-2.5-pro-preview-05-06":            "2025-12-02",
		"gemini-2.5-pro-preview-06-05":            "2025-12-02",
		"gemini-2.5-flash":                        "2026-12-01",
		"gemini-2.5-flash-preview-05-20":          "2025-11-18",
		"gemini-2.5-flash-preview-09-2025":        "2026-02-17",
		"gemini-2.5-flash-lite-preview-09-2025":   "2026-03-31",
		"gemini-2.0-flash":                        "2026-06-01",
		"gemini-2.0-flash-001":                    "2026-06-01",
		"gemini-2.0-flash-lite":                   "2026-06-01",
		"gemini-2.0-flash-lite-001":               "2026-06-01",
		"gemini-2.0-flash-lite-preview":           "2025-12-09",
		"gemini-2.0-flash-lite-preview-02-05":     "2025-12-09",
		"gemini-2.5-flash-preview-tts":            "2027-01-30",
		"gemini-2.5-pro-preview-tts":              "2027-01-30",
		"gemini-3.1-flash-tts-preview":            "2027-01-30",
	}[id]
}

// googleGeminiNotSelectable contains the exact deprecated aliases Google
// says are no longer selectable in AI Studio even though their API endpoints
// may still transparently route to a different model. It is not a version
// heuristic and is not shared with Antigravity or other Google products.
func googleGeminiNotSelectable(id string) bool {
	switch id {
	case "gemini-3.5-flash", "gemini-3.7-flash":
		return true
	default:
		return false
	}
}

// Lines reads a harness's own listing of its models, one per line as
// "id<TAB>label" (agy models). Any other line is left out: only lines of
// that shape are read, so nothing else the command prints (it may name the
// account) is kept.
func Lines(out []byte) []Model {
	var ms []Model
	for _, line := range strings.Split(string(out), "\n") {
		id, label, ok := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		if !ok {
			continue
		}
		ms = append(ms, Model{ID: strings.TrimSpace(id), Label: strings.TrimSpace(label)})
	}
	return keep(ms)
}

// IDs is a list of model names with no labels, as a runner reports them.
func IDs(ids []string) []Model {
	ms := make([]Model, len(ids))
	for i, id := range ids {
		ms[i] = Model{ID: id}
	}
	return keep(ms)
}

// Cache keeps each list with the time it was fetched. Its methods are safe
// to call at once from many goroutines.
type Cache struct {
	Now func() time.Time // nil: time.Now
	mu  sync.Mutex
	m   map[string]*entry
}

type entry struct {
	mu       sync.Mutex // one fetch of this list at a time
	list     []Model
	excluded []ExcludedModel
	at       time.Time
	err      string
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Cache) entry(key string) *entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*entry{}
	}
	e, ok := c.m[key]
	if !ok {
		e = &entry{}
		c.m[key] = e
	}
	return e
}

// Get is the list kept under key: fetched again by fetch when none was
// fetched, when the one kept is MaxAge old, or when refresh is set. A fetch
// that fails keeps the models fetched before, with the error. A fetch for a
// key that is not set (an error, no models at all) leaves nothing kept.
func (c *Cache) Get(key, source string, refresh bool, fetch func() ([]Model, error)) List {
	return c.get(key, source, refresh, false, func() (List, error) {
		ms, err := fetch()
		return List{Models: ms}, err
	})
}

// GetFresh is Get for a selection catalog whose lifecycle must be current.
// On a failed refresh it clears the previous selectable snapshot and makes
// the next request retry immediately; an old list must not re-introduce an
// ID that the provider has since deprecated.
func (c *Cache) GetFresh(key, source string, refresh bool, fetch func() ([]Model, error)) List {
	return c.get(key, source, refresh, true, func() (List, error) {
		ms, err := fetch()
		return List{Models: ms}, err
	})
}

// GetFreshCatalog stores selectable IDs and their exact exclusion reasons
// under the same freshness and fail-closed rules.
func (c *Cache) GetFreshCatalog(key, source string, refresh bool, fetch func() (List, error)) List {
	return c.get(key, source, refresh, true, fetch)
}

func (c *Cache) get(key, source string, refresh, failClosed bool, fetch func() (List, error)) List {
	e := c.entry(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	if refresh || e.at.IsZero() || c.now().Sub(e.at) >= MaxAge {
		result, err := fetch()
		if err != nil {
			e.err = err.Error()
			if failClosed {
				e.list, e.excluded, e.at = nil, nil, time.Time{}
				return List{Models: []Model{}, Source: source, Error: e.err}
			}
			if e.at.IsZero() {
				// Not fetched yet: try again on the next call.
				return List{Models: []Model{}, Source: source, Error: e.err}
			}
		} else {
			e.list, e.excluded, e.at, e.err = result.Models, result.Excluded, c.now().UTC(), ""
		}
	}
	at := e.at
	return List{Models: append([]Model{}, e.list...), Excluded: append([]ExcludedModel{}, e.excluded...), Source: source, FetchedAt: &at, Error: e.err}
}

// Kept is the list kept under key, as Get answers it, with no fetch: for a
// caller that may not make the vendor call (refreshModels, at level write).
// None kept yet is an empty list, with no error.
func (c *Cache) Kept(key, source string) List {
	e := c.entry(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.at.IsZero() {
		return List{Models: []Model{}, Source: source}
	}
	at := e.at
	return List{Models: append([]Model{}, e.list...), Excluded: append([]ExcludedModel{}, e.excluded...), Source: source, FetchedAt: &at, Error: e.err}
}

// KeptFresh is Kept for a catalog whose provider lifecycle may have changed.
// A caller without refresh permission must not be shown an expired snapshot
// that could include a model the publisher has since deprecated. It receives
// an empty list and a fixed reason, and this read never contacts the provider.
func (c *Cache) KeptFresh(key, source string) List {
	e := c.entry(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.at.IsZero() {
		return List{Models: []Model{}, Source: source}
	}
	if c.now().Sub(e.at) >= MaxAge {
		return List{Models: []Model{}, Source: source, Error: ErrStale.Error()}
	}
	at := e.at
	return List{Models: append([]Model{}, e.list...), Excluded: append([]ExcludedModel{}, e.excluded...), Source: source, FetchedAt: &at, Error: e.err}
}

// Forget drops every list kept under a key that starts with prefix, such as
// a key's lists once the key is replaced.
func (c *Cache) Forget(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.m {
		if strings.HasPrefix(k, prefix) {
			delete(c.m, k)
		}
	}
}

// Fixed is a list that is not fetched, such as claude's aliases.
func Fixed(ids []string) List {
	return List{Models: IDs(ids), Source: FromFixed}
}

// Reported is a list a runner reported at at, or one with err when none did.
func Reported(ids []string, at time.Time, err string) List {
	if at.IsZero() {
		return List{Models: []Model{}, Source: FromRunner, Error: err}
	}
	at = at.UTC()
	return List{Models: IDs(ids), Source: FromRunner, FetchedAt: &at}
}

// ReportedModels is a de-duplicated subscription catalog reported by runners.
// AvailableOn identifies which runners reported each exact model ID; it does
// not bind the saved Agent to those machines.
func ReportedModels(ms []Model, at time.Time, err string) List {
	if at.IsZero() {
		return List{Models: []Model{}, Source: FromRunner, Error: err}
	}
	at = at.UTC()
	return List{Models: keep(ms), Source: FromRunner, FetchedAt: &at}
}
