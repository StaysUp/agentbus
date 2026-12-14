package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

func TestKeyPolicyDefaultsAndList(t *testing.T) {
	e := narrowKeyEnv(t)
	for _, mode := range []string{"", "direct", "copy", "sandbox"} {
		body := `{"name":"policy test"}`
		if mode != "" {
			body = fmt.Sprintf(`{"name":"policy test","policy":%q}`, mode)
		}
		code, raw := with(t, e, token, "POST", "/api/v0/keys", body)
		var made MadeKey
		want := mode
		if want == "" {
			want = "direct"
		}
		if code != 201 || json.Unmarshal([]byte(raw), &made) != nil || made.Policy != want {
			t.Fatalf("policy %q: %d %s", mode, code, raw)
		}
		r := e.req(t, "GET", "/api/v0/sessions", nil)
		r.Header.Set("Authorization", "Bearer "+made.Key)
		g, ok := e.api.authorized(r)
		if !ok || g.Policy.Mode != want || g.Actions != run.FromPolicy(policy.Of(want)) || (g.Reach == nil) != (want != "direct") {
			t.Fatalf("grant: %+v", g)
		}
		list, _ := listKeysAs(t, e, token)
		found := false
		for _, k := range list.Keys {
			if k.ID == made.ID {
				found = k.Policy == want && k.MadeBy != ""
			}
		}
		if !found {
			t.Fatal("list lost key policy or maker")
		}
	}
	for _, mode := range []string{"unknown", "COPY", "copy\n"} {
		code, raw := with(t, e, token, "POST", "/api/v0/keys", fmt.Sprintf(`{"name":"invalid","policy":%q}`, mode))
		if code != 400 || !strings.Contains(raw, "policy must be direct, copy or sandbox") {
			t.Fatalf("invalid policy: %d %s", code, raw)
		}
	}
}

func TestNarrowKeyOwnWorkAndDescendants(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy")
	other := narrowKey(t, e, "copy")
	ref, machine := e.folderRef(t, t.TempDir())
	own := narrowSession(t, e, key.Key, ref, machine, "copy")
	foreign := narrowSession(t, e, other.Key, ref, machine, "copy")
	ws, _, _, _ := e.store.SessionWorkspace(own)
	for _, noun := range []struct {
		kind event.Kind
		id   string
	}{{event.WorkspaceCreated, ws}, {event.SessionCreated, own}} {
		made, found, err := e.store.Creation(noun.kind, noun.id)
		if err != nil || !found || made.KeyID != key.ID || made.KeyName != key.Name {
			t.Fatalf("creation provenance: %+v %v %v", made, found, err)
		}
	}
	// A real queued job anchors the token's liveness, and its API creations
	// carry origin. The key must follow that record at each generation.
	code, raw := with(t, e, key.Key, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"work"}`, own))
	var turn Started
	if code != 202 || json.Unmarshal([]byte(raw), &turn) != nil {
		t.Fatalf("turn: %d %s", code, raw)
	}
	e.api.cfg.RunnerTokens = fakeTurns(e.store, map[string]run.Grant{"tok_descendant": {Session: own, Turn: turn.Turn, Root: own, Policy: policy.Of(policy.Copy)}})
	descendant := narrowSession(t, e, "tok_descendant", ref, machine, "copy")
	// A second generation is made from the first generation's session.
	e.api.cfg.RunnerTokens = fakeTurns(e.store, map[string]run.Grant{"tok_descendant": {Session: descendant, Turn: turn.Turn, Root: own, Policy: policy.Of(policy.Copy)}})
	grandchild := narrowSession(t, e, "tok_descendant", ref, machine, "copy")
	for _, s := range []string{own, descendant, grandchild} {
		if code, raw := with(t, e, key.Key, "GET", "/api/v0/sessions/"+s, ""); code != 200 {
			t.Fatalf("own descendant: %d %s", code, raw)
		}
		requireNarrowRefusal(t, e, other.Key, "GET", "/api/v0/sessions/"+s, "")
	}
	for _, route := range []string{"/api/v0/sessions", "/api/v0/workspaces"} {
		code, raw := with(t, e, key.Key, "GET", route, "")
		foreignWS, _, _, _ := e.store.SessionWorkspace(foreign)
		if code != 200 || strings.Contains(raw, foreign) || strings.Contains(raw, foreignWS) {
			t.Fatalf("foreign list entry: %d %s", code, raw)
		}
	}
	foreignWS, _, _, _ := e.store.SessionWorkspace(foreign)
	for _, call := range []struct{ method, path, body string }{
		{"GET", "/api/v0/workspaces/" + foreignWS, ""},
		{"GET", "/api/v0/sessions/" + foreign, ""},
		{"POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q}`, foreignWS)},
		{"POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"steer"}`, foreign)},
		{"POST", "/api/v0/workspaces/" + foreignWS + "/discard", ""},
		{"POST", "/api/v0/workspaces/" + foreignWS + "/close", ""},
		{"POST", "/api/v0/workspaces", fmt.Sprintf(`{"from":{"workspace":%q,"checkpoint":"base"}}`, foreignWS)},
	} {
		requireNarrowRefusal(t, e, key.Key, call.method, call.path, call.body)
	}
	// A cycle or absent provenance is not ownership.
	sb := true
	for _, ev := range []event.Event{
		{ID: "wc_cycle", Kind: event.WorkspaceCreated, Workspace: "ws_cycle", Sandbox: &sb, Origin: &event.Origin{Session: "s_cycle"}},
		{ID: "sc_cycle", Kind: event.SessionCreated, Session: "s_cycle", Workspace: "ws_cycle"},
		{ID: "wc_old", Kind: event.WorkspaceCreated, Workspace: "ws_old", Sandbox: &sb},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	l := keyLimits{a: e.api, g: run.KeyGrant("", key.ID, key.Name, policy.Of(policy.Copy))}
	for _, id := range []ids.WorkspaceID{"ws_cycle", "ws_old"} {
		if ok, err := l.owns(id); err != nil || ok {
			t.Fatalf("unowned %s: %v %v", id, ok, err)
		}
	}
}

