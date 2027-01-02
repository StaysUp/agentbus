package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/settings"
)

// fileStoreIn is a file store in dir, which it makes.
func fileStoreIn(t *testing.T, dir string) filestore.Store {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return filestore.NewDisk(root)
}

// agentFilesEnv is a jobs env with one agent, and the folder of its file store.
type agentFilesEnv struct {
	*env
	dir string
	id  string
}

func newAgentFilesEnv(t *testing.T) agentFilesEnv {
	t.Helper()
	e := newJobsEnv(t)
	withAgents(t, e)
	x := agentFilesEnv{env: e, dir: t.TempDir()}
	e.api.cfg.Files = fileStoreIn(t, x.dir)
	x.id = string(saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Builder","harness":"claude","access":"subscription","mode":"direct"}`)).ID)
	return x
}

// file sends one call about the agent's file at path. match "" sends no If-Match.
func (x agentFilesEnv) file(t *testing.T, method, path, match, body string) (*http.Response, string) {
	t.Helper()
	r := x.req(t, method, "/api/v0/agents/"+x.id+"/files/"+path, strings.NewReader(body))
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	return do(t, r)
}

func (x agentFilesEnv) agent(t *testing.T) SavedAgent {
	t.Helper()
	return saveAgent(t, x.env, "GET", "/api/v0/agents/"+x.id, "")
}

// held says the store's folder holds the bytes of hash, whole or not.
func (x agentFilesEnv) held(hash string) bool {
	_, err := os.Stat(filepath.Join(x.dir, hash[:2], hash))
	return err == nil
}

const notText = "\x89PNG\x00\xff\xfe"

// A file is written with its bytes as the body, text or not, in a folder of its
// own or not. The agent's read lists it with its path, size and hash, GET answers
// the bytes, and each write moves the agent's version up. A file removed or
// replaced leaves the agent, and its bytes stay in the store.
func TestAnAgentsFileIsWrittenReadAndRemoved(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	was := x.agent(t)
	if was.Files != nil {
		t.Fatalf("a new agent has files: %+v", was.Files)
	}
	const logo = "skills/draw/img/logo.png"
	resp, raw := x.file(t, "PUT", logo, strconv.Quote(string(was.Version)), notText)
	var put AgentFile
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &put) != nil {
		t.Fatalf("PUT: %d %s", resp.StatusCode, raw)
	}
	f := homefiles.FileOf([]byte(notText))
	now := x.agent(t)
	if put.Path != logo || put.File != f || put.Version != string(now.Version) || now.Version == was.Version || resp.Header.Get("ETag") != strconv.Quote(put.Version) {
		t.Errorf("PUT answers %+v, ETag %s; the agent is at %s, was %s", put, resp.Header.Get("ETag"), now.Version, was.Version)
	}
	if resp, raw := x.file(t, "PUT", "CLAUDE.md", "", ""); resp.StatusCode != http.StatusOK {
		t.Errorf("an empty file, no If-Match: %d %s", resp.StatusCode, raw)
	}
	want := []AgentFile{{Path: "CLAUDE.md", File: homefiles.FileOf(nil)}, {Path: logo, File: f}}
	if got := x.agent(t).Files; !slices.Equal(got, want) {
		t.Errorf("the agent lists %+v, want %+v", got, want)
	}
	resp, raw = x.file(t, "GET", logo, "", "")
	if h := resp.Header; resp.StatusCode != 200 || raw != notText || h.Get("ETag") != strconv.Quote(string(x.agent(t).Version)) ||
		h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Disposition") != "attachment" {
		t.Errorf("GET: %d %q %v", resp.StatusCode, raw, h)
	}
	if _, raw := do(t, x.req(t, "GET", "/api/v0/agents", nil)); strings.Contains(raw, f.Hash) {
		t.Errorf("the list of agents lists files: %s", raw)
	}
	// An edit of the agent keeps its files.
	if a := saveAgent(t, x.env, "PUT", "/api/v0/agents/"+x.id, `{"name":"Builder","harness":"claude","access":"subscription","model":"opus","mode":"direct"}`); !slices.Equal(a.Files, want) {
		t.Errorf("after an edit of its model: %+v", a.Files)
	}

	at := x.agent(t).Version
	if resp, raw := x.file(t, "DELETE", logo, strconv.Quote(string(at)), ""); resp.StatusCode != http.StatusNoContent || raw != "" {
		t.Errorf("DELETE: %d %s", resp.StatusCode, raw)
	}
	if a := x.agent(t); a.Version == at || len(a.Files) != 1 {
		t.Errorf("after the DELETE: version %s, files %+v", a.Version, a.Files)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if resp, raw := x.file(t, m, logo, "", ""); resp.StatusCode != http.StatusNotFound || !strings.Contains(raw, noAgentFile) {
			t.Errorf("%s of a file that is gone: %d %s", m, resp.StatusCode, raw)
		}
	}
	if resp, _ := x.file(t, "PUT", "CLAUDE.md", "", "new"); resp.StatusCode != 200 || !x.held(f.Hash) || !x.held(homefiles.FileOf(nil).Hash) {
		t.Errorf("the bytes of a removed or a replaced file left the store (%d)", resp.StatusCode)
	}
}

