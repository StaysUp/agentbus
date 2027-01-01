// Package models is the list of models an agent's access can use now, from
// each source's own data: OpenRouter's official list-models call made by
// control with the OpenRouter key, each vendor's official list-models call
// made by control with that vendor's API key (Anthropic, OpenAI, Gemini),
// the output of an unmodified harness's own listing on an API key with a
// placeholder key and no call (agy models), what an unmodified harness left
// in the home its turn ran in and a runner reported, or a fixed list
// (claude's aliases). No plan's own endpoint is ever called from here, and
// control runs no CLI on a login: a plan's list comes from the runners.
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
	"bytes"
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
	ID    string `json:"id" doc:"The model's name, as the agent's model names it."`
	Label string `json:"label,omitempty" doc:"Its name for a screen, when the source gives one."`
}

// List is the models of one harness on one access.
type List struct {
	Models []Model `json:"models" doc:"The models, in the source's order or sorted by id. Empty when the source has none yet or could not be read."`
	// Source says where the list came from, for a screen.
	Source    string     `json:"source" doc:"Where the list comes from: api (the official list-models call of OpenRouter or of the vendor, made by control with the key, the secret model/<name>), command (the unmodified harness on an API key, agy's: in a clean home of its own on control, with a placeholder key and no call; control runs no CLI on a login), runner (a plan's list: what the harness left in its models cache after a turn, reported by a runner), fixed (the list in the harness's registry entry, such as claude's aliases), provider (a provider's own local model catalog, such as Ollama)."`
	FetchedAt *time.Time `json:"fetched_at,omitempty" doc:"When the list was fetched or reported. Absent for a fixed list and for one never fetched."`
	Error     string     `json:"error,omitempty" doc:"Why the list is empty or old, in fixed words, such as no runner has reported Codex's models yet: leave the model empty to use Codex's own default. The models kept from before, if any, are still listed."`
}

// Source kinds.
const (
	FromAPI      = "api"
	FromCommand  = "command"
	FromRunner   = "runner"
	FromFixed    = "fixed"
	FromProvider = "provider"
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

// OpenRouter lists OpenRouter's models, base such as
// https://openrouter.ai/api: GET /v1/models, with the key as the bearer when
// do puts one on (openrouter.ai/docs/api-reference/models/get-models, read
// 2026-11-13).
func OpenRouter(ctx context.Context, do Do, base string) ([]Model, error) {
	var page struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1/models", func(http.Header) {}, &page)
	if err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(page.Data))
	for _, d := range page.Data {
		out = append(out, Model{ID: d.ID, Label: d.Name})
	}
	return keep(out), nil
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
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		q := url.Values{"limit": {"1000"}}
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
			out = append(out, Model{ID: d.ID, Label: d.DisplayName})
		}
		if !page.HasMore || page.LastID == "" || page.LastID == after {
			break
		}
		after = page.LastID
	}
	return keep(out), nil
}

// OpenAI lists the models of OpenAI's API, base such as
// https://api.openai.com: GET /v1/models, with the key as the bearer (do
// puts it on), one page
// (developers.openai.com/api/reference/resources/models/methods/list, read
// 2026-11-13). Sorted by id: the reply has no order of its own.
func OpenAI(ctx context.Context, do Do, base string) ([]Model, error) {
	var page struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	err := get(ctx, do, strings.TrimSuffix(base, "/")+"/v1/models", func(http.Header) {}, &page)
	if err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(page.Data))
	for _, d := range page.Data {
		out = append(out, Model{ID: d.ID})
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
			if ok && slices.Contains(m.Methods, "generateContent") {
				out = append(out, Model{ID: id, Label: m.DisplayName})
			}
		}
		if page.Next == "" || page.Next == token {
			break
		}
		token = page.Next
	}
	return keep(out), nil
}

// Ollama lists the models installed at an operator-configured Ollama origin.
// It reads GET /api/tags, then checks each model with POST /api/show. A model
// is offered only when Ollama confirms both completion and tool-calling
// capabilities; embedding-only, completion-only and uninspectable models are
// not presented as agent models. The endpoint is supplied by configuration,
// never by the agent or API request. These calls carry no credential. The
// response shape and capabilities field follow Ollama's API docs:
// docs.ollama.com/api/tags and docs.ollama.com/api-reference/show-model-details
// (read 2026-12-27).
var errOllamaModelGone = errors.New("the Ollama model is no longer installed")

func Ollama(ctx context.Context, client *http.Client, base string) ([]Model, error) {
	if client == nil {
		client = http.DefaultClient
	}
	base = strings.TrimSuffix(base, "/")
	var tags struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := get(ctx, client.Do, base+"/api/tags", func(http.Header) {}, &tags); err != nil {
		return nil, err
	}
	ids := make([]string, 0, min(len(tags.Models), MaxModels))
	seen := make(map[string]struct{}, min(len(tags.Models), MaxModels))
	for _, tag := range tags.Models {
		id := tag.Name
		if id == "" {
			id = tag.Model
		}
		if !idShape.MatchString(id) {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
		if len(ids) == MaxModels {
			break
		}
	}
	out := make([]Model, len(ids))
	sem := make(chan struct{}, 4)
	errCh := make(chan error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			var detail struct {
				Capabilities []string `json:"capabilities"`
			}
			if err := ollamaShow(ctx, client, base+"/api/show", id, &detail); err != nil {
				if !errors.Is(err, errOllamaModelGone) {
					errCh <- err
				}
				return
			}
			if !slices.Contains(detail.Capabilities, "completion") || !slices.Contains(detail.Capabilities, "tools") {
				return
			}
			out[i] = Model{ID: id}
		}(i, id)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ErrUnreachable
	}
	select {
	case err := <-errCh:
		return nil, err
	default:
	}
	return keep(out), nil
}

// ollamaShow reads one model's capabilities. It sends no auth header and
// returns only a fixed error; Ollama's response body is never exposed.
func ollamaShow(ctx context.Context, client *http.Client, endpoint, model string, v any) error {
	body, err := json.Marshal(struct {
		Model string `json:"model"`
	}{Model: model})
	if err != nil {
		return ErrUnreadable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ErrUnreachable
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return ErrUnreachable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errOllamaModelGone
	}
	if resp.StatusCode != http.StatusOK {
		return ErrUnreachable
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(b) > maxBody || json.Unmarshal(b, v) != nil {
		return ErrUnreadable
	}
	return nil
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
	mu   sync.Mutex // one fetch of this list at a time
	list []Model
	at   time.Time
	err  string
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
	e := c.entry(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	if refresh || e.at.IsZero() || c.now().Sub(e.at) >= MaxAge {
		ms, err := fetch()
		if err != nil {
			e.err = err.Error()
			if e.at.IsZero() {
				// Not fetched yet: try again on the next call.
				return List{Models: []Model{}, Source: source, Error: e.err}
			}
		} else {
			e.list, e.at, e.err = ms, c.now().UTC(), ""
		}
	}
	at := e.at
	return List{Models: append([]Model{}, e.list...), Source: source, FetchedAt: &at, Error: e.err}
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
	return List{Models: append([]Model{}, e.list...), Source: source, FetchedAt: &at, Error: e.err}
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