func TestNarrowKeyPendingProvenanceAndRetry(t *testing.T) {
	at := time.Now()
	e := newJobsEnvAt(t, func() time.Time { return at })
	key, other := narrowKey(t, e, "sandbox"), narrowKey(t, e, "copy")
	ref, machine := e.folderRef(t, t.TempDir())
	body := fmt.Sprintf(`{"folder":"~/code","machine":%q,"mode":"sandbox","idempotency_key":"pending"}`, machine)
	code, raw := with(t, e, key.Key, "POST", "/api/v0/workspaces", body)
	var check FolderCheck
	if code != 202 || json.Unmarshal([]byte(raw), &check) != nil {
		t.Fatalf("check: %d %s", code, raw)
	}
	code, raw = with(t, e, key.Key, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q}`, check.Workspace))
	var session CreateSessionResponse
	if code != 201 || json.Unmarshal([]byte(raw), &session) != nil {
		t.Fatalf("pending session: %d %s", code, raw)
	}
	requireNarrowRefusal(t, e, other.Key, "POST", "/api/v0/sessions", fmt.Sprintf(`{"workspace":%q}`, check.Workspace))
	if code, raw := with(t, e, other.Key, "GET", "/api/v0/folder-checks/"+check.Job, ""); code != 404 {
		t.Fatalf("foreign check: %d %s", code, raw)
	}
	code, raw = with(t, e, key.Key, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"pending"}`, session.Session))
	if code != 202 {
		t.Fatalf("pending turn: %d %s", code, raw)
	}
	endCheck(t, e, check, queue.Finish{Status: queue.Finished, Result: json.RawMessage(fmt.Sprintf(`{"folder_ref":%q}`, ref))})
	made, found, err := e.store.Creation(event.WorkspaceCreated, check.Workspace)
	if err != nil || !found || made.KeyID != key.ID {
		t.Fatalf("finisher lost key: %+v %v", made, err)
	}
	for _, k := range []string{key.Key, other.Key} {
		code, raw := with(t, e, k, "POST", "/api/v0/workspaces", body)
		want := 403
		if k == key.Key {
			want = 201
		}
		if code != want {
			t.Fatalf("workspace retry: %d %s want %d", code, raw, want)
		}
	}
}