// A write or a removal from an old read is refused and changes nothing, and its
// bytes are not kept.
func TestAnAgentsFileWriteFromAnOldRead(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	old := strconv.Quote(string(x.agent(t).Version))
	if resp, raw := x.file(t, "PUT", "CLAUDE.md", old, "one"); resp.StatusCode != 200 {
		t.Fatalf("PUT: %d %s", resp.StatusCode, raw)
	}
	now := x.agent(t)
	for _, c := range []struct {
		method, match string
		want          int
	}{{"PUT", old, 412}, {"DELETE", old, 412}, {"PUT", "1", 428}, {"DELETE", "1", 428}} {
		resp, raw := x.file(t, c.method, "CLAUDE.md", c.match, "two")
		if c.method == "DELETE" {
			resp, raw = x.file(t, c.method, "CLAUDE.md", c.match, "")
		}
		if resp.StatusCode != c.want {
			t.Errorf("%s with If-Match %s: %d %s, want %d", c.method, c.match, resp.StatusCode, raw, c.want)
		}
	}
	if a := x.agent(t); a.Version != now.Version || !slices.Equal(a.Files, now.Files) {
		t.Errorf("a refused write changed the agent: %+v, was %+v", a.Files, now.Files)
	}
	if x.held(homefiles.FileOf([]byte("two")).Hash) {
		t.Error("a refused write's bytes were kept")
	}
}

// Each limit refuses the write that is over it, says which it is, and saves
// nothing. The write that reaches it is taken.
func TestAnAgentsFileLimits(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	mib := strings.Repeat("x", 1<<20)
	refused := func(what, path, body, why string, want int) {
		t.Helper()
		was := x.agent(t)
		resp, raw := x.file(t, "PUT", path, "", body)
		if resp.StatusCode != want || !strings.Contains(raw, why) {
			t.Errorf("%s: %d %.200s, want %d %q", what, resp.StatusCode, raw, want, why)
		}
		if a := x.agent(t); a.Version != was.Version || len(a.Files) != len(was.Files) || x.held(homefiles.FileOf([]byte(body)).Hash) {
			t.Errorf("%s: the refused write was saved", what)
		}
	}
	for i := range 16 {
		if resp, raw := x.file(t, "PUT", "skills/big/"+strconv.Itoa(i), "", mib); resp.StatusCode != 200 {
			t.Fatalf("file %d of 1 MiB: %d %s", i, resp.StatusCode, raw)
		}
	}
	refused("a byte over 1 MiB", "CLAUDE.md", mib+"x", "1 MiB", http.StatusRequestEntityTooLarge)
	refused("a byte over 16 MiB", "CLAUDE.md", "y", "16 MiB", http.StatusBadRequest)

	many := map[string]homefiles.File{}
	for i := range 2000 {
		many["skills/many/"+strconv.Itoa(i)] = homefiles.FileOf([]byte("z"))
	}
	ag, err := x.api.cfg.Agents.Create(agents.Fields{Name: "Full", Harness: "claude", Access: agents.Subscription, Mode: settings.ModeDirect, Files: many})
	if err != nil {
		t.Fatal(err)
	}
	x.id = string(ag.ID)
	refused("file 2,001", "CLAUDE.md", "y", "2,000", http.StatusBadRequest)
	if resp, raw := x.file(t, "PUT", "skills/many/0", "", "other"); resp.StatusCode != 200 {
		t.Errorf("one of the 2,000 written anew: %d %s", resp.StatusCode, raw)
	}
}

