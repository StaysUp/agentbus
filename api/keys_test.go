package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// with is a request of e's sent with bearer key.
func with(t *testing.T, e *env, key, method, path, body string) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := e.req(t, method, path, rd)
	r.Header.Set("Authorization", "Bearer "+key)
	resp, raw := do(t, r)
	return resp.StatusCode, raw
}

// makeKeyAs makes an API key named name with bearer key.
func makeKeyAs(t *testing.T, e *env, key, name string) MadeKey {
	t.Helper()
	code, raw := with(t, e, key, "POST", "/api/v0/keys", fmt.Sprintf(`{"name":%q}`, name))
	var m MadeKey
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &m) != nil || m.Key == "" || m.ID == "" {
		t.Fatalf("make key %q: %d %s", name, code, raw)
	}
	return m
}

func listKeysAs(t *testing.T, e *env, key string) (KeyList, string) {
	t.Helper()
	code, raw := with(t, e, key, "GET", "/api/v0/keys", "")
	var l KeyList
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &l) != nil {
		t.Fatalf("list keys: %d %s", code, raw)
	}
	return l, raw
}

// keyStack is a whole stack whose turns fail to start (no agent), so a
// turn's record is control's own and no child process runs.
func keyStack(t *testing.T) *env {
	return stackEnv(t, stack{wire: func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, run.ErrNotFound }})
}

