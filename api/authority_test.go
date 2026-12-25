package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"go/types"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// rulesEnv is an API on a settings database, whose runner tokens are grants'
// keys, filled in by the test after it reads the rule versions it needs.
func rulesEnv(t *testing.T, grants map[string]run.Grant) (*env, *settings.DB) {
	t.Helper()
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Keys: keysOf(token), Port: port, BaseURL: "http://127.0.0.1:" + port, Settings: db,
		RunnerTokens: fakeTurns(st, grants)})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); st.Close(); db.Close() })
	return &env{srv: srv, api: a, store: st, port: port}, db
}

// setTools sets the tool:* rule of db's policy: allowed, or refused.
func setTools(t *testing.T, db *settings.DB, on bool) settings.Version {
	t.Helper()
	p, _, err := db.Policy()
	if err != nil {
		t.Fatal(err)
	}
	p.Allow = slices.DeleteFunc(p.Allow, func(s string) bool { return s == "tool:*" })
	p.Forbid = slices.DeleteFunc(p.Forbid, func(s string) bool { return s == "tool:*" })
	if on {
		p.Allow = append(p.Allow, "tool:*")
	} else {
		p.Forbid = append(p.Forbid, "tool:*")
	}
	if _, _, err := db.SetPolicy(p, settings.Any); err != nil {
		t.Fatal(err)
	}
	snap, err := settings.Read(db)
	if err != nil {
		t.Fatal(err)
	}
	return snap.PolicyVersion
}

// keep keeps db's policy as it is now, as a turn's start does, and says its
// version.
func keep(t *testing.T, db *settings.DB) settings.Version {
	t.Helper()
	snap, err := settings.Read(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Keep(db, snap.Policy, snap.PolicyVersion); err != nil {
		t.Fatal(err)
	}
	return snap.PolicyVersion
}

func callAs(t *testing.T, e *env, tok, method, path, body string) (int, string) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r, _ = http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r, _ = http.NewRequest(method, e.srv.URL+path, nil)
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, out := do(t, r)
	return resp.StatusCode, out
}