// Only the paths the tool's registry entry names are taken: no login, no setting
// and nothing outside. The refusal never says the path back.
func TestAnAgentsFilePathsAreTheTools(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	for _, p := range []string{"settings.json", ".credentials.json", ".claude.json", "plugins/p/a.sh", "skills/loose.sh", "skills/a/.env",
		"..%2f..%2fx.md", "a%2f..%2f..%2fb.md", "%2fetc%2fx.md", "a%5cb.md", "a%00.md"} {
		resp, raw := x.file(t, "PUT", p, "", "MARK")
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s: %d %s, want 400", p, resp.StatusCode, raw)
		}
		if last := p[strings.LastIndexAny(p, "/f")+1:]; len(last) > 4 && strings.Contains(raw, last) {
			t.Errorf("the refusal of %s says the path: %s", p, raw)
		}
	}
	if a := x.agent(t); len(a.Files) != 0 {
		t.Errorf("saved: %+v", a.Files)
	}
	// An agent whose home is the person's has none.
	x.id = string(saveAgent(t, x.env, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Mine","harness":"claude","access":"subscription","mode":"direct","home":"person"}`)).ID)
	if resp, raw := x.file(t, "PUT", "CLAUDE.md", "", "x"); resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, agents.FilesNeedHome) {
		t.Errorf("a file in the person's home: %d %s", resp.StatusCode, raw)
	}
}

// A body of an agent that carries files, or memory as up to 0.8.2, is refused
// and says where they go: never taken with its texts left out.
func TestAnAgentsBodyCarriesNoFiles(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	for _, k := range []string{"memory", "files"} {
		body := `{"name":"Builder","harness":"claude","access":"subscription","mode":"direct","` + k + `":{"CLAUDE.md":"x"}}`
		if code, raw := with(t, x.env, token, "PUT", "/api/v0/agents/"+x.id, body); code != http.StatusBadRequest || !strings.Contains(raw, filesApart) {
			t.Errorf("PUT with %s: %d %s", k, code, raw)
		}
		if code, raw := with(t, x.env, token, "POST", "/api/v0/agents", `{"from":{"package":"builder"},"`+k+`":{"CLAUDE.md":"x"}}`); code != http.StatusBadRequest || !strings.Contains(raw, filesApart) {
			t.Errorf("POST with %s: %d %s", k, code, raw)
		}
	}
}