// A new key works with the person's authority, the record names the person
// through it on the turn it starts (from) and on its making and revoking,
// and once revoked it gets 401.
func TestNewKeyWorksIsRecordedAndRevoked(t *testing.T) {
	e := keyStack(t)
	made := makeKeyAs(t, e, token, "deploy script")
	if !strings.HasPrefix(made.Key, "abp_") || made.Name != "deploy script" {
		t.Fatalf("made %+v", made)
	}
	if code, raw := with(t, e, made.Key, "GET", "/api/v0/sessions", ""); code != http.StatusOK {
		t.Fatalf("the new key reads sessions: %d %s", code, raw)
	}
	ref, machine := e.folderRef(t, t.TempDir())
	sess := e.makeSession(t, e.makeWorkspace(t, ref, machine, true))
	code, raw := with(t, e, made.Key, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"hi"}`, sess))
	var st Started
	if code/100 != 2 || json.Unmarshal([]byte(raw), &st) != nil || st.Turn == "" {
		t.Fatalf("the new key starts a turn: %d %s", code, raw)
	}
	testwait.Until(t, "the turn to end", func() bool {
		j, err := e.q.JobByTurn(queue.DefaultTeam, st.Turn)
		return err == nil && j.Ended != nil
	})
	testwait.Until(t, "the turn's record", func() bool {
		recs, err := e.store.After(0, store.Filter{Turn: st.Turn}, 1000)
		if err != nil {
			t.Fatal(err)
		}
		named := false
		for _, r := range recs {
			var ev event.Event
			if json.Unmarshal(r.Data, &ev) != nil || ev.From == nil {
				continue
			}
			if ev.From.Kind != event.CallerPerson || ev.From.KeyName != "deploy script" || ev.From.KeyID != made.ID {
				t.Fatalf("%s: from %+v, want the person through deploy script", ev.Kind, ev.From)
			}
			named = true
		}
		return named
	})

	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+made.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	if code, _ := with(t, e, made.Key, "GET", "/api/v0/sessions", ""); code != http.StatusUnauthorized {
		t.Fatalf("a revoked key: %d, want 401", code)
	}
	if code, _ := with(t, e, token, "DELETE", "/api/v0/keys/"+made.ID, ""); code != http.StatusNotFound {
		t.Fatalf("a second revoke: %d, want 404", code)
	}
	seen := map[event.Kind]bool{}
	recs, err := e.store.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) != nil || (ev.Kind != event.KeyCreated && ev.Kind != event.KeyRevoked) {
			continue
		}
		if ev.KeyID != made.ID || ev.KeyName != "deploy script" || ev.By == nil || ev.By.Kind != event.ByPerson || ev.By.KeyName != "test" {
			t.Errorf("%s: %+v by %+v, want by the person through test", ev.Kind, ev, ev.By)
		}
		seen[ev.Kind] = true
	}
	if !seen[event.KeyCreated] || !seen[event.KeyRevoked] {
		t.Errorf("key events in the record: %v", seen)
	}
}

// A revoke that lands while a key's request is in flight still wins. The
// race is replayed in order, with no timing: the door has let the request
// in, the revoke runs, then the request stores its code or asks for its key.
// The code trades for nothing, and no key is made (found in review,
// 2026-12-09).
func TestRevokeInFlightWins(t *testing.T) {
	e := newEnv(t)
	k := makeKeyAs(t, e, token, "leaked")
	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+k.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	late := e.api.newCode(k.ID, k.Name) // as POST /api/v0/signin/codes stores it after the revoke
	if resp, body := trade(t, e.srv, late, e.srv.URL, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a code stored after its key's revoke: %d %s, want 401", resp.StatusCode, body)
	}
	by := &queue.By{Kind: event.ByPerson, KeyID: k.ID, KeyName: k.Name}
	if _, err := e.api.makeKey("late", false, by); !errors.Is(err, queue.ErrMakerRevoked) {
		t.Errorf("POST /api/v0/keys after its key's revoke: %v, want ErrMakerRevoked", err)
	}
	l, raw := listKeysAs(t, e, token)
	for _, got := range l.Keys {
		if got.Name == "late" || strings.HasPrefix(got.Name, "cockpit") {
			t.Errorf("a key made through a revoked key: %+v (%s)", got, raw)
		}
	}
}

// A cockpit key traded from a code a key made traces back to that key in
// the record: the code's signin.code_made and the new key's key.created
// both name it in by. A code no key made (up's, agentbus open's) leaves by
// absent (found in review, 2026-12-09).
func TestSignInKeyTracesBackToTheCodesMaker(t *testing.T) {
	e := newEnv(t)
	deploy := makeKeyAs(t, e, token, "deploy")
	code, raw := with(t, e, deploy.Key, "POST", "/api/v0/signin/codes", "")
	var made SignInCode
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &made) != nil {
		t.Fatalf("a code made with the key: %d %s", code, raw)
	}
	resp, body := trade(t, e.srv, made.Code, e.srv.URL, nil)
	var in SignedIn
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &in) != nil {
		t.Fatalf("the trade: %d %s", resp.StatusCode, body)
	}
	resp, body = trade(t, e.srv, e.api.NewSignInCode(), e.srv.URL, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the trade of a code no key made: %d %s", resp.StatusCode, body)
	}
	recs, err := e.store.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	var codes, signIns []*event.By
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) != nil {
			continue
		}
		switch {
		case ev.Kind == event.SignInCodeMade:
			codes = append(codes, ev.By)
		case ev.Kind == event.KeyCreated && strings.HasPrefix(ev.KeyName, "cockpit"):
			signIns = append(signIns, ev.By)
		}
	}
	isDeploy := func(b *event.By) bool {
		return b != nil && b.Kind == event.ByPerson && b.KeyID == deploy.ID && b.KeyName == "deploy"
	}
	if len(codes) != 1 || !isDeploy(codes[0]) {
		t.Errorf("signin.code_made by: %+v, want one, by the deploy key", codes)
	}
	if len(signIns) != 2 || !isDeploy(signIns[0]) || signIns[1] != nil {
		t.Errorf("the sign-ins' key.created by: %+v, want the deploy key, then none", signIns)
	}
}

// Any key may be revoked, the first and the last included, even by itself:
// a leaked key can always be shut off.
func TestLastKeyCanBeRevoked(t *testing.T) {
	e := newEnv(t)
	other := makeKeyAs(t, e, token, "spare")
	l, _ := listKeysAs(t, e, token)
	if len(l.Keys) != 2 {
		t.Fatalf("keys %+v", l.Keys)
	}
	first := l.Keys[0].ID
	if code, raw := with(t, e, other.Key, "DELETE", "/api/v0/keys/"+first, ""); code != http.StatusNoContent {
		t.Fatalf("revoke the first key: %d %s", code, raw)
	}
	if code, raw := with(t, e, other.Key, "DELETE", "/api/v0/keys/"+other.ID, ""); code != http.StatusNoContent {
		t.Fatalf("the last key revoking itself: %d %s", code, raw)
	}
	for _, k := range []string{token, other.Key} {
		if code, _ := with(t, e, k, "GET", "/api/v0/sessions", ""); code != http.StatusUnauthorized {
			t.Errorf("a revoked key: %d, want 401", code)
		}
	}
}

// A sign-in trades its code for a key named after the browser and the day,
// read from the User-Agent's product tokens only. The key is in the list,
// works, and can be revoked.
// A key change is never missing from the record. When the record cannot be
// written, a new key is not made (500, its value never shown) and stays out
// of the list; a revoke still shuts the key off and answers 500, so the
// person knows the record is missing it (found in review, 2026-12-09).
func TestKeyChangeNeedsItsRecord(t *testing.T) {
	e := newEnv(t)
	spare := makeKeyAs(t, e, token, "spare")
	e.store.Close()
	code, raw := with(t, e, token, "POST", "/api/v0/keys", `{"name":"unrecorded"}`)
	if code != http.StatusInternalServerError || !strings.Contains(raw, keyNotMade) || strings.Contains(raw, "abp_") {
		t.Fatalf("make a key with no record: %d %s", code, raw)
	}
	if l, raw := listKeysAs(t, e, token); len(l.Keys) != 2 || strings.Contains(raw, "unrecorded") {
		t.Fatalf("keys after a key not made: %s", raw)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+spare.ID, ""); code != http.StatusInternalServerError || !strings.Contains(raw, keyRevokedNotRecorded) {
		t.Fatalf("revoke with no record: %d %s", code, raw)
	}
	if code, _ := with(t, e, spare.Key, "GET", "/api/v0/keys", ""); code != http.StatusUnauthorized {
		t.Fatalf("the key revoked with no record still works: %d", code)
	}
}

// A revoked key is shut off at once: an event stream it opened ends, and a
// sign-in code it made trades for nothing. Another key's stream and a code
// no key made are left alone (found in review, 2026-12-09).
func TestRevokeEndsTheKeysStreamsAndCodes(t *testing.T) {
	e := newEnv(t)
	gone := makeKeyAs(t, e, token, "gone")
	stays := makeKeyAs(t, e, token, "stays")
	open := func(key string) (ended chan struct{}) {
		r := e.req(t, "GET", "/api/v0/events", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(r)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("open a stream: %v %v", resp, err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		ended = make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, resp.Body)
			close(ended)
		}()
		return ended
	}
	goneStream, staysStream := open(gone.Key), open(stays.Key)
	code, raw := with(t, e, gone.Key, "POST", "/api/v0/signin/codes", "")
	var made SignInCode
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &made) != nil || made.Code == "" {
		t.Fatalf("a code made with the key: %d %s", code, raw)
	}
	free := e.api.NewSignInCode()
	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+gone.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	testwait.Recv(t, "the revoked key's stream to end", goneStream)
	select {
	case <-staysStream:
		t.Error("another key's stream ended with the revoke")
	default:
	}
	if _, ok := e.api.take(made.Code); ok {
		t.Error("a code the revoked key made still trades")
	}
	if _, ok := e.api.take(free); !ok {
		t.Error("a code no key made was dropped by the revoke")
	}
}

// revokedAtTheDoor revokes id right after the door's first KeyByHash read
// (before ServeHTTP calls keyReqs.add) and runs onRecheck on the second
// lookup for the same hash so the test verifies keyReqs.add ran first.
type revokedAtTheDoor struct {
	KeyStore
	mu        sync.Mutex
	id        string
	hash      string
	revoke    func()
	onRecheck func()
}

func (s *revokedAtTheDoor) KeyByHash(hash string) (queue.Key, error) {
	s.mu.Lock()
	var check func()
	if s.hash != "" && hash == s.hash {
		check = s.onRecheck
		s.onRecheck = nil
	}
	s.mu.Unlock()
	if check != nil {
		check()
	}

	k, err := s.KeyStore.KeyByHash(hash)
	if err == nil && k.ID == s.id {
		s.mu.Lock()
		f := s.revoke
		if f != nil {
			s.revoke = nil
			s.hash = hash
		}
		s.mu.Unlock()
		if f != nil {
			f()
		}
	}
	return k, err
}

// A key revoked between ServeHTTP's first authorization read and keyReqs.add
// cannot open a stream or run a handler, checks liveness only after keyReqs.add
// registers the request, leaves no map entry in keyReqs, and does not stamp
// CallerNote as an authenticated caller.
func TestRevokeAtTheDoorClosesEventStream(t *testing.T) {
	openCount := func(e *env, id string) (int, bool) {
		e.api.keyReqs.mu.Lock()
		defer e.api.keyReqs.mu.Unlock()
		m, ok := e.api.keyReqs.open[id]
		return len(m), ok
	}

	t.Run("event stream", func(t *testing.T) {
		e := newEnv(t)
		gone := makeKeyAs(t, e, token, "gone")
		var code, registeredAtRecheck atomic.Int32
		var rechecked atomic.Bool
		e.api.cfg.Keys = &revokedAtTheDoor{
			KeyStore: e.api.cfg.Keys,
			id:       gone.ID,
			revoke: func() {
				c, _ := with(t, e, token, "DELETE", "/api/v0/keys/"+gone.ID, "")
				code.Store(int32(c))
			},
			onRecheck: func() {
				rechecked.Store(true)
				n, _ := openCount(e, gone.ID)
				registeredAtRecheck.Store(int32(n))
			},
		}
		r := e.req(t, "GET", "/api/v0/events", nil)
		r.Header.Set("Authorization", "Bearer "+gone.Key)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			resp.Body.Close()
			n, _ := openCount(e, gone.ID)
			t.Fatalf("stream opened by key revoked at the door: HTTP %d, want 401; %d in-flight request(s) still registered", resp.StatusCode, n)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if got := int(code.Load()); got != http.StatusNoContent {
			t.Fatalf("revoke: %d", got)
		}
		if !rechecked.Load() || registeredAtRecheck.Load() != 1 {
			t.Fatalf("recheck ran=%v with %d registered request(s), want ran=true and 1 registered before recheck", rechecked.Load(), registeredAtRecheck.Load())
		}
		testwait.Until(t, "revoked key removed from keyReqs", func() bool {
			_, exists := openCount(e, gone.ID)
			return !exists
		})
		e.api.keyUse.mu.Lock()
		_, touched := e.api.keyUse.last[gone.ID]
		e.api.keyUse.mu.Unlock()
		if touched {
			t.Fatalf("rejected request left %s in keyUse", gone.ID)
		}
	})

	t.Run("regular route and caller note", func(t *testing.T) {
		e := newEnv(t)
		gone := makeKeyAs(t, e, token, "gone")
		var code, registeredAtRecheck int
		var rechecked bool
		e.api.cfg.Keys = &revokedAtTheDoor{
			KeyStore: e.api.cfg.Keys,
			id:       gone.ID,
			revoke: func() {
				code, _ = with(t, e, token, "DELETE", "/api/v0/keys/"+gone.ID, "")
			},
			onRecheck: func() {
				rechecked = true
				registeredAtRecheck, _ = openCount(e, gone.ID)
			},
		}
		req := httptest.NewRequest("GET", e.srv.URL+"/api/v0/sessions", nil)
		req.Header.Set("Authorization", "Bearer "+gone.Key)
		req, note := NoteCaller(req)
		rec := httptest.NewRecorder()
		e.api.ServeHTTP(rec, req)
		if code != http.StatusNoContent {
			t.Fatalf("revoke: %d", code)
		}
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /api/v0/sessions after door revoke: %d %s, want 401", rec.Code, rec.Body.String())
		}
		if !rechecked || registeredAtRecheck != 1 {
			t.Fatalf("recheck ran=%v with %d registered request(s), want ran=true and 1 registered before recheck", rechecked, registeredAtRecheck)
		}
		if note.Kind != "" || note.KeyName != "" {
			t.Fatalf("caller note stamped on rejected request: %+v", note)
		}
		if n, exists := openCount(e, gone.ID); exists {
			t.Fatalf("revoked key still has entry in keyReqs (len %d)", n)
		}
		e.api.keyUse.mu.Lock()
		_, touched := e.api.keyUse.last[gone.ID]
		e.api.keyUse.mu.Unlock()
		if touched {
			t.Fatalf("rejected request left %s in keyUse", gone.ID)
		}
	})

	t.Run("canceled context before stream headers sends no replay", func(t *testing.T) {
		e := newEnv(t)
		if _, _, err := e.store.Append(event.Event{ID: "evt_replay_1", Kind: "turn.started"}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest("GET", e.srv.URL+"/api/v0/events?store="+e.store.ID()+"&after=0", nil).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.api.ServeHTTP(rec, req)
		if rec.Body.Len() != 0 {
			t.Fatalf("canceled event stream wrote replay body: %q", rec.Body.String())
		}
	})
}

func TestSignInKeyIsNamedListedAndRevoked(t *testing.T) {
	srv, a, _ := signInEnv(t)
	const chrome = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	resp, body := trade(t, srv, a.NewSignInCode(), srv.URL, map[string]string{"User-Agent": chrome})
	var in SignedIn
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &in) != nil {
		t.Fatalf("the sign-in: %d %s", resp.StatusCode, body)
	}
	e := &env{srv: srv, api: a}
	l, raw := listKeysAs(t, e, in.Token)
	want := "cockpit, Chrome, " + a.cfg.Now().Local().Format("Jan 2")
	var id string
	for _, k := range l.Keys {
		if k.Name == want {
			id = k.ID
		}
	}
	if id == "" {
		t.Fatalf("no key named %q: %s", want, raw)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+id, ""); code != http.StatusNoContent {
		t.Fatalf("revoke the sign-in's key: %d %s", code, raw)
	}
	if code, _ := with(t, e, in.Token, "GET", "/api/v0/sessions", ""); code != http.StatusUnauthorized {
		t.Fatalf("the revoked sign-in key: %d", code)
	}
}

func TestSignInKeyName(t *testing.T) {
	day := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36":                 "cockpit, Chrome, Dec 9",
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0": "cockpit, Edge, Dec 9",
		"Mozilla/5.0 (Macintosh; rv:133.0) Gecko/20100101 Firefox/133.0":                                            "cockpit, Firefox, Dec 9",
		"Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15":             "cockpit, Safari, Dec 9",
		// A browser named only inside a comment is no product token.
		"Mozilla/5.0 (Chrome/1 Firefox/2) curl/8.0": "cockpit, Dec 9",
		"":                     "cockpit, Dec 9",
		"Evil/1 <script>, x\n": "cockpit, Dec 9",
	} {
		if got := signInKeyName(ua, day); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
}

// A job key of a Copy agent never makes, lists or revokes a key; a Direct
// agent's, acting for the person, does.
func TestCopyTurnCannotMakeAKey(t *testing.T) {
	grants := map[string]run.Grant{
		"abr_copy":   {Session: "s_asker", Turn: "t_copy", Root: "s_asker"},
		"abr_direct": {Session: "s_d", Turn: "t_direct", Root: "s_d"},
	}
	e, _ := rulesEnv(t, grants)
	seedReach(t, e.store)
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/v0/keys", `{"name":"mine"}`},
		{"GET", "/api/v0/keys", ""},
		{"DELETE", "/api/v0/keys/key_0000000000000001", ""},
	} {
		if code, raw := callAs(t, e, "abr_copy", c.method, c.path, c.body); code != http.StatusForbidden {
			t.Errorf("a Copy turn: %s %s: %d %s, want 403", c.method, c.path, code, raw)
		}
	}
	code, raw := callAs(t, e, "abr_direct", "POST", "/api/v0/keys", `{"name":"for the person"}`)
	var m MadeKey
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &m) != nil || m.Key == "" {
		t.Fatalf("a Direct turn makes a key: %d %s", code, raw)
	}
	if code, _ := with(t, e, m.Key, "GET", "/api/v0/sessions", ""); code != http.StatusOK {
		t.Fatalf("the Direct turn's key: %d", code)
	}
}

// The list names keys and never holds a value or a hash, and no event, no
// log line and no file of control holds a key's value.
func TestKeyValuesStayOutOfListRecordAndFiles(t *testing.T) {
	e := keyStack(t)
	var mu sync.Mutex
	var lines []string
	e.api.cfg.Logf = func(f string, a ...any) { mu.Lock(); lines = append(lines, fmt.Sprintf(f, a...)); mu.Unlock() }
	a, b := makeKeyAs(t, e, token, "one"), makeKeyAs(t, e, token, "two")
	for _, m := range []MadeKey{a, b} {
		if code, _ := with(t, e, m.Key, "GET", "/api/v0/sessions", ""); code != http.StatusOK {
			t.Fatalf("use: %d", code)
		}
	}
	l, raw := listKeysAs(t, e, token)
	if len(l.Keys) != 3 {
		t.Fatalf("list: %s", raw)
	}
	for _, m := range []MadeKey{a, b, {Name: "test", Key: token}} {
		if strings.Contains(raw, m.Key) || strings.Contains(raw, HashOf(m.Key)) {
			t.Errorf("the list holds %s's value or hash", m.Name)
		}
	}
	for _, k := range l.Keys {
		if k.LastUsed == nil {
			t.Errorf("%s: no last_used after a use", k.Name)
		}
	}
	values := []string{token, a.Key, strings.TrimPrefix(a.Key, "abp_"), b.Key, strings.TrimPrefix(b.Key, "abp_")}
	recs, err := e.store.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		for _, v := range values {
			if strings.Contains(string(r.Data), v) {
				t.Errorf("event %s holds a key's value", r.Kind)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, line := range lines {
		for _, v := range values {
			if strings.Contains(line, v) {
				t.Errorf("log line %q holds a key's value", line)
			}
		}
	}
	filepath.WalkDir(filepath.Dir(e.workdir), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(p)
		for _, v := range values {
			if strings.Contains(string(data), v) {
				t.Errorf("%s holds a key's value", p)
			}
		}
		return nil
	})
}
