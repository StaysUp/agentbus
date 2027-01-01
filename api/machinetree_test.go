package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/models"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// boxOf is otherMachine with a whole report, of key.
func boxOf(t *testing.T, e *env, name, key string, c queue.Capabilities) {
	t.Helper()
	r, err := e.q.RegisterRunner(queue.DefaultTeam, name, nil, queue.HashToken(queue.NewID("tok_")), &c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.RunnerBeat(r.ID, queue.Beat{Generation: 1, Report: &c, Probed: true}); err != nil {
		t.Fatal(err)
	}
	giveMachine(t, e, c.Machine, key)
}

// A machine that a caller's own list leaves out is, in every answer that names one, looks one
// up or says why none will do, what one that never was is: each request is asked with Alice's
// machine there and again with its row gone, and is answered alike, to the letter. One
// caller's lines forbid Alice's tree, and the other's give Bob's tree alone. The root is told
// of it by name, so each answer would name it.
func TestAMachineOutsideIsAnsweredAsNone(t *testing.T) {
	t.Parallel()
	const vault, mine, hiddenName = "fld_00000000000000a1", "fld_00000000000000b1", "walrus-box"
	type ask struct{ method, path, body string }
	for name, c := range map[string]struct {
		spec func(x *sightEnv) policy.Spec
		bobs bool // a machine of Bob's is connected too
	}{
		"all but alice's tree": {func(x *sightEnv) policy.Spec {
			return policy.Spec{Forbid: []policy.Rule{{Action: "read", On: "Tree::" + x.alice.key.ID}}}
		}, true},
		"bob's tree alone": {func(x *sightEnv) policy.Spec {
			return policy.Spec{Allow: append(onTree(x.bob.key.ID, "read"), policy.Rule{Action: "write"}, policy.Rule{Action: "startMachineAction"}, policy.Rule{Action: "checkFolder"},
				policy.Rule{Action: "approveMachine"}, policy.Rule{Action: "listPackages"}, policy.Rule{Action: "listFolders", On: "Tree::" + x.bob.key.ID}, policy.Rule{Action: "getAgent"})}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newSightEnv(t)
			x.api.cfg.Now = func() time.Time { return x.at } // as the queue's
			x.api.cfg.Models = &ModelSources{Cache: &models.Cache{}}
			servePackage(t, x.env, "1", needsLinux)
			at := x.at
			clis := []harness.Report{{Name: "claude", Installed: true, Version: "2"}, {Name: "codex", Installed: true, Version: "1", Models: []string{"walrus-model"}, ModelsAt: &at}}
			boxOf(t, x.env, hiddenName, x.alice.key.ID, queue.Capabilities{Machine: box1, OS: "linux", CLIs: clis, Folders: []queue.FolderInfo{{Ref: vault, Name: "walrus-vault"}, {Ref: mine, Name: "both"}}})
			if c.bobs {
				boxOf(t, x.env, "bobs-box", x.bob.key.ID, queue.Capabilities{Machine: box2, OS: "darwin", CLIs: clis[:1], Folders: []queue.FolderInfo{{Ref: mine, Name: "both"}}})
			} else {
				// The one of the first key goes: of what is left, none is this caller's.
				execDB(t, x.jobsDB, `UPDATE runners SET seen = 0 WHERE json_extract(caps, '$.machine') != '`+box1+`'`)
			}
			key := keyWith(t, x.env, token, "reader", `"policy":`+string(mustJSON(t, c.spec(x)))).Key
			maker := key // of the agents it asks: its own, or Bob's, whose tree it was given
			if !c.bobs {
				maker = x.bob.key.Key
			}
			x.agentBy(t, maker, "Otter")
			code, raw := with(t, x.env, maker, "POST", "/api/v0/agents", `{"from":{"package":"test_role"}}`)
			var role SavedAgent
			if code != http.StatusCreated || json.Unmarshal([]byte(raw), &role) != nil {
				t.Fatalf("%d %s", code, raw)
			}
			turn, session := "/api/v0/turns", "/api/v0/sessions"
			asks := []ask{
				{"POST", turn, `{"agent":"Otter","prompt":"hi","folder":"walrus-vault"}`},
				{"POST", turn, `{"agent":"Otter","prompt":"hi","folder_ref":"` + vault + `"}`},
				{"POST", turn, `{"agent":"Otter","prompt":"hi","folder_ref":"` + vault + `","on":"` + box1 + `"}`},
				{"POST", turn, `{"agent":"Otter","prompt":"hi","folder":"both","on":"` + hiddenName + `"}`},
				{"POST", turn, `{"agent":"Otter","prompt":"hi","scratch":"own","on":"` + hiddenName + `"}`},
				{"POST", turn, `{"agent":"Otter","prompt":"hi","scratch":"own","on":"` + box1 + `"}`},
				{"POST", session, `{"agent":"Otter","scratch":"own","machine":"` + box1 + `"}`},
				{"POST", session, `{"agent":"Otter","folder_ref":"` + vault + `"}`},
				{"POST", session, `{"agent":"Otter","folder_ref":"` + vault + `","machine":"` + box1 + `"}`},
				{"POST", session, `{"agent":"Otter","folder":"/tmp/x","machine":"` + box1 + `","idempotency_key":"k1"}`},
				{"POST", "/api/v0/workspaces", `{"mode":"direct","folder_ref":"` + vault + `"}`},
				{"POST", "/api/v0/workspaces", `{"mode":"direct","folder_ref":"` + vault + `","machine":"` + box1 + `"}`},
				{"POST", "/api/v0/workspaces", `{"mode":"direct","folder":"/tmp/x","machine":"` + box1 + `"}`},
				{"POST", "/api/v0/machine-actions", `{"kind":"folder.check","machine":"` + box1 + `","input":{"folder":"/tmp/x"}}`},
				{"POST", "/api/v0/runners/codes", `{"machine":"` + box1 + `"}`},
				{"GET", "/api/v0/folders/" + vault + "/home-files", ""},
				{"GET", "/api/v0/folders", ""},
				{"GET", "/api/v0/harnesses", ""},
				{"GET", "/api/v0/harnesses/codex/models?access=subscription", ""},
				{"GET", "/api/v0/runners/" + box1, ""},
				{"GET", "/api/v0/packages", ""},
				{"GET", "/api/v0/agents/" + string(role.ID), ""},
			}
			if c.bobs {
				// A session where the agent cannot run says which machine could run it.
				asks = append(asks, ask{"POST", session, `{"agent":"` + string(role.ID) + `","scratch":"own","machine":"` + box2 + `"}`})
			} else {
				asks = append(asks, ask{"POST", "/api/v0/machine-actions", `{"kind":"folder.check","input":{"folder":"/tmp/x"}}`})
			}
			answers := func() (out []string) {
				for _, q := range asks {
					code, raw := with(t, x.env, key, q.method, q.path, q.body)
					if q.method == "POST" && code < 300 {
						t.Errorf("%s %s: %d %s", q.path, q.body, code, raw)
					}
					out = append(out, fmt.Sprint(code, " ", raw))
				}
				return out
			}
			// Each names it to who may know it, or finds it.
			told := 0
			for _, q := range asks {
				if q.method == "GET" && !strings.HasSuffix(q.path, "/home-files") { // that one asks the machine
					if _, raw := with(t, x.env, token, q.method, q.path, ""); strings.Contains(raw, "walrus") || strings.Contains(raw, box1) {
						told++
					} else {
						t.Logf("no word of it: %s %.300s", q.path, raw)
					}
				}
			}
			if told < 4 {
				t.Errorf("%d reads name the machine to the root: there is nothing to hide", told)
			}
			there := answers()
			for i, raw := range there {
				sent := asks[i].path + asks[i].body
				for _, w := range []string{hiddenName, "walrus-vault", "walrus-model", box1, vault} {
					if strings.Contains(raw, w) && !strings.Contains(sent, w) {
						t.Errorf("%s %s tells of %s: %.400s", asks[i].path, asks[i].body, w, raw)
					}
				}
			}
			execDB(t, x.jobsDB, `DELETE FROM runners WHERE json_extract(caps, '$.machine') = '`+box1+`'`)
			for i, none := range answers() {
				if none != there[i] {
					t.Errorf("%s %s:\n with the machine there: %.500s\n with none:              %.500s", asks[i].path, asks[i].body, there[i], none)
				}
			}
		})
	}
}

// A name or a folder that two machines have is the one machine's that the caller may list,
// and not two; and several machines online are counted and named without the hidden one.
func TestTheVisibleOneOfTwoMachinesIsPicked(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	const ref = "fld_00000000000000c1"
	boxOf(t, x.env, "den", x.bob.key.ID, queue.Capabilities{Machine: neverBox, OS: "linux"})
	for m, key := range map[string]string{box1: x.alice.key.ID, box2: x.bob.key.ID} {
		boxOf(t, x.env, "studio", key, queue.Capabilities{Machine: m, OS: "linux", Scratch: true, Folders: []queue.FolderInfo{{Ref: ref, Name: "site"}}})
	}
	key := keyWith(t, x.env, token, "not hers", `"policy":{"forbid":[{"action":"read","on":"Tree::`+x.alice.key.ID+`"}]}`).Key
	x.agentBy(t, key, "Otter")
	for _, body := range []string{`{"agent":"Otter","prompt":"hi","folder":"site"}`, `{"agent":"Otter","prompt":"hi","scratch":"own","on":"studio"}`} {
		if code, raw := with(t, x.env, token, "POST", "/api/v0/turns", body); code != http.StatusConflict || !strings.Contains(raw, box1) || !strings.Contains(raw, box2) {
			t.Errorf("the root, %s: %d %s", body, code, raw)
		}
		st := x.turnBy(t, key, body)
		if got := turnJob(t, x.env, st.Turn).Spec.Machine; got != box2 {
			t.Errorf("%s runs on %q, want Bob's", body, got)
		}
	}
	_, raw := with(t, x.env, key, "POST", "/api/v0/machine-actions", `{"kind":"folder.check","input":{"folder":"/tmp/x"}}`)
	if !strings.Contains(raw, "2 machines are online") || strings.Contains(raw, box1) || !strings.Contains(raw, box2) {
		t.Errorf("which machine: %s", raw)
	}
}

// A key that may list no machine at all uses one it can name, as before, and is told the name
// of none.
func TestAKeyThatListsNoMachinesStillNamesOne(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	for _, m := range []string{box1, box2} {
		boxOf(t, x.env, "studio", x.bob.key.ID, queue.Capabilities{Machine: m, OS: "linux", Scratch: true, Folders: []queue.FolderInfo{{Ref: "fld_00000000000000" + m[len(m)-2:], Name: "site"}}})
	}
	key := keyWith(t, x.env, x.bob.key.Key, "starter", `"policy":{"forbid":[{"action":"read"}]}`).Key
	if st := x.turnBy(t, x.bob.key.Key, `{"agent":"Mason","prompt":"hi","scratch":"own","on":"`+box1+`"}`); turnJob(t, x.env, st.Turn).Spec.Machine != box1 {
		t.Error("by its id")
	}
	x.agentBy(t, key, "Own")
	if st := x.turnBy(t, key, `{"agent":"Own","prompt":"hi","scratch":"own","on":"`+box1+`"}`); turnJob(t, x.env, st.Turn).Spec.Machine != box1 {
		t.Error("by its id, by a key that lists none")
	}
	for _, body := range []string{`{"agent":"Own","prompt":"hi","folder":"site"}`, `{"agent":"Own","prompt":"hi","scratch":"own","on":"studio"}`} {
		code, raw := with(t, x.env, key, "POST", "/api/v0/turns", body)
		if code != http.StatusConflict || strings.Contains(raw, "con_") || strings.Contains(raw, "fld_") {
			t.Errorf("%s: %d %s", body, code, raw)
		}
	}
}

// The counts beside the list of machines are of the machines in it, and control's record is
// told beside every machine alone: a broad read that a line on a tree narrows is told no more
// than its rows.
func TestTheCountsAreOfTheMachinesTold(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	boxOf(t, x.env, "hers", x.alice.key.ID, queue.Capabilities{Machine: box1, OS: "linux", Scratch: true})
	// Alice's agent asks for work there, which waits for it.
	x.turnBy(t, "tok_"+x.painter.Turn, `{"agent":"Easel","prompt":"dig","scratch":"own","on":"`+box1+`"}`)
	all := machinesOf(t, x.env)
	row := func(l RunnerList, id string) *RunnerInfo {
		if i := slices.IndexFunc(l.Runners, func(r RunnerInfo) bool { return r.ID == id }); i >= 0 {
			return &l.Runners[i]
		}
		return nil
	}
	if r := row(all, box1); r == nil || r.Delegated.Waiting != 1 || all.Record == nil {
		t.Fatalf("the root: %+v", all)
	}
	not := machinesAs(t, x.env, keyWith(t, x.env, token, "not hers", `"policy":{"forbid":[{"action":"read","on":"Tree::`+x.alice.key.ID+`"}]}`).Key)
	sum := Delegated{}
	for _, r := range not.Runners {
		sum.Busy, sum.Waiting = sum.Busy+r.Delegated.Busy, sum.Waiting+r.Delegated.Waiting
	}
	if row(not, box1) != nil || len(not.Runners) != len(all.Runners)-1 || not.Delegated != sum || not.Record != nil {
		t.Errorf("a list with one left out: %d rows, %+v, want %+v, record %v", len(not.Runners), not.Delegated, sum, not.Record)
	}
	// A line that leaves no machine out changes nothing.
	same := machinesAs(t, x.env, keyWith(t, x.env, token, "not his", `"policy":{"forbid":[{"action":"read","on":"Tree::`+x.bob.key.ID+`"}]}`).Key)
	if same.Delegated != all.Delegated || same.Record == nil || len(same.Runners) != len(all.Runners) {
		t.Errorf("a list with none left out: %+v, want %+v, record %v", same.Delegated, all.Delegated, same.Record)
	}
}

// What a plan shows of its use, read on a machine that is not there for the caller, is not
// told, in the list and in the stream.
func TestPlanUseOfAHiddenMachineIsNotTold(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	boxOf(t, x.env, "hers", x.alice.key.ID, queue.Capabilities{Machine: box1, OS: "linux"})
	e := event.Event{ID: "p-1", Kind: event.PlanUsage, Time: x.at, Vendor: "anthropic", Exchange: "x-1", Plan: &event.Plan{Subscription: "claude", Runner: box1, Window: "5h", WindowMinutes: 300, UsedPercent: 41}}
	if _, _, err := x.store.Append(e); err != nil {
		t.Fatal(err)
	}
	data := mustJSON(t, e)
	for lines, want := range map[string]bool{`{}`: true, `{"forbid":[{"action":"read","on":"Tree::` + x.alice.key.ID + `"}]}`: false} {
		k := keyWith(t, x.env, token, fmt.Sprint("plans ", want), `"policy":`+lines)
		chain, err := x.q.Chain(queue.DefaultTeam, k.ID)
		if err != nil {
			t.Fatal(err)
		}
		c := x.api.callerFor(run.KeyGrant(x.api.grantOwner(), k.ID, k.Name, chain))
		if got := len(usageOf(x.api.planUsage(c), "claude")) == 1; got != want {
			t.Errorf("%s: in the list %v", lines, got)
		}
		if _, ok := x.api.eventsFor(c, "streamEvents").serves(data); ok != want {
			t.Errorf("%s: in the stream %v", lines, ok)
		}
	}
}