// Who may change the agent's fields may change its files, and nobody else.
func TestAnAgentsFileIsChangedByWhoMayChangeIt(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	if resp, _ := x.file(t, "PUT", "CLAUDE.md", "", "one"); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	edit := `{"name":"Builder","harness":"claude","access":"subscription","mode":"direct"}`
	base := "/api/v0/agents/" + x.id
	for name, policy := range map[string]string{
		"no edits":        `"policy":{"forbid":[{"action":"updateAgent"}]}`,
		"not this one":    `"policy":{"forbid":[{"action":"updateAgent","on":"Agent::` + x.id + `"}]}`,
		"beside it, open": ``,
	} {
		k := keyWith(t, x.env, token, name, policy).Key
		want, _ := with(t, x.env, k, "PUT", base, edit)
		if want < 400 {
			t.Fatalf("%s: the edit of the agent is taken: %d", name, want)
		}
		if code, raw := with(t, x.env, k, "PUT", base+"/files/CLAUDE.md", "two"); code != want {
			t.Errorf("%s: PUT of a file %d %s, the agent's edit %d", name, code, raw, want)
		}
		if code, raw := with(t, x.env, k, "DELETE", base+"/files/CLAUDE.md", ""); code != want {
			t.Errorf("%s: DELETE of a file %d %s, the agent's edit %d", name, code, raw, want)
		}
		see, _ := with(t, x.env, k, "GET", base, "")
		if code, raw := with(t, x.env, k, "GET", base+"/files/CLAUDE.md", ""); code != see {
			t.Errorf("%s: GET of a file %d %s, of the agent %d", name, code, raw, see)
		}
	}
	if resp, raw := x.file(t, "GET", "CLAUDE.md", "", ""); resp.StatusCode != 200 || raw != "one" {
		t.Errorf("after them: %d %q", resp.StatusCode, raw)
	}
}

// readBody is a body that says how much of it was read.
type readBody struct {
	io.Reader
	n int
}

func (b *readBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.n += n
	return n, err
}

