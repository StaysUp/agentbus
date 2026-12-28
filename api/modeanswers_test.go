package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// forbidsOf are the forbid lines of key id, as text.
func forbidsOf(t *testing.T, e *env, id string) []string {
	t.Helper()
	code, raw := with(t, e, token, "GET", "/api/v0/keys/"+id, "")
	var k struct {
		Policy policy.Spec `json:"policy"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &k) != nil {
		t.Fatalf("key %s: %d %s", id, code, raw)
	}
	out := []string{}
	for _, r := range k.Policy.Forbid {
		out = append(out, r.String())
	}
	return out
}

var copyForbids = []string{"permissions", "applyWorkspace"}

// The create of an agent that works in a copy writes the two lines its mode used
// to hold, and shows them; one that says its own lines, or whose package does,
// gets those and no others; an agent that works in the folder as it is gets none.
func TestACopyAgentIsMadeWithItsForbids(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	for _, c := range []struct {
		name, body string
		want       []string
	}{
		{"copy", `{"name":"C","harness":"claude","access":"subscription","mode":"copy"}`, copyForbids},
		{"direct", `{"name":"D","harness":"claude","access":"subscription","mode":"direct"}`, []string{}},
		{"copy, its own empty policy", `{"name":"E","harness":"claude","access":"subscription","mode":"copy","policy":{}}`, []string{}},
		{"copy, its own policy", `{"name":"F","harness":"claude","access":"subscription","mode":"copy","policy":{"forbid":[{"action":"send"}]}}`, []string{"send"}},
	} {
		code, raw := with(t, e, token, "POST", "/api/v0/agents", c.body)
		var a SavedAgent
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &a) != nil || a.Policy == nil {
			t.Fatalf("%s: %d %s, want 201 with the key's policy", c.name, code, raw)
		}
		shown := []string{}
		for _, r := range a.Policy.Forbid {
			shown = append(shown, r.String())
		}
		if got := forbidsOf(t, e, a.KeyID); !slices.Equal(got, c.want) || !slices.Equal(shown, c.want) {
			t.Errorf("%s: its key forbids %q and the reply shows %q, want %q", c.name, got, shown, c.want)
		}
	}
}

// An edit that moves an agent into a copy writes the lines a new one gets, once,
// as one change of its key; the edit back takes none off, and says so.
func TestAnEditIntoACopyWritesItsForbids(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	id := saveAgentBody(t, e, `{"name":"D","harness":"claude","access":"subscription","mode":"direct","policy":{"forbid":[{"action":"send"},{"action":"permissions"}]}}`)
	put := func(mode string) SavedAgent {
		t.Helper()
		code, raw := with(t, e, token, "PUT", "/api/v0/agents/"+string(id), `{"name":"D","harness":"claude","access":"subscription","mode":"`+mode+`"}`)
		var a SavedAgent
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &a) != nil {
			t.Fatalf("mode %s: %d %s", mode, code, raw)
		}
		return a
	}
	want := []string{"send", "permissions", "applyWorkspace"}
	for _, c := range []struct{ mode, says string }{{"direct", ""}, {"copy", nowCopy}, {"copy", ""}, {"direct", nowDirect}, {"copy", nowCopy}} {
		a := put(c.mode)
		if c.says != "" && !slices.Contains(a.Warnings, c.says) || c.says == "" && len(a.Warnings) > 0 {
			t.Errorf("mode %s: warnings %q, want %q", c.mode, a.Warnings, c.says)
		}
	}
	key := agentKeyID(t, e, id)
	if got := forbidsOf(t, e, key); !slices.Equal(got, want) {
		t.Errorf("its key forbids %q, want %q", got, want)
	}
	k, err := e.q.Key(queue.DefaultTeam, key)
	if err != nil || k.Version != 2 {
		t.Errorf("its key is at version %d (%v), want 2: one change", k.Version, err)
	}
	// One whose lines its owner took off gets none back from another edit.
	opened := saveAgentBody(t, e, `{"name":"O","harness":"claude","access":"subscription","mode":"copy","policy":{}}`)
	if code, raw := with(t, e, token, "PUT", "/api/v0/agents/"+string(opened), `{"name":"O2","harness":"claude","access":"subscription","mode":"copy"}`); code != http.StatusOK {
		t.Fatalf("rename: %d %s", code, raw)
	}
	if got := forbidsOf(t, e, agentKeyID(t, e, opened)); len(got) != 0 {
		t.Errorf("a rename wrote %q on its key", got)
	}
}

// What a turn may do is its key's lines', and its workspace's mode changes no
// answer: the same agent gets the same one in a copy and in the folder as it is.
func TestTheModeDecidesNoAction(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	jobTurnTokens(e)
	direct := saveAgentBody(t, e, `{"name":"D","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	copier := saveAgentBody(t, e, `{"name":"C","harness":"claude","access":"subscription","mode":"copy"}`)
	opened := saveAgentBody(t, e, `{"name":"O","harness":"claude","access":"subscription","mode":"copy","policy":{}}`)
	bounded := saveAgentBody(t, e, `{"name":"B","harness":"claude","access":"subscription","mode":"copy","policy":{"forbid":[{"action":"read","on":"Session::*"},{"action":"stopTurn"}]}}`)
	other := e.newSession(t, t.TempDir(), true)
	otherTurn := startTurnOf(t, e, other, direct)
	turn := func(ag ids.AgentID, inCopy bool) string {
		return "tok_" + startTurnOf(t, e, e.newSession(t, t.TempDir(), inCopy), ag)
	}
	type ask struct{ method, path, body string }
	var (
		makeKey = ask{"POST", "/api/v0/keys", `{"name":"k"}`}
		secrets = ask{"GET", "/api/v0/secrets", ""}
		apply   = ask{"POST", "/api/v0/workspaces/" + e.workspaceOf(t, other) + "/apply", "{}"}
		read    = ask{"GET", "/api/v0/sessions/" + other, ""}
		rename  = ask{"PATCH", "/api/v0/sessions/" + other, `{"title":"x"}`}
		stop    = ask{"POST", "/api/v0/turns/" + otherTurn + "/stop", ""}
	)
	for _, c := range []struct {
		name  string
		tok   string
		a     ask
		allow bool
		line  string
	}{
		{"a copy agent makes a key", turn(copier, true), makeKey, false, "forbid permissions"},
		{"a copy agent lists the secrets", turn(copier, true), secrets, false, "forbid permissions"},
		{"a copy agent applies", turn(copier, true), apply, false, "forbid applyWorkspace"},
		{"a copy agent reads another session", turn(copier, true), read, true, ""},
		{"a copy agent renames another session", turn(copier, true), rename, true, ""},
		{"a copy agent whose key says nothing makes a key", turn(opened, true), makeKey, true, ""},
		{"and applies", turn(opened, true), apply, true, ""},
		{"a copy agent whose key says no reads another session", turn(bounded, true), read, false, "forbid read on Session::*"},
		{"nor stops one", turn(bounded, true), stop, false, "forbid stopTurn"},
		{"a direct agent makes a key in the folder", turn(direct, false), makeKey, true, ""},
		{"and in a copy", turn(direct, true), makeKey, true, ""},
		{"it applies from the folder", turn(direct, false), apply, true, ""},
		{"and from a copy", turn(direct, true), apply, true, ""},
		// The last, since it ends the turn.
		{"a copy agent stops another session's turn", turn(copier, true), stop, true, ""},
	} {
		code, raw := with(t, e, c.tok, c.a.method, c.a.path, c.a.body)
		if (code != http.StatusForbidden) != c.allow || !strings.Contains(raw, c.line) {
			t.Errorf("%s: %d %s, want allowed %v %q", c.name, code, raw, c.allow, c.line)
		}
	}
}

// A turn in a copy reads the stream of no session as any caller does, each event
// by the read that guards it: no key, no secret, and no folder but its own.
func TestACopyTurnsEventsAreGuarded(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	jobTurnTokens(e)
	folder := t.TempDir()
	readers := map[string]*eventReader{}
	for name, policy := range map[string]string{"C": "", "O": `,"policy":{}`} {
		ag := saveAgentBody(t, e, `{"name":"`+name+`","harness":"claude","access":"subscription","mode":"copy"`+policy+`}`)
		tok := "tok_" + startTurnOf(t, e, e.newSession(t, folder, true), ag)
		r := httptest.NewRequest("GET", "/api/v0/events", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		g, ok := e.api.authorized(r)
		if !ok {
			t.Fatalf("%s: no grant", name)
		}
		readers[name] = e.api.eventsFor(e.api.callerFor(g), "streamEvents")
	}
	ws, found, err := e.store.Workspace(ids.WorkspaceID(e.workspaceOf(t, e.newSession(t, folder, true))))
	if err != nil || !found {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		ev   event.Event
		c, o bool
	}{
		{"a secret", event.Event{Kind: event.SecretSet}, false, true},
		{"a key", event.Event{Kind: event.KeyCreated, KeyID: "key_1", KeyName: "k"}, false, true},
		{"another folder", event.Event{Kind: event.FolderRegistered, FolderRef: "fld_0000000000000000", Machine: ws.Machine}, false, false},
		{"its own folder", event.Event{Kind: event.FolderRegistered, FolderRef: ws.FolderRef, Machine: ws.Machine}, true, true},
		{"another session's", event.Event{Kind: event.TurnCompleted, Session: "s_other"}, true, true},
	} {
		data, err := json.Marshal(c.ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := readers["C"].reads(data); got != c.c {
			t.Errorf("%s: a copy agent reads it: %v, want %v", c.name, got, c.c)
		}
		if got := readers["O"].reads(data); got != c.o {
			t.Errorf("%s: one whose key forbids nothing reads it: %v, want %v", c.name, got, c.o)
		}
	}
}

// workspaceOf is the workspace of session s.
func (e *env) workspaceOf(t *testing.T, s string) string {
	t.Helper()
	ws, found, err := e.store.WorkspaceOf(ids.SessionID(s))
	if err != nil || !found {
		t.Fatalf("the workspace of %s: %v %v", s, found, err)
	}
	return string(ws)
}

// Control's own ons, over the record, are no caller's to remove.
func TestControlsOwnOnStays(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	on, err := e.q.RegisterRecordOn(queue.DefaultTeam, "workspace.applied", queue.Action{Queue: queue.KindPutAway}, "builtin/x", 0)
	if err != nil {
		t.Fatal(err)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/ons/"+on.ID, ""); code != http.StatusNotFound {
		t.Errorf("remove it: %d %s, want 404", code, raw)
	}
	if ons, err := e.q.ListOns(queue.DefaultTeam); err != nil || !slices.ContainsFunc(ons, func(o queue.On) bool { return o.ID == on.ID }) {
		t.Errorf("it is gone (%v): %+v", err, ons)
	}
}

// A workspace made of another's folders reads them off it, so the caller's key
// decides that read, on the sessions in it.
func TestFoldersOfIsARead(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	sess := e.newSession(t, t.TempDir(), true)
	ws := e.workspaceOf(t, sess)
	blind := keyWith(t, e, token, "blind", `"policy":{"forbid":[{"action":"read","on":"Session::`+sess+`"}]}`)
	body := `{"folders_of":{"workspace":"` + ws + `"}}`
	if code, raw := with(t, e, blind.Key, "POST", "/api/v0/workspaces", body); code != http.StatusForbidden || !strings.Contains(raw, "forbid read on Session::"+sess) {
		t.Errorf("a key that may not read it: %d %s, want 403 by its line", code, raw)
	}
	if code, raw := with(t, e, token, "POST", "/api/v0/workspaces", body); code != http.StatusCreated {
		t.Errorf("one that may: %d %s", code, raw)
	}
}

// Where a turn in a copy may put work: it opens no session in another's
// workspace, named or found from a folder, and takes no files from one, whatever
// its key holds. One that works in the folder as it is may.
func TestACopyTurnsWorkStaysInItsCopies(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	jobTurnTokens(e)
	lead := saveAgentBody(t, e, `{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	folder := t.TempDir()
	other, inPlace := e.newSession(t, t.TempDir(), true), e.newSession(t, folder, false)
	mine := e.newSession(t, folder, true)
	inCopy, inFolder := "tok_"+startTurnOf(t, e, mine, lead), "tok_"+startTurnOf(t, e, inPlace, lead)
	ws, _, err := e.store.Workspace(ids.WorkspaceID(e.workspaceOf(t, mine)))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, path, body, why string }{
		{"a session in another's copy", "/api/v0/sessions", `{"workspace":"` + e.workspaceOf(t, other) + `"}`, turnWorkspaceRefused},
		{"a session in the folder itself", "/api/v0/sessions", `{"agent":"` + string(lead) + `","folder_ref":"` + ws.FolderRef + `","machine":"` + ws.Machine + `"}`, turnWorkspaceRefused},
		{"a copy of another's copy", "/api/v0/workspaces", `{"from":{"workspace":"` + e.workspaceOf(t, other) + `","checkpoint":"base"}}`, fromOutsideReach},
	} {
		if code, raw := with(t, e, inCopy, "POST", c.path, c.body); code != http.StatusForbidden || !strings.Contains(raw, c.why) {
			t.Errorf("%s, from a copy: %d %s, want 403 %q", c.name, code, raw, c.why)
		}
		if code, raw := with(t, e, inFolder, "POST", c.path, c.body); code == http.StatusForbidden {
			t.Errorf("%s, from the folder: %d %s, want it let through", c.name, code, raw)
		}
	}
}
