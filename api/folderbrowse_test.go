package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// A listing and a make are folder jobs to the machine, answered 202 at once;
// the check reads checking until the runner ends the job, then listed or
// made with what it answered, or refused. Bad bodies are refused before any
// job.
func TestFolderBrowseRoutes(t *testing.T) {
	t.Parallel()
	at := time.Now()
	e := newJobsEnvAt(t, func() time.Time { return at })
	_, machine := e.folderRef(t, t.TempDir())
	post := func(path, body string) (int, FolderCheck, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "POST", path, strings.NewReader(body)))
		var c FolderCheck
		_ = json.Unmarshal([]byte(raw), &c)
		return resp.StatusCode, c, raw
	}
	read := func(id string) (FolderCheck, string) {
		t.Helper()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/folder-checks/"+id, nil))
		var c FolderCheck
		if resp.StatusCode != 200 || json.Unmarshal([]byte(raw), &c) != nil {
			t.Fatalf("GET /api/v0/folder-checks/%s: %d %s", id, resp.StatusCode, raw)
		}
		return c, raw
	}
	end := func(id string, args []string, f queue.Finish) {
		t.Helper()
		j, a, ok, _, err := e.q.Take(e.reporter, time.Minute, queue.LaneFolders)
		if err != nil || !ok || j.ID != id || !slices.Equal(j.Spec.FolderArgs, args) {
			t.Fatalf("take: %+v %v %v, want %s with %q", j.Spec, ok, err, id, args)
		}
		if _, _, err := e.q.Start(e.reporter, a.ID, a.Number, time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, err := e.q.End(e.reporter, a.ID, a.Number, f); err != nil {
			t.Fatal(err)
		}
	}

	// No path: the home, as ~ for the runner to expand.
	code, c, raw := post("/api/v0/folder-lists", `{}`)
	if code != http.StatusAccepted || c.State != CheckChecking || c.Machine != machine || !strings.HasPrefix(c.Job, "job_") {
		t.Fatalf("POST /api/v0/folder-lists: %d %s", code, raw)
	}
	if got, _ := read(c.Job); got.State != CheckChecking {
		t.Fatalf("before the runner: %+v", got)
	}
	end(c.Job, []string{"~"}, queue.Finish{Status: queue.Finished,
		Result: json.RawMessage(`{"listing":{"path":"/home/me","parent":"/home","home":"/home/me","folders":[]}}`)})
	got, raw := read(c.Job)
	if got.State != CheckListed || got.Path != "/home/me" || got.Parent != "/home" || got.Home != "/home/me" || got.Folders == nil || len(*got.Folders) != 0 {
		t.Fatalf("the listing: %s", raw)
	}
	if !strings.Contains(raw, `"folders":[]`) {
		t.Fatalf("an empty listing leaves folders out: %s", raw)
	}

	// A path; the runner refuses it.
	_, c, _ = post("/api/v0/folder-lists", `{"path":"/srv/x","machine":"`+machine+`"}`)
	end(c.Job, []string{"/srv/x"}, queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
		Result: json.RawMessage(`{"refused":"the folder is a file, not a directory","status":400}`)})
	if got, _ := read(c.Job); got.State != CheckRefused || got.Refused != "the folder is a file, not a directory" || got.Path != "" {
		t.Fatalf("a refused listing: %+v", got)
	}

	// A make: the folder and the name ride the take; made with its path.
	code, c, raw = post("/api/v0/folder-makes", `{"path":"~/code","name":"fresh","idempotency_key":"m1"}`)
	if code != http.StatusAccepted || c.State != CheckChecking {
		t.Fatalf("POST /api/v0/folder-makes: %d %s", code, raw)
	}
	if code, again, _ := post("/api/v0/folder-makes", `{"path":"~/code","name":"fresh","idempotency_key":"m1"}`); code != http.StatusAccepted || again.Job != c.Job {
		t.Fatalf("a retry: %d %+v", code, again)
	}
	if code, _, raw := post("/api/v0/folder-makes", `{"path":"~/code","name":"other","idempotency_key":"m1"}`); code != http.StatusConflict {
		t.Fatalf("the key with another name: %d %s", code, raw)
	}
	end(c.Job, []string{"~/code", "fresh"}, queue.Finish{Status: queue.Finished, Result: json.RawMessage(`{"made":"/home/me/code/fresh"}`)})
	if got, _ := read(c.Job); got.State != CheckMade || got.Path != "/home/me/code/fresh" || got.FolderRef != "" || got.Folders != nil {
		t.Fatalf("the make: %+v", got)
	}

	// What the runner answered is held for FolderKeep, then the check says
	// to send it again.
	at = at.Add(queue.FolderKeep + time.Second)
	if _, err := e.q.Sweep(); err != nil {
		t.Fatal(err)
	}
	if got, _ := read(c.Job); got.State != CheckRefused || got.Refused != browseGone || got.Path != "" {
		t.Fatalf("past FolderKeep: %+v", got)
	}

	// Refused before any job.
	for path, bodies := range map[string][]string{
		"/api/v0/folder-lists": {`{"path":"relative"}`, `{"path":"~other"}`, `[]`, `{"machine":"nope"}`},
		"/api/v0/folder-makes": {`{"name":"x"}`, `{"path":"relative","name":"x"}`, `{"path":"/x"}`, `{"path":"/x","name":"."}`,
			`{"path":"/x","name":".."}`, `{"path":"/x","name":"a/b"}`, `{"path":"/x","name":"` + strings.Repeat("n", 256) + `"}`},
	} {
		for _, body := range bodies {
			if code, _, raw := post(path, body); code != http.StatusBadRequest {
				t.Errorf("POST %s %s: %d %s", path, body, code, raw)
			}
		}
	}
	if j, _, ok, _, _ := e.q.Take(e.reporter, time.Minute, queue.LaneFolders); ok {
		t.Fatalf("a refused body queued %+v", j.Spec)
	}
	// A machine not online is said at once.
	if code, _, raw := post("/api/v0/folder-lists", `{"machine":"con_ffffffffffffffff"}`); code != http.StatusServiceUnavailable {
		t.Fatalf("an offline machine: %d %s", code, raw)
	}
}