// Who may write a file is asked before its body is read, and so before its bytes
// are kept: the store holds nothing new after a refusal, whatever its size. A key
// that may not see the agent gets the answer an agent that is not there gets. One
// that sees it and is not above it learns nothing of its version or its files.
func TestAnAgentsFileIsRefusedBeforeItIsRead(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	dir := t.TempDir()
	x.api.cfg.Files = fileStoreIn(t, dir)
	id, bob := string(x.agentBy(t, token, "Drawer")), x.bob.key.Key
	if code, raw := with(t, x.env, token, "PUT", "/api/v0/agents/"+id+"/files/CLAUDE.md", "one"); code != 200 {
		t.Fatal(code, raw)
	}
	entries := func() (out []string) {
		t.Helper()
		err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
			out = append(out, p)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	was := entries()
	put := func(key, id, path, match, body string) (int, string, int) {
		t.Helper()
		b := &readBody{Reader: strings.NewReader(body)}
		r := httptest.NewRequest("PUT", x.srv.URL+"/api/v0/agents/"+id+"/files/"+path, b)
		r.ContentLength = int64(len(body))
		r.Header.Set("Authorization", "Bearer "+key)
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		w := httptest.NewRecorder()
		x.api.ServeHTTP(w, r)
		return w.Code, w.Body.String(), b.n
	}
	big := strings.Repeat("x", 1<<20+1)
	type refused struct {
		name, key, path, match, body string
		code                         int
		raw                          string
	}
	check := func(cases ...refused) {
		t.Helper()
		for _, c := range cases {
			code, raw, read := put(c.key, id, c.path, c.match, c.body)
			if code != c.code || c.raw != "" && raw != c.raw {
				t.Errorf("%s: %d %s, want %d %s", c.name, code, raw, c.code, c.raw)
			}
			if read != 0 {
				t.Errorf("%s: %d bytes of the body were read", c.name, read)
			}
		}
	}
	// Bob does not see it.
	code, none, _ := put(bob, "a_0123456789abcdef", "CLAUDE.md", "", "two")
	if code != http.StatusNotFound {
		t.Fatalf("an agent that is not there: %d %s", code, none)
	}
	check(refused{"hidden", bob, "CLAUDE.md", "", "two", 404, none},
		refused{"hidden, too big", bob, "CLAUDE.md", "", big, 404, none},
		refused{"hidden, a stale If-Match", bob, "CLAUDE.md", `"0"`, "two", 404, none},
		refused{"hidden, no such path", bob, "settings.json", "", "two", 404, none},
		refused{"its owner, a stale If-Match", token, "CLAUDE.md", `"0"`, "two", http.StatusPreconditionFailed, ""},
		refused{"its owner, no such path", token, "settings.json", "", "two", http.StatusBadRequest, ""})
	// Shared with him, to change too: his key is still not above its.
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Agent::Drawer"}, policy.Rule{Action: "permissions", On: "Agent::Drawer"}))
	if code, raw := with(t, x.env, bob, "GET", "/api/v0/agents/"+id, ""); code != 200 {
		t.Fatalf("the agent shared: %d %s", code, raw)
	}
	_, above, _ := put(bob, id, "CLAUDE.md", "", "two")
	check(refused{"not above it", bob, "CLAUDE.md", "", "two", 403, above},
		refused{"not above it, too big", bob, "CLAUDE.md", "", big, 403, above},
		refused{"not above it, a stale If-Match", bob, "CLAUDE.md", `"0"`, "two", 403, above},
		refused{"not above it, no such path", bob, "settings.json", "", "two", 403, above})
	if now := entries(); !slices.Equal(now, was) {
		t.Errorf("the store holds %q after the refusals, want %q", now, was)
	}
}

// A file the store no longer holds whole is not answered: fixed words that name
// neither its hash nor its path. A PUT of the same bytes puts it right.
func TestADamagedAgentsFile(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	const path, text = "skills/a/SKILL.md", "the whole text"
	x.file(t, "PUT", path, "", text)
	h := homefiles.FileOf([]byte(text)).Hash
	p := filepath.Join(x.dir, h[:2], h)
	if err := os.WriteFile(p, []byte("the whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, raw := x.file(t, "GET", path, "", "")
	if resp.StatusCode != 500 || !strings.Contains(raw, fileDamaged) || strings.Contains(raw, h) || strings.Contains(raw, "SKILL") || strings.Contains(raw, "whole\"") {
		t.Errorf("damaged: %d %s", resp.StatusCode, raw)
	}
	if resp, _ := x.file(t, "PUT", path, "", text); resp.StatusCode != 200 {
		t.Errorf("PUT again: %d", resp.StatusCode)
	}
	if resp, raw := x.file(t, "GET", path, "", ""); resp.StatusCode != 200 || raw != text {
		t.Errorf("after it: %d %q", resp.StatusCode, raw)
	}
}

// read_api shows a file that is text and says when one is not. call_api writes
// none: its body is JSON, and would be the file.
func TestAnAgentsFileThroughAToolCall(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	x.file(t, "PUT", "CLAUDE.md", "", "plain rules")
	x.file(t, "PUT", "skills/a/logo.png", "", notText)
	base := "/api/v0/agents/" + x.id + "/files/"
	if v := callAPI(t, x.env, token, "GET", base+"CLAUDE.md", ""); !strings.Contains(resultText(v), "plain rules") {
		t.Errorf("text: %q", resultText(v))
	}
	if v := callAPI(t, x.env, token, "GET", base+"skills/a/logo.png", ""); dig(v, "result", "isError") != true || !strings.Contains(resultText(v), "not text") {
		t.Errorf("not text: %q", resultText(v))
	}
	was := x.agent(t).Version
	if v := callAPI(t, x.env, token, "PUT", base+"CLAUDE.md", `{"a":1}`); dig(v, "result", "isError") != true || x.agent(t).Version != was {
		t.Errorf("a PUT by call_api: %q", resultText(v))
	}
}

// LoggedPath leaves an agent's file's own path out however the address is written,
// and no other path.
func TestLoggedPath(t *testing.T) {
	t.Parallel()
	const hidden, other = "/api/v0/agents/a_1/files/...", "/api/v0/agents/.../files/..."
	for in, want := range map[string]string{
		"/api/v0/agents/a_1/files/skills/a/b%20c.md":   hidden,
		"/api/v0/agents/a_1/%66iles/MARK.md":           hidden,
		"/api/v0/%61gents/a_1/files/MARK.md":           hidden,
		"/%61pi/v0/agents/%61_1/files/%4dARK.md":       hidden,
		"/api/v0/agents/a_1/files%2fMARK.md":           hidden,
		"/api/v0/agents/a_1%2Ffiles/MARK.md":           hidden,
		"/api//v0/agents///a_1//files//MARK.md":        other,
		"/api/v0/agents/a_1/./files/x/../MARK.md":      other,
		"/api/v0/agents/a_1/files/../../MARK.md":       hidden,
		"/api/v0/agents/a_1/files/%2e%2e/%2e%2e/MARK":  hidden,
		"/api/v0/./agents/a_1/files/../../../MARK.md":  other,
		"//api/v0/agents/a_1/x/files/MARK.md":          other,
		"/api/v0/agents/a%0a1/files/MARK.md":           "/api/v0/agents/a%0A1/files/...",
		"/api/v0/agents/a_1":                           "/api/v0/agents/a_1",
		"/api/v0/sessions/s/files/x":                   "/api/v0/sessions/s/files/x",
		"/api/v0/integrations/c/http/agents/a/files/r": "/api/v0/integrations/c/http/agents/a/files/r",
		"/api/v0/integrations/../agents/a_1/files/r":   other,
		"/api/v0/integrations/x%20y/http/files/%66oo/": "/api/v0/integrations/x%20y/http/files/%66oo/",
	} {
		if got := LoggedPath(httptest.NewRequest("GET", in, nil)); got != want {
			t.Errorf("LoggedPath(%s) = %s, want %s", in, got, want)
		}
	}
}

// Both writes of a file ask the same things in the same order: whether the caller sees
// the agent, whether its key is above the agent's, the version, the path, then the
// file. One who may not write gets one answer whatever it sends, so it learns none
// of the last three.
func TestAnAgentsFileWritesAskOneOrder(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.api.cfg.Files = fileStoreIn(t, t.TempDir())
	id, hidden := string(x.agentBy(t, token, "Drawer")), string(x.agentBy(t, token, "Secret"))
	own := "tok_" + x.turnBy(t, token, `{"agent":"Drawer","prompt":"hi"`+`}`).Turn
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Agent::Drawer"}, policy.Rule{Action: "permissions", On: "Agent::Drawer"}))
	beside := x.bob.key.Key
	below := makeKeyAs(t, x.env, own, "below").Key
	for _, agent := range []string{id, hidden} {
		if code, raw := with(t, x.env, token, "PUT", "/api/v0/agents/"+agent+"/files/CLAUDE.md", "one"); code != 200 {
			t.Fatal(code, raw)
		}
	}
	send := func(key, agent, method, path, match string) (int, string) {
		t.Helper()
		var body io.Reader
		if method == "PUT" {
			body = strings.NewReader("two")
		}
		r := x.req(t, method, "/api/v0/agents/"+agent+"/files/"+path, body)
		r.Header.Set("Authorization", "Bearer "+key)
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		resp, raw := do(t, r)
		return resp.StatusCode, raw
	}
	const stale = `"0"`
	asks := []struct {
		name, path, match string
		put, remove       int // for who may write
	}{
		{"a stale version", "CLAUDE.md", stale, 412, 412},
		{"a stale version, and a path not taken", "settings.json", stale, 412, 412},
		{"a stale version, and no such file", "other.md", stale, 412, 412},
		{"a path not taken", "settings.json", "", 400, 400},
		{"no such file", "other.md", "", 200, 404},
		{"the file", "CLAUDE.md", "", 200, 204},
	}
	for _, who := range []struct {
		name, key, agent string
		code             int // 0: may write
	}{
		{"a key beside", beside, id, 403}, {"a key below", below, id, 403}, {"a key that cannot see it", beside, hidden, 404},
		{"the agent's own key", own, id, 0}, {"the key above", token, id, 0},
	} {
		one := ""
		for _, method := range []string{"PUT", "DELETE"} {
			for _, ask := range asks {
				want := who.code
				if want == 0 {
					if want = ask.put; method == "DELETE" {
						want = ask.remove
					}
				}
				code, raw := send(who.key, who.agent, method, ask.path, ask.match)
				if code != want {
					t.Errorf("%s, %s, %s: %d %s, want %d", who.name, method, ask.name, code, raw, want)
				}
				if who.code == 0 {
					continue
				}
				if one == "" {
					one = raw
				}
				if raw != one {
					t.Errorf("%s, %s, %s: %s, and before %s", who.name, method, ask.name, raw, one)
				}
			}
			if who.code == 0 { // each call finds the same files
				send(token, id, "DELETE", "other.md", "")
				send(token, id, "PUT", "CLAUDE.md", "")
			}
		}
	}
}

// An agent from a package is refused before the bytes of its files are kept, for all
// that can be known from the request: the store holds nothing new.
func TestAnAgentRefusedKeepsNoFiles(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	none := keyWith(t, x.env, token, "makes none", `"policy":{"allow":[{"action":"read"},{"action":"permissions"}],"forbid":[{"action":"createAgent"}]}`).Key
	narrow := keyWith(t, x.env, token, "narrow", `"policy":{"allow":[{"action":"read"},{"action":"permissions"}]}`).Key
	body := func(more string) string {
		file, _ := json.Marshal(`{"package":"p","kind":"agent","version":1,"title":"P","description":"P.","spec":{"name":"Packed","harness":"claude","access":"subscription","mode":"direct","files":{"CLAUDE.md":"kept?\n"}}}`)
		return `{"file":` + string(file) + more + `}`
	}
	kept := homefiles.FileOf([]byte("kept?\n")).Hash
	for _, c := range []struct {
		name, key, more string
		code            int
		why             string
	}{
		{"the person's home", token, `,"home":"person"`, 400, agents.FilesNeedHome},
		{"a name taken", token, `,"name":"builder"`, 400, ""},
		{"a name of a command", token, `,"name":"*"`, 400, ""},
		{"no right to make one", none, ``, 403, ""},
		{"lines its maker has not", narrow, `,"policy":{"allow":[{"action":"delete"}]}`, 403, ""},
	} {
		code, raw := with(t, x.env, c.key, "POST", "/api/v0/agents", body(c.more))
		if code != c.code || !strings.Contains(raw, c.why) {
			t.Errorf("%s: %d %s, want %d %s", c.name, code, raw, c.code, c.why)
		}
		if x.held(kept) {
			t.Fatalf("%s: the refused agent's file is in the store", c.name)
		}
	}
	if code, raw := with(t, x.env, narrow, "POST", "/api/v0/agents", body("")); code != 201 || !x.held(kept) {
		t.Errorf("one that is taken: %d %s, its file held %v", code, raw, x.held(kept))
	}
}

// readUntil notes the read deadlines a request is given.
type readUntil struct {
	*httptest.ResponseRecorder
	at []time.Time
}

func (d *readUntil) SetReadDeadline(t time.Time) error {
	d.at = append(d.at, t)
	return nil
}

// A file's body has the time its size needs on a slow line. One sent in chunks does
// not say its size, and has the largest file's: it was given none, and was cut.
func TestAnAgentsFileHasTheTimeItNeedsToArrive(t *testing.T) {
	t.Parallel()
	x := newAgentFilesEnv(t)
	for size, more := range map[int64]time.Duration{-1: 128 * time.Second, 8 << 10: time.Second, 1 << 20: 128 * time.Second, 1 << 40: 128 * time.Second} {
		r := httptest.NewRequest("PUT", x.srv.URL+"/api/v0/agents/"+x.id+"/files/CLAUDE.md", strings.NewReader("x"))
		r.ContentLength = size
		r.Header.Set("Authorization", "Bearer "+token)
		w := &readUntil{ResponseRecorder: httptest.NewRecorder()}
		from := clock.Now()
		x.api.ServeHTTP(w, r)
		to, want := clock.Now(), x.api.cfg.BodyTimeout+more
		if len(w.at) != 1 || w.at[0].Before(from.Add(want)) || w.at[0].After(to.Add(want)) {
			t.Errorf("a body of %d bytes may arrive until %v, want %v after %v", size, w.at, want, from)
		}
	}
}