func TestSandboxKeyCannotCauseCopyWork(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "sandbox")
	ref, machine := e.folderRef(t, t.TempDir())
	for _, mode := range []string{"copy", "direct"} {
		requireNarrowRefusal(t, e, key.Key, "POST", "/api/v0/workspaces", fmt.Sprintf(`{"folder_ref":%q,"machine":%q,"mode":%q}`, ref, machine, mode))
	}
	// A saved Copy agent may run in a Sandbox workspace, but its mode must
	// not pick a Copy workspace for this key when starting from a folder.
	withAgents(t, e)
	ag := saveAgent(t, e, "POST", "/api/v0/agents", `{"name":"Copy","harness":"claude","access":"subscription","mode":"copy"}`)
	requireNarrowRefusal(t, e, key.Key, "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q,"folder_ref":%q,"machine":%q}`, ag.ID, ref, machine))
	own := narrowSession(t, e, key.Key, ref, machine, "sandbox")
	if code, raw := with(t, e, key.Key, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"hello"}`, own, ag.ID)); code != 202 {
		t.Fatalf("sandbox turn: %d %s", code, raw)
	}
}

func TestNarrowKeyRevokeStopsItsTree(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy")
	ref, machine := e.folderRef(t, t.TempDir())
	session := narrowSession(t, e, key.Key, ref, machine, "copy")
	code, raw := with(t, e, key.Key, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"work"}`, session))
	var turn Started
	if code != 202 || json.Unmarshal([]byte(raw), &turn) != nil {
		t.Fatalf("turn: %d %s", code, raw)
	}
	e.gen++
	if _, err := e.q.RunnerBeat(e.reporter, queue.Beat{Generation: e.gen, Probed: true, Report: &queue.Capabilities{Connector: machine, Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}}, Folders: []queue.FolderInfo{{Ref: ref, Name: "project"}}}}); err != nil {
		t.Fatal(err)
	}
	job, attempt, ok, _, err := e.q.Take(e.reporter, time.Minute, queue.LaneInteractive)
	if err != nil || !ok || job.Turn != turn.Turn {
		t.Fatalf("take: %+v %v", job, err)
	}
	if _, _, err := e.q.Start(e.reporter, attempt.ID, attempt.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	e.api.cfg.RunnerTokens = fakeTurns(e.store, map[string]run.Grant{"tok_child": {Session: session, Turn: turn.Turn, Root: session, Policy: policy.Of(policy.Copy)}})
	childSession := narrowSession(t, e, "tok_child", ref, machine, "copy")
	code, raw = with(t, e, "tok_child", "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"child"}`, childSession))
	var child Started
	if code != 202 || json.Unmarshal([]byte(raw), &child) != nil {
		t.Fatalf("child: %d %s", code, raw)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+key.ID, ""); code != 204 {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	for _, id := range []string{turn.Turn, child.Turn} {
		j, err := e.q.JobByTurn(queue.DefaultTeam, id)
		if err != nil || (j.State != queue.Cancelled && !j.CancelRequested) {
			t.Fatalf("tree job: %+v %v", j, err)
		}
	}
	for _, tok := range []string{key.Key, "tok_child"} {
		if code, raw := with(t, e, tok, "GET", "/api/v0/sessions/"+session, ""); code != 401 {
			t.Fatalf("revoked token: %d %s", code, raw)
		}
	}
}

func TestNarrowKeyOnRemovalChecksBothEnds(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy")
	ref, machine := e.folderRef(t, t.TempDir())
	own := narrowSession(t, e, key.Key, ref, machine, "copy")
	foreign := e.makeSession(t, e.makeWorkspace(t, ref, machine, true))
	for _, ends := range [][2]string{{own, foreign}, {foreign, own}} {
		code, raw := with(t, e, token, "POST", "/api/v0/ons", fmt.Sprintf(`{"event":"turn.completed","filter":{"session":%q},"session":%q}`, ends[0], ends[1]))
		var on OnView
		if code != 201 || json.Unmarshal([]byte(raw), &on) != nil {
			t.Fatalf("on: %d %s", code, raw)
		}
		requireNarrowRefusal(t, e, key.Key, "DELETE", "/api/v0/ons/"+on.ID, "")
		if _, err := e.q.GetOn(queue.DefaultTeam, on.ID); err != nil {
			t.Fatal("refusal removed on")
		}
		// Avoid forming a cycle with the second case.
		if err := e.q.RemoveOn(queue.DefaultTeam, on.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKeyPolicyOpenAPI(t *testing.T) {
	doc := loadSpec(t)
	for _, name := range []string{"KeyRequest", "MadeKey", "Key"} {
		schema := doc.Components.Schemas[name].Value
		p := schema.Properties["policy"].Value
		if len(p.Enum) != 3 || !strings.Contains(p.Description, "copy") || !strings.Contains(p.Description, "sandbox") {
			t.Errorf("%s.policy: %+v", name, p)
		}
	}
	for _, path := range []string{"/api/v0/keys", "/api/v0/workspaces", "/api/v0/sessions", "/api/v0/turns", "/api/v0/ons", "/api/v0/folder-lists", "/api/v0/folder-makes", "/api/v0/events"} {
		if d := doc.Paths.Value(path).Post.Description; !strings.Contains(d, "Copy or Sandbox key") && !strings.Contains(d, "Copy and Sandbox") {
			t.Errorf("%s: narrow key undocumented", path)
		}
	}
	if d := doc.Paths.Value("/api/v0/events").Post.Description; !strings.Contains(d, "default starts no work") {
		t.Error("default custom-event decision undocumented")
	}
	if d := doc.Paths.Value("/api/v0/ons/{id}").Delete.Description; !strings.Contains(d, "watched session and delivery session") {
		t.Error("on removal reach undocumented")
	}
	if !strings.Contains(doc.Info.Description, "creation record") {
		t.Error("intro lacks provenance")
	}
}

// The source check also holds a Direct key: no checkpoint of a Direct
// workspace can seed a copy, regardless of who asks for it.
func TestNarrowKeyDirectCheckpointSource(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy")
	ref, machine := e.folderRef(t, t.TempDir())
	direct := e.makeWorkspace(t, ref, machine, false)
	body := fmt.Sprintf(`{"from":{"workspace":%q,"checkpoint":"base"}}`, direct)
	for _, tok := range []string{token, key.Key} {
		code, raw := with(t, e, tok, "POST", "/api/v0/workspaces", body)
		if code != 400 && code != 403 {
			t.Fatalf("Direct checkpoint accepted: %d %s", code, raw)
		}
	}
}

func TestNarrowKeyMachineReachIsNotInherited(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy")
	ownRef, machine := e.folderRef(t, t.TempDir())
	foreignRef, _ := e.folderRef(t, t.TempDir())
	narrowSession(t, e, key.Key, ownRef, machine, "copy")
	l := keyLimits{a: e.api, g: run.KeyGrant("", key.ID, key.Name, policy.Of(policy.Copy))}
	m, err := l.machines(e.api)
	if err != nil || m.every || m.home(machine) || m.folder(machine, foreignRef) || !m.folder(machine, ownRef) || !m.registers(machine) {
		t.Fatalf("machine limits inherited authority: %+v %v", m, err)
	}
}

// A missing resource belongs to the handler's 400/404 path. A recorded
// session without ownership provenance is existing work and stays private.
func TestNarrowKeyUnownedSessionWithoutWorkspace(t *testing.T) {
	e := narrowKeyEnv(t)
	key := narrowKey(t, e, "copy")
	for _, session := range []string{"0123456789abcdef", "default"} {
		if _, _, err := e.store.Append(event.Event{ID: "legacy_" + session, Kind: "x.legacy.note", Session: session, Text: "private history"}); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/api/v0/sessions/" + session + "/events", "/api/v0/turns?session=" + session} {
			if code, raw := with(t, e, token, "GET", path, ""); code != 200 {
				t.Fatalf("Direct key's read: %d %s", code, raw)
			}
			requireNarrowRefusal(t, e, key.Key, "GET", path, "")
		}
	}
	if code, raw := with(t, e, key.Key, "POST", "/api/v0/events", `{"session":"default","kind":"x.tool.note"}`); code != 201 {
		t.Fatalf("default custom event: %d %s", code, raw)
	}
}