// A turn token lists or makes a folder only where its reach is the whole
// machine, as it types one: a Direct session's. A copy turn is refused, and
// may not read a check of the machine either.
func TestFolderBrowseHeldToTurnReach(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	grants := map[string]run.Grant{}
	e.api.cfg.RunnerTokens = fakeTurns(e.store, grants)
	held, machine := e.folderRef(t, t.TempDir())
	copySess := e.makeSession(t, e.makeWorkspace(t, held, machine, true))
	directSess := e.makeSession(t, e.makeWorkspace(t, held, machine, false))
	grants["tok_copy"] = run.Grant{Session: copySess, Turn: "t_copy", Root: copySess}
	grants["tok_direct"] = run.Grant{Session: directSess, Turn: "t_direct", Root: directSess}
	bodies := map[string]string{"/api/v0/folder-lists": `{}`, "/api/v0/folder-makes": `{"path":"/x","name":"y"}`}
	for path, body := range bodies {
		if code, raw := callAs(t, e, "tok_copy", "POST", path, body); code != http.StatusForbidden || !strings.Contains(raw, agentPathRefused) {
			t.Errorf("a copy turn's POST %s: %d %s", path, code, raw)
		}
	}
	if j, _, ok, _, _ := e.q.Take(e.reporter, time.Minute, queue.LaneFolders); ok {
		t.Fatalf("a refused turn queued %+v", j.Spec)
	}
	for path, body := range bodies {
		code, raw := callAs(t, e, "tok_direct", "POST", path, body)
		var c FolderCheck
		if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &c) != nil {
			t.Fatalf("a direct turn's POST %s: %d %s", path, code, raw)
		}
		if code, raw := callAs(t, e, "tok_copy", "GET", "/api/v0/folder-checks/"+c.Job, ""); code != http.StatusNotFound {
			t.Errorf("a copy turn read the check of %s: %d %s", path, code, raw)
		}
		if code, raw := callAs(t, e, "tok_direct", "GET", "/api/v0/folder-checks/"+c.Job, ""); code != http.StatusOK {
			t.Errorf("a direct turn's check of %s: %d %s", path, code, raw)
		}
	}
}