const toolsList = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`

// O2.4: a turn's calls to the API follow the rules the turn took at its start.
// A change of the permissions while it runs reaches the next turn, never it.
func TestTurnCallsFollowItsOwnRules(t *testing.T) {
	t.Parallel()
	grants := map[string]run.Grant{}
	e, db := rulesEnv(t, grants)
	setTools(t, db, true)
	started := keep(t, db) // a turn starts: tools on
	grants["abr_running"] = run.Grant{Session: "s1", Turn: "t_run", Root: "s1", Rules: started}

	setTools(t, db, false) // the person turns the tools off while it runs
	next := keep(t, db)    // the next turn starts under that
	grants["abr_next"] = run.Grant{Session: "s2", Turn: "t_next", Root: "s2", Rules: next}
	// A turn from before rules were kept names none: it follows the policy as
	// it is now, as every turn did then.
	grants["abr_old"] = run.Grant{Session: "s3", Turn: "t_old", Root: "s3"}

	if code, out := callAs(t, e, "abr_running", "POST", "/api/v0/mcp", toolsList); code != 200 {
		t.Errorf("the running turn lost the tools it started with: %d %s", code, out)
	}
	for _, tok := range []string{"abr_next", "abr_old"} {
		if code, out := callAs(t, e, tok, "POST", "/api/v0/mcp", toolsList); code != 403 || !strings.Contains(out, "AgentBus tools is off") {
			t.Errorf("%s: the tools are off for it: %d %s", tok, code, out)
		}
	}
	// Rules no longer kept refuse the turn's requests: nothing is decided by
	// other rules in their place.
	grants["abr_lost"] = run.Grant{Session: "s4", Turn: "t_lost", Root: "s4", Rules: "not-kept"}
	if code, _ := callAs(t, e, "abr_lost", "POST", "/api/v0/mcp", toolsList); code != http.StatusServiceUnavailable {
		t.Errorf("rules not kept: %d, want 503", code)
	}
	// The owner's own token is held to no rule.
	if code, _ := callAs(t, e, token, "POST", "/api/v0/mcp", toolsList); code != 200 {
		t.Errorf("the owner's tool list: %d", code)
	}
}

// O2.2: every grant names the record's owner, the owner's token's and an
// agent's alike, and an event an agent's request writes carries the owner
// beside the agent's turn.
func TestGrantsAndEventsNameTheOwner(t *testing.T) {
	t.Parallel()
	grants := map[string]run.Grant{"abr_t": {Session: "s1", Turn: "t_1", Root: "s1"}}
	e, _ := rulesEnv(t, grants)
	owner := e.store.Owner()
	if !strings.HasPrefix(owner, "own_") || len(owner) != len("own_")+16 {
		t.Fatalf("owner id %q", owner)
	}
	for _, tok := range []string{token, "abr_t"} {
		r := httptest.NewRequest("GET", "/api/v0/version", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		g, ok := e.api.authorized(r)
		if !ok || string(g.Owner) != owner {
			t.Errorf("%s: grant owner %q, want %q", tok[:5], g.Owner, owner)
		}
	}
	e.api.changed(event.Event{Kind: event.ToolsListed, Session: "s1", Turn: "t_1", Origin: &event.Origin{Kind: event.OriginAsked, Session: "s0", Turn: "t_0"}}, "")
	recs, err := e.store.After(0, store.Filter{}, 10)
	if err != nil || len(recs) == 0 {
		t.Fatalf("%v %d", err, len(recs))
	}
	for _, rec := range recs {
		var ev event.Event
		if err := json.Unmarshal(rec.Data, &ev); err != nil || ev.Owner != owner || ev.Turn != "t_1" || ev.Origin == nil {
			t.Errorf("event %s: owner %q turn %q origin %v (%v)", rec.Kind, ev.Owner, ev.Turn, ev.Origin, err)
		}
	}
}

// O2.1: one place check. The grant's reach answers May; an empty grant
// reaches nothing, the owner's every place, and a turn's grant reaches
// nowhere until the door works out its reach. What a grant may do is
// policy.Decide's (TestDecideAtTheDoor).
func TestGrantMay(t *testing.T) {
	t.Parallel()
	owner := run.KeyGrant("own_x", "key_1", "first key", nil)
	turn := run.ForTurn(run.Grant{Owner: "own_x", Session: "s1", Turn: "t_1", Policy: policy.Of(policy.Copy)})
	for _, c := range []struct {
		name string
		g    run.Grant
		act  string
		w    run.Where
		want bool
	}{
		{"empty, nowhere", run.Grant{}, "getSession", run.Where{}, false},
		{"owner, everywhere", owner, "createKey", run.Everywhere, true},
		{"owner, a session", owner, "startTurn", run.InSession("s9"), true},
		{"turn, nowhere stated", turn, "createKey", run.Where{}, false},
		{"turn before the door, a copy", turn, "updateWorkspace", run.InWorkspace("w"), false},
		{"turn before the door, its own session", turn, "getSession", run.InSession("s1"), false},
		// A place is stated: Nowhere needs no reach, and a missing place (a
		// session or workspace given as "") is refused whoever asks (review
		// P1, 2026-11-25).
		{"owner, nowhere", owner, "getSession", run.Nowhere, true},
		{"owner, an empty session", owner, "getSession", run.InSession(""), false},
		{"owner, an empty workspace", owner, "getSession", run.InWorkspace(""), false},
		{"owner, no place stated", owner, "getSession", run.Where{}, false},
	} {
		if got, err := c.g.May(c.act, c.w); err != nil || got != c.want {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
}

// O2.1: no route branches on what kind of token it was sent. Only the door
// (authority.go) and the token check (api.go) read which token it was: a
// handler asks the caller's grant and limits.
func TestOneDoor(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := gotoken.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "authority.go" || f == "api.go" {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				switch sel.Sel.Name {
				case "TurnsOnly", "TurnsGrant", "ForTurn":
					t.Errorf("%s: %s reads what kind of token was sent; ask the caller's grant", fset.Position(sel.Pos()), sel.Sel.Name)
				}
			}
			return true
		})
	}
}

// Every route a turn token can reach says what it may do there, in its own doc
// or in turnTokenDoc, and turnTokenDoc names only operations that are.
func TestTurnTokenDocs(t *testing.T) {
	t.Parallel()
	ops := map[string]bool{}
	for i := range routes {
		rt := &routes[i]
		ops[rt.op] = true
		if rt.public || rt.self || rt.at == atControl || !forEveryTurn(rt) || rt.toolsSwitch && rt.op != "mcp" {
			continue
		}
		if turnTokenDoc[rt.op] == "" && !strings.Contains(rt.doc, "turn token") {
			t.Errorf("%s %s: a turn token may call it, and its doc does not say how", rt.method, rt.path)
		}
		if strings.Contains(strings.ToLower(rt.doc), "main token only") {
			t.Errorf("%s %s: a turn token may call it, and its doc says the main token only", rt.method, rt.path)
		}
	}
	for op := range turnTokenDoc {
		if !ops[op] {
			t.Errorf("turnTokenDoc names %s, which is no route", op)
		}
	}
}

// A turn's token whose grant names no turn still carries an agent's limits:
// which limits a grant gets follows from its reach, never from a field the
// token's maker may leave empty.
func TestTurnGrantWithoutTurnIsNoOwner(t *testing.T) {
	t.Parallel()
	grants := map[string]run.Grant{"abr_blank": {Session: "s1", Root: "s1"}}
	e, _ := rulesEnv(t, grants)
	for _, path := range []string{"/api/v0/subscriptions"} {
		if code, _ := callAs(t, e, "abr_blank", "GET", path, ""); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", path, code)
		}
	}
	// It traces back to no key, so nothing lets it do anything, a list too.
	if code, out := callAs(t, e, "abr_blank", "GET", "/api/v0/workspaces", ""); code != http.StatusForbidden || !strings.Contains(out, "no key") {
		t.Errorf("workspaces: %d %s", code, out)
	}
}

// forbiddenSites are the places in this package's code that answer 403, each
// as "function: what it answers": a writeError with StatusForbidden, a call
// of a refuse helper, a reach's refused, and the outside an atX place sets.
func forbiddenSites(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	fset := gotoken.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				name = types.ExprString(fn.Recv.List[0].Type) + "." + name
			}
			name = strings.TrimPrefix(name, "*")
			add := func(n ast.Node, e ast.Expr) {
				out[name+": "+types.ExprString(e)] = fset.Position(n.Pos()).String()
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					id, ok := n.Fun.(*ast.Ident)
					switch {
					case !ok:
					case id.Name == "writeError" && len(n.Args) == 3 && types.ExprString(n.Args[1]) == "http.StatusForbidden":
						add(n, n.Args[2])
					case (id.Name == "refuse" || id.Name == "refused") && len(n.Args) == 1:
						add(n, n.Args[0])
					}
				case *ast.ReturnStmt:
					switch name {
					case "agentLimits.route", "agentLimits.refusal":
						if len(n.Results) > 0 {
							if lit, ok := n.Results[0].(*ast.BasicLit); !ok || lit.Value != `""` {
								add(n, n.Results[0])
							}
						}
					}
				case *ast.AssignStmt:
					for i, l := range n.Lhs {
						if id, ok := l.(*ast.Ident); ok && id.Name == "outside" && i < len(n.Rhs) {
							add(n, n.Rhs[i])
						}
					}
				case *ast.ValueSpec:
					for i, id := range n.Names {
						if id.Name == "outside" && i < len(n.Values) {
							add(n, n.Values[i])
						}
					}
				}
				return true
			})
		}
	}
	return out
}

// The three limits an agent's refusals may come from (O2.3), and what is no
// agent's limit at all: a refusal every caller gets.
const (
	limWhere   = "1: its mode: where it works, and whether it applies"
	limBrake   = "2: the owner's brakes"
	limOwn     = "3: never its own brakes"
	limNoAgent = "not an agent's limit"
	// limPass is a helper that writes what its caller hands it: each caller's
	// refusal is listed on its own.
	limPass = "a helper: its callers' refusals are listed"
)

// agentRefusals is every 403 this package answers, by the limit it keeps. A
// new one fails TestAgentRefusalsAreTheThree until it is named here, and a
// refusal no limit covers does not belong: an agent may do what its owner may,
// narrowed by the three only (his call, 2026-11-25).
var agentRefusals = map[string]string{
	`API.ServeHTTP: "no preflight is answered on this path"`:                                   limNoAgent,
	`API.ServeHTTP: "the Host header must name this service on 127.0.0.1, localhost or [::1]"`: limNoAgent,
	`API.ServeHTTP: "this origin is not allowed"`:                                              limNoAgent,
	`API.signIn: "a sign-in code is taken only from this service's own address"`:               limNoAgent,
	`API.runnerLogin: "a machine asks to join only with agentbus join, not from a web page"`:   limNoAgent,
	// The door: a route's own switch (limits.route: AgentBus tools), a class the
	// grant lacks (admin), and where the route acts.
	`API.allow: msg`:  limBrake,
	`API.within: msg`: limPass,
	// A key's policy, changed by a key that may not, or to more than there is
	// to give (DESIGN_policy.md, section 6), a turn's too: its key's.
	`API.updateKey: "a key only narrows itself: " + widens.Why`:                   limOwn,
	`API.updateKey: gap.Error()`:                                                  limOwn,
	`API.updateKey: "only the key itself, or a key above it, changes its policy"`: limOwn,
	`API.updateKey: "only the root key changes its own policy"`:                   limOwn,
	`API.within: why.msg`:            limBrake,
	`API.within: outside`:            limPass,
	`API.within: turnSessionRefused`: limWhere,
	`API.askOf: turnSessionRefused`:  limWhere, // a turn named in two sessions at once
	`API.within: turnStopRefused`:    limWhere,
	`API.within: turnWriteRefused`:   limOwn,
	// mayApply: a Copy or Sandbox turn never applies (limit 1); a Direct turn
	// outside a workspace its session made, while Agents may apply is off
	// (limit 2).
	`agentLimits.Holds: why`: limWhere,
	`agentLimits.route: turnSwitchedOff("use the agentbus MCP tools", "AgentBus tools")`: limBrake,
	// Asking and its results.
	`API.askChecks: msg`:                        limPass,
	`API.askChecks: turnNoSession`:              limWhere, // no session named: nowhere to run
	`API.askChecks: turnBranchRefused`:          limWhere, // the tree rule: its own branch only
	`API.answerQueued: limit.Msg`:               limBrake, // depth, job and cost caps (queue/budget.go)
	`API.firstTurn: turnBranchRefused`:          limWhere, // the tree rule, on the session it opens
	`agentLimits.inReach: turnSessionRefused`:   limWhere,
	`agentLimits.removeOn: turnOnRemoveRefused`: limWhere,
	`API.writeEvent: turnSessionRefused`:        limWhere,
	// A push through an integration that the edge refuses: a ref other than
	// the branches its package names, a delete or a non-fast-forward. The
	// owner's rules for that integration, set in its package.
	`API.integrationHTTP: refused.Why`: limBrake,
	// The owner ended a key the work needs: the agent's, or one above it.
	`API.turnAgent: why.Error()`: limBrake,
	`API.writeKeyEnded: why + ", so nothing new is started or made with it or below it"`: limBrake,
	// Sessions and workspaces.
	// An archive removes files: the person's own hand, or retention, only
	// (his call, 2026-12-22, DESIGN_session_lifecycle).
	`API.updateSession: turnArchiveRefused`:                                    limWhere,
	`API.openSession: turnWorkspaceRefused`:                                    limWhere,
	`API.folderDirectWorkspace: turnWorkspaceRefused`:                          limWhere, // a direct workspace found, outside its reach
	`API.folderPlace: agentPathRefused`:                                        limWhere, // a typed folder, as a folder.check
	`agentLimits.home: "a turn token has no workspace to create a session in"`: limWhere,
	`API.workspaceAuthority: msg`:                                              limPass,
	`API.workspaceAuthority: agentDirectRefused`:                               limWhere,
	// A Sandbox agent that made a Copy workspace would work on without the
	// person's permission rules: it would take its own brakes off.
	`API.workspaceAuthority: agentCopyRefused`:    limOwn,
	`API.workspaceAuthority: agentFolderRefused`:  limWhere,
	`API.workspaceAuthority: agentMachineRefused`: limWhere,
	`API.workspaceAuthority: agentNoWorkspace`:    limWhere,
	`API.workspaceAuthority: agentPathRefused`:    limWhere,
	`API.homeFiles: homeRefused`:                  limWhere,
	`API.startMachineAction: agentPathRefused`:    limWhere, // a machine acts only for a reach of the whole machine
	`API.createForkWorkspace: fromOutsideReach`:   limWhere,
	`API.foldersOf: foldersOfOutside`:             limWhere, // start_agent: the folders of a workspace it may not read
	`API.foldersOf: agentNoWorkspace`:             limWhere,
	`API.workspaceAuthority: fromOutsideReach`:    limWhere,   // an asked workspace made from a copy it may not read
	`API.sessionReviews: reviewsUnread`:           limWhere,   // a review grants nothing its asker does not hold
	`API.createForkWorkspace: fromNowTurns`:       limNoAgent, // the main token has no turn whose copy to record
	// A shell turn (run_command): what POST /api/v0/commands held a command to.
	`API.shellTurn: commandLimitUnknown`:                    limWhere,
	`API.shellTurn: commandNoStart`:                         limWhere,
	`API.shellTurn: commandRefusedPrefix + quoteRule(rule)`: limBrake,
	`API.shellTurn: commandNeedsPerson`:                     limBrake,
	// Commands an agent hands to AgentBus (H1).
	`refuseLimit: commandBeyondTurn + limit`: limWhere,   // the turn's shell wall the command would leave
	`API.askUpdate: updateOnlyTurns`:         limNoAgent, // the main token and the turns token: no turn of their own to update
}

// O2.3: every refusal an agent's turn can get is one of the three limits. A
// 403 added anywhere in this package, a class withheld from agents that is not
// admin, or a route an agent holds the class for but can never reach, fails
// here until it names its limit, or goes.
func TestAgentRefusalsAreTheThree(t *testing.T) {
	t.Parallel()
	sites := forbiddenSites(t)
	for site, at := range sites {
		if _, ok := agentRefusals[site]; !ok {
			t.Errorf("%s: a new refusal %q. Name which of the three limits it keeps in agentRefusals, or remove it: an agent may do what its owner may", at, site)
		}
	}
	for site := range agentRefusals {
		if _, ok := sites[site]; !ok {
			t.Errorf("agentRefusals names %q, which is no refusal any more: remove it", site)
		}
	}
	// What an agent on the default package's forbids lacks is the
	// permissions level (limit 3).
	for _, rt := range routes {
		if rt.public || rt.self {
			continue
		}
		// atControl is every workspace, which no Copy or Sandbox agent
		// reaches: on a route below permissions it would refuse it outright.
		if forEveryTurn(&rt) && rt.at == atControl {
			t.Errorf("%s %s: an agent may call it but the route acts at control, so every agent is refused; say where it acts", rt.method, rt.path)
		}
	}
}

// O2.3: what an agent may now do, as its owner may, and each of the three
// limits holding. A Copy agent (s_asker in ws_a) and a Direct one (s_d on
// reachM1) over seedReach's record.
func TestAgentMayWhatOwnerMay(t *testing.T) {
	t.Parallel()
	grants := map[string]run.Grant{
		"abr_copy":   {Session: "s_asker", Turn: "t_copy", Root: "s_asker"},
		"abr_direct": {Session: "s_d", Turn: "t_direct", Root: "s_d"},
	}
	e, db := rulesEnv(t, grants)
	seedReach(t, e.store)
	may := func(tok, method, path, body string) string {
		t.Helper()
		code, out := callAs(t, e, tok, method, path, body)
		if code == http.StatusForbidden || code == http.StatusUnauthorized {
			t.Errorf("%s %s %s: %d %s, want it allowed", tok, method, path, code, out)
		}
		return out
	}
	refused := func(tok, method, path, body, want string) {
		t.Helper()
		if code, out := callAs(t, e, tok, method, path, body); code != http.StatusForbidden || !strings.Contains(out, want) {
			t.Errorf("%s %s %s: %d %s, want 403 %q", tok, method, path, code, out, want)
		}
	}
	lists := func(out string, in, out2 []string) {
		t.Helper()
		for _, s := range in {
			if !strings.Contains(out, `"`+s+`"`) {
				t.Errorf("the list lacks %s: %s", s, out)
			}
		}
		for _, s := range out2 {
			if strings.Contains(out, `"`+s+`"`) {
				t.Errorf("the list holds %s, outside the reach: %s", s, out)
			}
		}
	}

	// What it may now do. Lists hold its reach.
	lists(may("abr_copy", "GET", "/api/v0/sessions", ""), []string{"s_asker", "s_mine", "s_sib", "s_made"}, []string{"s_other", "s_d", "s_e", "s_f"})
	lists(may("abr_copy", "GET", "/api/v0/workspaces", ""), []string{"ws_a", "ws_made"}, []string{"ws_other", "ws_d", "ws_e", "ws_f"})
	// A Direct agent reaches what the person reaches: every machine.
	lists(may("abr_direct", "GET", "/api/v0/sessions", ""), []string{"s_d", "s_e", "s_asker", "s_other", "s_f"}, nil)
	lists(may("abr_direct", "GET", "/api/v0/workspaces", ""), []string{"ws_d", "ws_e", "ws_a", "ws_f"}, nil)
	// Discard, update and close of a copy its session made, and of any copy
	// on a Direct agent's machine.
	for _, op := range []string{"discard", "update", "close"} {
		may("abr_copy", "POST", "/api/v0/workspaces/ws_made/"+op, "")
		may("abr_direct", "POST", "/api/v0/workspaces/ws_e/"+op, "")
	}
	// Rename a session or bring one back, start or continue a turn in one, write a program
	// event there (its origin names the agent), read the tools, runners,
	// version, settings and approvals.
	may("abr_copy", "PATCH", "/api/v0/sessions/s_mine", `{"title":"named by a turn","archived":false}`)
	may("abr_copy", "POST", "/api/v0/events", `{"kind":"x.prog.note","session":"s_mine"}`)
	for _, path := range []string{"/api/v0/tools", "/api/v0/runners", "/api/v0/version", "/api/v0/settings/permissions",
		"/api/v0/settings/instructions", "/api/v0/approvals", "/api/v0/folders"} {
		may("abr_copy", "GET", path, "")
	}
	recs, err := e.store.After(0, store.Filter{Session: "s_mine", Only: true}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var wrote bool
	for _, rec := range recs {
		var ev event.Event
		if json.Unmarshal(rec.Data, &ev) == nil && ev.Kind == "x.prog.note" {
			wrote = ev.Origin != nil && ev.Origin.Session == "s_asker" && ev.Origin.Turn == "t_copy"
		}
	}
	if !wrote {
		t.Errorf("the agent's program event does not name it as origin")
	}
	// A Direct agent makes a Direct workspace of its machine: no wider than it
	// is. The body passes the door; what follows is the route's.
	may("abr_direct", "POST", "/api/v0/workspaces", `{"folder":"/f/new","mode":"direct"}`)

	// Limit 1, where it works: a Copy agent reaches nothing past its copies.
	// A Direct agent holds the person's grant (his call, 2026-12-10).
	refused("abr_copy", "POST", "/api/v0/workspaces/ws_other/discard", "", turnSessionRefused)
	refused("abr_copy", "POST", "/api/v0/workspaces/ws_d/update", "", turnSessionRefused)
	refused("abr_copy", "PATCH", "/api/v0/sessions/s_other", `{"archived":true}`, turnSessionRefused)
	refused("abr_copy", "POST", "/api/v0/events", `{"kind":"x.prog.note","session":"s_other"}`, turnSessionRefused)
	refused("abr_copy", "GET", "/api/v0/events?session=s_e", "", turnSessionRefused)
	refused("abr_copy", "POST", "/api/v0/sessions", `{"workspace":"ws_other"}`, turnWorkspaceRefused)
	refused("abr_copy", "POST", "/api/v0/workspaces", `{"folder_ref":"fld_ws_a","mode":"direct"}`, agentDirectRefused)
	refused("abr_copy", "POST", "/api/v0/workspaces", `{"folder":"/f/x"}`, agentPathRefused)
	may("abr_direct", "POST", "/api/v0/workspaces/ws_f/close", "")
	may("abr_direct", "GET", "/api/v0/sessions/s_f", "")
	may("abr_direct", "POST", "/api/v0/workspaces", `{"folder":"/f/x","machine":"`+reachM2+`"}`)

	// Limit 1, its mode, for apply (0.6.15): a Copy agent never applies, not
	// even a copy its own session made. A Direct agent applies a copy its
	// session made.
	refused("abr_copy", "POST", "/api/v0/workspaces/ws_made/apply", "{}", turnApplyWalled)
	may("abr_direct", "POST", "/api/v0/workspaces/ws_dmade/apply", "{}")
	// Limit 2, the owner's brakes: a Direct agent's apply of a copy its
	// session did not make waits for the switch, read at the turn's start;
	// the tools switch closes the tool routes.
	refused("abr_direct", "POST", "/api/v0/workspaces/ws_e/apply", "{}", "Agents may apply is off")
	p, _, err := db.Policy()
	if err != nil {
		t.Fatal(err)
	}
	on := true
	p.AgentAPI.Apply = &on
	if _, _, err := db.SetPolicy(p, settings.Any); err != nil {
		t.Fatal(err)
	}
	grants["abr_dapply"] = run.Grant{Session: "s_d", Turn: "t_dapply", Root: "s_d", Rules: keep(t, db)}
	may("abr_dapply", "POST", "/api/v0/workspaces/ws_e/apply", "{}")
	// The switch never lets a Copy agent apply: its mode decides.
	grants["abr_apply"] = run.Grant{Session: "s_asker", Turn: "t_apply", Root: "s_asker", Rules: keep(t, db)}
	refused("abr_apply", "POST", "/api/v0/workspaces/ws_made/apply", "{}", turnApplyWalled)
	setTools(t, db, false)
	grants["abr_notools"] = run.Grant{Session: "s_asker", Turn: "t_nt", Root: "s_asker", Rules: keep(t, db)}
	refused("abr_notools", "POST", "/api/v0/mcp", toolsList, "AgentBus tools is off")

	// Limit 3, never its own brakes: no settings, saved agents, tools,
	// runners, keys, sign-ins or approvals, from a Copy agent. A Direct
	// agent holds the person's grant: each passes its door, and what follows
	// is the route's.
	for _, tok := range []string{"abr_copy", "abr_direct"} {
		for _, c := range [][3]string{
			{"PUT", "/api/v0/settings/permissions", "{}"},
			{"PATCH", "/api/v0/settings/permissions", "{}"},
			{"PUT", "/api/v0/settings/instructions", "{}"},
			{"POST", "/api/v0/agents", "{}"},
			// A package grants nothing: an agent made from one passes the
			// same door as any create.
			{"POST", "/api/v0/agents", `{"from":{"package":"test_lead"},"with":{"harness":"claude"}}`},
			{"DELETE", "/api/v0/agents/a1", ""},
			{"POST", "/api/v0/tools", "{}"},
			{"POST", "/api/v0/runners/r1/remove", ""},
			{"PUT", "/api/v0/subscriptions/anthropic/key", "{}"},
			{"GET", "/api/v0/subscriptions", ""},
			{"PUT", "/api/v0/secrets/model/anthropic", `{"value":"FAKE-copy-turn-secret-0123456789"}`},
			{"DELETE", "/api/v0/secrets/model/anthropic", ""},
			{"POST", "/api/v0/approvals/ap_1", `{"decision":"once"}`},
		} {
			if tok == "abr_direct" {
				may(tok, c[0], c[1], c[2])
				continue
			}
			// Each is at the permissions level, which its mode takes away
			// (policy.Under), before the door looks where it acts.
			refused(tok, c[0], c[1], c[2], "mode_copy forbid permissions")
		}
	}
}
