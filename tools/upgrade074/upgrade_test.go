package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// fixture names what the 0.7.3 folder holds (testdata/makefixture.go.txt).
type fixture struct {
	Agents, Sessions, Keys, Waiting map[string]string
	On                              string
}

// folder073 is a data folder 0.7.3 wrote: Direct, Copy and Sandbox agents, one
// removed; Flip and Narrow, which made an agent and a key each while they were
// Direct and are Copy agents since, Narrow's key with a line of its own; Chained,
// a Direct agent below two narrowed keys; a revoked key with a key and two agents
// below it; two turns that wait, a live on, and every setting changed.
func folder073(t *testing.T) (string, fixture) {
	t.Helper()
	home := t.TempDir()
	f, err := os.Open("testdata/v073.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return home, fx
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "fixture.json" {
			if err := json.Unmarshal(b, &fx); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(home, filepath.Base(h.Name)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func openDB(t *testing.T, home, file string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, file))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// change runs one statement on database file, to shape a folder, and it must
// change a row.
func change(t *testing.T, home, file, stmt string, args ...any) {
	t.Helper()
	db := openDB(t, home, file)
	defer db.Close()
	res, err := db.Exec(stmt, args...)
	if err != nil {
		t.Fatal(stmt, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		t.Fatalf("%s: no row", stmt)
	}
}

func one(t *testing.T, home, query string, args ...any) string {
	t.Helper()
	db := openDB(t, home, "jobs.db")
	defer db.Close()
	var v sql.NullString
	if err := db.QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatal(query, err)
	}
	return v.String
}

// dump is everything jobs.db holds: its schema and every row.
func dump(t *testing.T, file string) string {
	t.Helper()
	db := openDB(t, filepath.Dir(file), filepath.Base(file))
	defer db.Close()
	var b strings.Builder
	read := func(q string) (first []string) {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(q, err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			for i := range vals {
				vals[i] = new(any)
			}
			if err := rows.Scan(vals...); err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				fmt.Fprintf(&b, "%v|", *v.(*any))
			}
			first = append(first, fmt.Sprint(*vals[0].(*any)))
			b.WriteByte('\n')
		}
		return first
	}
	for _, table := range read(`SELECT name, sql FROM sqlite_master WHERE type = 'table' ORDER BY name`) {
		read(`SELECT * FROM "` + table + `" ORDER BY 1, 2`)
	}
	return b.String()
}

func upgraded(t *testing.T, home string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(home, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// refused runs the program, which must refuse with each of want, change nothing
// and leave no copy.
func refused(t *testing.T, home string, want ...string) {
	t.Helper()
	path := filepath.Join(home, "jobs.db")
	before := dump(t, path)
	err := run(home, io.Discard)
	if err == nil {
		t.Fatalf("it ran, want a refusal with %q", want)
	}
	for _, w := range append(want, "othing was changed") {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("it says %q, want %q", err, w)
		}
	}
	if copies, _ := filepath.Glob(path + ".before-*"); dump(t, path) != before || len(copies) != 0 {
		t.Errorf("the folder changed (copies %v)", copies)
	}
}

func openQueue(t *testing.T, home string) *queue.Queue {
	t.Helper()
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

// chains are the chains of the keys that work in home's jobs.db, of either
// release, the root first. Lines that cannot be read are nil.
func chains(t *testing.T, home string) map[string][]policy.Link {
	t.Helper()
	db := openDB(t, home, "jobs.db")
	defer db.Close()
	rows, err := db.Query(`SELECT id, COALESCE(made_by, ''), revoked IS NOT NULL, policy FROM api_keys`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		by    string
		ended bool
		spec  *policy.Spec
	}
	all := map[string]row{}
	for rows.Next() {
		var id, col string
		var r row
		if err := rows.Scan(&id, &r.by, &r.ended, &col); err != nil {
			t.Fatal(err)
		}
		var s policy.Spec
		if json.Unmarshal([]byte(col), &s) == nil {
			r.spec = &s
		}
		all[id] = r
	}
	out := map[string][]policy.Link{}
next:
	for id := range all {
		var up []policy.Link
		for at := id; at != ""; at = all[at].by {
			if all[at].ended {
				continue next
			}
			up = append(up, policy.Link{Key: at, Spec: all[at].spec})
		}
		slices.Reverse(up)
		out[id] = up
	}
	return out
}

// may are the actions chain lets happen, the box apart: 0.7.3 knew none.
func may(chain []policy.Link) []string {
	var out []string
	for action := range policy.Actions() {
		if action != "box" && policy.Decide(chain, policy.Ask{Action: action}).Allow {
			out = append(out, action)
		}
	}
	slices.Sort(out)
	return out
}

// in073 is chain as 0.7.3 held a turn of an agent of mode to it: a copy's lost
// permissions (policy.Under then), and applied nothing (Limits.OwnOnly).
func in073(chain []policy.Link, mode string) []policy.Link {
	if mode == "" || mode == policy.Direct {
		return chain
	}
	return append(slices.Clone(chain), policy.Link{Key: "mode", Spec: &policy.Spec{Forbid: []policy.Rule{{Action: "permissions"}, {Action: "applyWorkspace"}}}})
}

func noBoxOf(chain []policy.Link) policy.Decision { return policy.Decide(chain, policy.BoxAsk()) }

// keyOf is the key of the agent called name.
func keyOf(t *testing.T, home string, fx fixture, name string) string {
	t.Helper()
	return one(t, home, `SELECT key FROM agents WHERE id = ?`, fx.Agents[name])
}

// Every agent, and every key, may do after the upgrade what it could before, no
// less and no more. The two exceptions are told: what Narrow made, below lines of
// its own, loses what Narrow does. And each agent that ran with no box still may.
func TestNobodyMayDoLessOrMoreThanBefore(t *testing.T) {
	t.Parallel()
	home, fx := folder073(t)
	modes, ran := map[string]string{}, map[string]bool{}
	db := openDB(t, home, "jobs.db")
	rows, err := db.Query(`SELECT key, state, COALESCE(json_extract(data, '$.mode'), '') FROM agents`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var key, state, mode string
		if err := rows.Scan(&key, &state, &mode); err != nil {
			t.Fatal(err)
		}
		modes[key], ran[key] = mode, state == "builtin" || state == "" && mode == policy.Direct
	}
	rows.Close()
	db.Close()
	before := chains(t, home)
	said := upgraded(t, home)
	after := chains(t, home)
	if len(after) != len(before) || len(before) < 15 {
		t.Fatalf("%d keys work, %d before", len(after), len(before))
	}
	told := map[string]bool{keyOf(t, home, fx, "by Narrow"): true, fx.Keys["key by Narrow"]: true}
	for id, was := range before {
		had, has := may(in073(was, modes[id])), may(after[id])
		if told[id] {
			had = may(in073(was, policy.Copy))
		}
		if less := slices.ContainsFunc(strings.Split(said, "\n"), func(l string) bool {
			return strings.HasPrefix(l, "Key "+id+" ") && strings.Contains(l, "does less now")
		}); less != told[id] {
			t.Errorf("%s: told that it does less: %v, want %v", id, less, told[id])
		}
		if !slices.Equal(had, has) {
			t.Errorf("%s (mode %q) may do\n%v\nwant\n%v", id, modes[id], has, had)
		}
		if d := noBoxOf(after[id]); ran[id] && !d.Allow {
			t.Errorf("%s ran with no box and may not now: %s", id, d.Rule)
		}
	}
	// Each agent as this build reads it.
	saved, err := agents.Open(openQueue(t, home), event.Owner{Kind: event.OwnerPerson, ID: "own_0123456789abcdef"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range saved.List() {
		got[a.Name] = a.Mode + " " + a.Box
		if a.Harness != "claude" || a.Created.IsZero() || a.Owner.ID == "" {
			t.Errorf("%s lost a field: %+v", a.Name, a)
		}
	}
	for name, want := range map[string]string{"Lead": "direct none", "Chained": "direct none", "by Lead": "direct none", "by Flip": "direct none", "by Narrow": "direct none",
		"Builder": "copy ", "Flip": "copy ", "Narrow": "copy ", "Boxed": "copy "} {
		if got[name] != want {
			t.Errorf("agent %s is %q, want %q", name, got[name], want)
		}
	}
	if one(t, home, `SELECT json_extract(data, '$.mode') FROM agents WHERE id = ?`, fx.Agents["Boxed"]) != "copy" {
		t.Error("the Sandbox agent is still stored as one")
	}
	if b := one(t, home, `SELECT COALESCE(json_extract(data, '$.box'), '') FROM agents WHERE id = ?`, fx.Agents["Gone"]); b != "" {
		t.Error("the removed agent was changed")
	}
}

// Where a Copy agent's key is above a Direct agent's, both hold on the one key:
// it loses permissions but for the box, so the agent below runs as before.
func TestACopyAgentsKeyAboveADirectAgent(t *testing.T) {
	t.Parallel()
	home, fx := folder073(t)
	upgraded(t, home)
	if got, want := one(t, home, `SELECT policy FROM api_keys WHERE id = ?`, keyOf(t, home, fx, "Narrow")),
		`{"forbid":[{"action":"removeOn"},{"action":"permissions","except":["box"]},{"action":"applyWorkspace"}]}`; got != want {
		t.Errorf("Narrow's key holds %s, want %s", got, want)
	}
	// Alone, a Copy agent's key loses all of it.
	if got, want := one(t, home, `SELECT policy FROM api_keys WHERE id = ?`, keyOf(t, home, fx, "Builder")),
		`{"forbid":[{"action":"permissions"},{"action":"applyWorkspace"}]}`; got != want {
		t.Errorf("Builder's key holds %s, want %s", got, want)
	}
}

// What a Copy agent's key with no lines made goes to the first key above that
// does not lose the two lines so: past another such key, and no further than one
// that had lines of its own, below which it does less and is told.
func TestWhatACopyAgentMadeMovesUp(t *testing.T) {
	t.Parallel()
	root := func(home string) string { return one(t, home, `SELECT id FROM api_keys WHERE made_by IS NULL`) }
	by := func(home, id string) string { return one(t, home, `SELECT made_by FROM api_keys WHERE id = ?`, id) }

	home, fx := folder073(t)
	said := upgraded(t, home)
	for _, id := range []string{fx.Keys["key by Flip"], keyOf(t, home, fx, "by Flip")} {
		if by(home, id) != root(home) || !strings.Contains(said, "Key "+id+" ") {
			t.Errorf("%s is below %s, want the root, and told", id, by(home, id))
		}
	}
	for _, id := range []string{fx.Keys["key by Narrow"], keyOf(t, home, fx, "by Narrow")} {
		if by(home, id) != keyOf(t, home, fx, "Narrow") {
			t.Errorf("%s left the key it was below", id)
		}
	}
	if by(home, fx.Keys["key by Lead"]) != keyOf(t, home, fx, "Lead") {
		t.Error("what a Direct agent made moved")
	}

	// A Copy agent below a Copy agent, and a key below both.
	for _, c := range []struct{ top, below, want string }{{"Flip", "by Flip", ""}, {"Narrow", "by Narrow", "Narrow"}} {
		home, fx := folder073(t)
		change(t, home, "jobs.db", `UPDATE agents SET data = json_set(data, '$.mode', 'copy') WHERE id = ?`, fx.Agents[c.below])
		leaf := fx.Keys["key by "+c.top]
		change(t, home, "jobs.db", `UPDATE api_keys SET made_by = ? WHERE id = ?`, keyOf(t, home, fx, c.below), leaf)
		said := upgraded(t, home)
		want := root(home)
		if c.want != "" {
			want = keyOf(t, home, fx, c.want)
		}
		if got := by(home, leaf); got != want {
			t.Errorf("the key below %s and %s is below %s, want %s", c.top, c.below, got, want)
		}
		if less := strings.Contains(said, "Key "+leaf+" (key by "+c.top+") is below the key of the Copy agent"); less != (c.want != "") {
			t.Errorf("below %s: told that it does less: %v\n%s", c.top, less, said)
		}
	}
}

// letBox changes only what stands in the way by saying permissions, or by not
// saying the box, and leaves a line that names the box.
func TestLetBox(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		was, want string
		runs      bool
	}{
		{`{}`, `{}`, true},
		{`{"forbid":[{"action":"permissions"}]}`, `{"forbid":[{"action":"permissions","except":["box"]}]}`, true},
		{`{"forbid":[{"action":"permissions","except":["createAgent"]}]}`, `{"forbid":[{"action":"permissions","except":["createAgent","box"]}]}`, true},
		{`{"forbid":[{"action":"permissions","except":["box"]}]}`, `{"forbid":[{"action":"permissions","except":["box"]}]}`, true},
		{`{"forbid":[{"action":"permissions","on":"Agent::X"},{"action":"send"}]}`, `{"forbid":[{"action":"permissions","on":"Agent::X"},{"action":"send"}]}`, true},
		{`{"allow":[]}`, `{"allow":[{"action":"box","on":"Box::none"}]}`, true},
		{`{"allow":[{"action":"read"}]}`, `{"allow":[{"action":"read"},{"action":"box","on":"Box::none"}]}`, true},
		{`{"allow":[{"action":"permissions"}]}`, `{"allow":[{"action":"permissions"}]}`, true},
		// permissions on something else is no box.
		{`{"allow":[{"action":"permissions","on":"Agent::X"}]}`, `{"allow":[{"action":"permissions","on":"Agent::X"},{"action":"box","on":"Box::none"}]}`, true},
		{`{"allow":[{"action":"read"}],"forbid":[{"action":"permissions"}]}`, `{"allow":[{"action":"read"},{"action":"box","on":"Box::none"}],"forbid":[{"action":"permissions","except":["box"]}]}`, true},
		// The person's own word on the box.
		{`{"forbid":[{"action":"box"}]}`, `{"forbid":[{"action":"box"}]}`, false},
		{`{"forbid":[{"action":"permissions","on":"Box::none"}]}`, `{"forbid":[{"action":"permissions","on":"Box::none"}]}`, false},
		{`{"allow":[{"action":"permissions","except":["box"]}]}`, `{"allow":[{"action":"permissions","except":["box"]}]}`, false},
	} {
		s, err := queue.ColumnSpec(c.was)
		if err != nil {
			t.Fatal(c.was, err)
		}
		changed := letBox(&s)
		got, _ := queue.SpecColumn(s)
		if got != c.want || changed != (c.was != c.want) {
			t.Errorf("%s became %s (changed %v), want %s", c.was, got, changed, c.want)
		}
		root := policy.Root()
		if d := noBoxOf([]policy.Link{{Key: "root", Spec: &root}, {Key: "own", Spec: &s}}); d.Allow != c.runs {
			t.Errorf("%s: with no box %v (%s), want %v", got, d.Allow, d.Rule, c.runs)
		}
	}
}

// A tool named by itself, with no saved agent, ran with no box in the folder as it
// is. It goes on so under a root key the person narrowed, with no Direct agent to
// ask for it.
func TestAToolByItselfRunsAsBefore(t *testing.T) {
	t.Parallel()
	home, _ := folder073(t)
	change(t, home, "jobs.db", `UPDATE agents SET data = json_set(data, '$.mode', 'copy') WHERE state = ''`)
	change(t, home, "jobs.db", `UPDATE api_keys SET policy = '{"allow":[{"action":"read"},{"action":"write"}],"forbid":[{"action":"permissions"}]}' WHERE made_by IS NULL`)
	upgraded(t, home)
	key := one(t, home, `SELECT key FROM agents WHERE id = 'claude'`)
	if d := noBoxOf(chains(t, home)[key]); !d.Allow {
		t.Errorf("claude may not run with no box: %s", d.Rule)
	}
}

// The person's own line against running with no box is printed and left. So is a
// key whose lines cannot be read, which 0.7.3 let do nothing.
func TestWhatIsLeftIsTold(t *testing.T) {
	t.Parallel()
	home, fx := folder073(t)
	own := `{"forbid":[{"action":"box"}]}`
	change(t, home, "jobs.db", `UPDATE api_keys SET policy = ? WHERE id = ?`, own, fx.Keys["strict"])
	for _, name := range []string{"Builder", "Lead"} {
		change(t, home, "jobs.db", `UPDATE api_keys SET policy = 'not lines' WHERE id = ?`, keyOf(t, home, fx, name))
	}
	said := upgraded(t, home)
	if got := one(t, home, `SELECT policy FROM api_keys WHERE id = ?`, fx.Keys["strict"]); got != own {
		t.Errorf("the person's line became %s", got)
	}
	for _, name := range []string{"Builder", "Lead"} {
		if got := one(t, home, `SELECT policy FROM api_keys WHERE id = ?`, keyOf(t, home, fx, name)); got != "not lines" {
			t.Errorf("the key of %s became %s", name, got)
		}
	}
	for _, want := range []string{
		"Agent " + fx.Agents["Chained"] + " (Chained) asks for no box, as it ran before, and a key does not let it: " + fx.Keys["strict"] + " forbid box.",
		"Agent " + fx.Agents["Lead"] + " (Lead) asks for no box, as it ran before, and a key does not let it: " + keyOf(t, home, fx, "Lead") + " holds no policy that can be read.",
		"Agent " + fx.Agents["Builder"] + " (Builder) has key " + keyOf(t, home, fx, "Builder") + ", whose lines cannot be read",
		"Agent " + fx.Agents["Lost"] + " (Lost) has a key that ended",
		"Agent " + fx.Agents["Lost copy"] + " (Lost copy) has a key that ended",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, fx.Agents["Gone"]) {
		t.Error("it names a removed agent")
	}
	if v := one(t, home, `SELECT version FROM api_keys WHERE id = ?`, keyOf(t, home, fx, "Lost copy")); v != "1" {
		t.Error("the ended key got lines")
	}
}

// Where one key of a chain does not let an agent run with no box, no key of that
// chain is changed for it: a key made wider would give more to all below it, for an
// agent that gets nothing by it. Every key in the way is named.
func TestAChainIsWidenedWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	const above, below, own = `{"forbid":[{"action":"permissions"}]}`, `{"allow":[{"action":"read"},{"action":"write"}]}`, `{"forbid":[{"action":"permissions"},{"action":"send"}]}`
	for name, c := range map[string]struct {
		strict, ops, own string
		blocks           []string // the keys that name the box or cannot be read
	}{
		"every key can":                       {above, below, own, nil},
		"a forbid of box in the middle":       {above, `{"forbid":[{"action":"box"}]}`, own, []string{"ops"}},
		"a forbid of box at the top":          {`{"forbid":[{"action":"box"}]}`, below, own, []string{"strict"}},
		"a forbid of box on the agent's own":  {above, below, `{"forbid":[{"action":"box"}]}`, []string{"own"}},
		"an allow that leaves box out":        {above, `{"allow":[{"action":"permissions","except":["box"]}]}`, own, []string{"ops"}},
		"one key with both":                   {above, `{"forbid":[{"action":"permissions"},{"action":"box"}]}`, own, []string{"ops"}},
		"one key with an allow and a forbid":  {above, `{"allow":[{"action":"read"}],"forbid":[{"action":"box"}]}`, own, []string{"ops"}},
		"a key that cannot be read":           {above, `not lines`, own, []string{"ops"}},
		"the agent's own that cannot be read": {above, below, `not lines`, []string{"own"}},
		"two keys":                            {`{"forbid":[{"action":"box"}]}`, `not lines`, own, []string{"strict", "ops"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home, fx := folder073(t)
			ids := map[string]string{"strict": fx.Keys["strict"], "ops": fx.Keys["ops"], "own": keyOf(t, home, fx, "Chained")}
			was := map[string]string{"strict": c.strict, "ops": c.ops, "own": c.own}
			versions := map[string]string{}
			for k, id := range ids {
				change(t, home, "jobs.db", `UPDATE api_keys SET policy = ? WHERE id = ?`, was[k], id)
				versions[k] = one(t, home, `SELECT version FROM api_keys WHERE id = ?`, id)
			}
			said := upgraded(t, home)
			if d := noBoxOf(chains(t, home)[ids["own"]]); d.Allow != (c.blocks == nil) {
				t.Errorf("with no box: %v (%s)", d.Allow, d.Rule)
			}
			for k, id := range ids {
				got, v := one(t, home, `SELECT policy FROM api_keys WHERE id = ?`, id), one(t, home, `SELECT version FROM api_keys WHERE id = ?`, id)
				if same := got == was[k] && v == versions[k]; same != (c.blocks != nil) {
					t.Errorf("%s was %s and is %s, version %s then %s", k, was[k], got, versions[k], v)
				}
				if told := strings.Contains(said, "Key "+id+" ("); c.blocks == nil && !told {
					t.Errorf("not told that %s changed:\n%s", k, said)
				}
			}
			// The first of them is the one the refusal names, with how to change it.
			if c.blocks != nil && !strings.Contains(said, "PATCH /api/v0/keys/"+ids[c.blocks[0]]+" ") {
				t.Errorf("not told to change %s:\n%s", c.blocks[0], said)
			}
			for _, line := range strings.Split(said, "\n") {
				if !strings.Contains(line, "(Chained) asks for no box") {
					continue
				}
				// Each key without the line has to be changed for the agent to run.
				for k, id := range ids {
					if !strings.Contains(line, id) {
						t.Errorf("%s is in the way and not named: %s", k, line)
					}
				}
				return
			}
			if c.blocks != nil {
				t.Errorf("not told:\n%s", said)
			}
		})
	}
}

// Two agents below one key, one of them held back by a key of its own: the shared key
// is changed for the other, whichever comes first, and the text names only what is
// still in the way.
func TestAKeyTwoAgentsShare(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"0", "1000"} { // Chained first, then last
		home, fx := folder073(t)
		strict, ops, lead := fx.Keys["strict"], fx.Keys["ops"], keyOf(t, home, fx, "Lead")
		change(t, home, "jobs.db", `UPDATE api_keys SET made_by = ? WHERE id = ?`, strict, lead)
		change(t, home, "jobs.db", `UPDATE api_keys SET policy = '{"forbid":[{"action":"box"}]}' WHERE id = ?`, ops)
		change(t, home, "jobs.db", `UPDATE agents SET ord = ? WHERE id = ?`, order, fx.Agents["Chained"])
		said := upgraded(t, home)
		after := chains(t, home)
		if !noBoxOf(after[lead]).Allow || noBoxOf(after[keyOf(t, home, fx, "Chained")]).Allow {
			t.Errorf("order %s: Lead may not run with no box, or Chained may", order)
		}
		if got := one(t, home, `SELECT policy FROM api_keys WHERE id = ?`, strict); got != `{"forbid":[{"action":"permissions","except":["box"]}]}` {
			t.Errorf("order %s: the shared key holds %s", order, got)
		}
		i := strings.Index(said, "(Chained) asks for no box")
		if i < 0 {
			t.Fatalf("order %s: not told:\n%s", order, said)
		}
		if line, _, _ := strings.Cut(said[i:], "\n"); !strings.Contains(line, ops) || strings.Contains(line, strict) {
			t.Errorf("order %s: it says %s", order, line)
		}
	}
}

// A turn that waits, or whose on still delivers, goes on with no box when 0.7.3
// ran it with none. One in a copy does not, and one that is over is left.
func TestTurnsOf073GoOnWithNoBox(t *testing.T) {
	t.Parallel()
	home, fx := folder073(t)
	db := openDB(t, home, "jobs.db")
	turn := func(name string) string {
		var id string
		if err := db.QueryRow(`SELECT turn FROM jobs WHERE session = ? AND ended IS NOT NULL`, fx.Sessions[name]).Scan(&id); err != nil {
			t.Fatal(name, err)
		}
		return id
	}
	maker, over, inCopy := turn("claude"), turn("Lead"), turn("Builder")
	db.Close()
	change(t, home, "jobs.db", `UPDATE ons SET maker = json_object('session', ?, 'turn', ?) WHERE id = ?`, fx.Sessions["claude"], maker, fx.On)
	change(t, home, "jobs.db", `UPDATE jobs SET ended = NULL, state = 'queued' WHERE turn = ?`, inCopy)
	upgraded(t, home)
	for id, want := range map[string]string{fx.Waiting["Lead"]: "none", fx.Waiting["claude"]: "none", maker: "none", over: "", inCopy: ""} {
		if got := one(t, home, `SELECT COALESCE(json_extract(spec, '$.agent_box'), '') FROM jobs WHERE turn = ?`, id); got != want {
			t.Errorf("turn %s asks for %q, want %q", id, got, want)
		}
	}
	j, err := openQueue(t, home).JobByTurn(queue.DefaultTeam, fx.Waiting["Lead"])
	if err != nil || !queue.NoBox(j.Kind, j.Spec) {
		t.Errorf("this build reads the waiting turn as in the box: %v", err)
	}
}

// The record is owed each change of an agent and of a key's lines, under the
// key's next version, after what was due before.
func TestTheRecordIsOwedTheChanges(t *testing.T) {
	t.Parallel()
	home, fx := folder073(t)
	change(t, home, "jobs.db", `UPDATE api_keys SET made_due = 7 WHERE id = ?`, fx.Keys["script"])
	upgraded(t, home)
	facts, err := openQueue(t, home).DueFacts(100)
	if err != nil {
		t.Fatal(err)
	}
	changed, lines := []string{}, map[string]int{}
	for i, d := range facts {
		switch d.What {
		case queue.DueAgentChanged:
			changed = append(changed, d.Change.Keys...)
		case queue.DueKeyUpdated:
			lines[d.APIKey.ID] = d.APIKey.Version
		case queue.DueKeyMade:
			if d.APIKey.ID == fx.Keys["script"] && i > 0 && facts[i-1].What != queue.DueKeyMade && facts[i-1].What != queue.DueTurnAsked {
				t.Errorf("what was due before comes after %s", facts[i-1].What)
			}
		}
	}
	for _, want := range []string{fx.Agents["Lead"] + ".box", fx.Agents["Chained"] + ".box", fx.Agents["Boxed"] + ".mode"} {
		if !slices.Contains(changed, want) {
			t.Errorf("no settings.changed of %s: %v", want, changed)
		}
	}
	for id, want := range map[string]int{keyOf(t, home, fx, "Builder"): 2, keyOf(t, home, fx, "Narrow"): 2, fx.Keys["strict"]: 3, fx.Keys["ops"]: 3, keyOf(t, home, fx, "Lead"): 0} {
		if lines[id] != want {
			t.Errorf("key.updated of %s at version %d, want %d", id, lines[id], want)
		}
		if v := one(t, home, `SELECT version FROM api_keys WHERE id = ?`, id); want > 0 && v != fmt.Sprint(want) {
			t.Errorf("%s is at version %s, want %d", id, v, want)
		}
	}
}

// The copy beside jobs.db holds what it held. A second run says so, changes
// nothing and makes no other.
func TestASecondRunChangesNothing(t *testing.T) {
	t.Parallel()
	home, _ := folder073(t)
	path := filepath.Join(home, "jobs.db")
	before := dump(t, path)
	settings, _ := os.ReadFile(filepath.Join(home, "settings.db"))
	said := upgraded(t, home)
	copies, _ := filepath.Glob(path + ".before-0.7.4-*")
	if len(copies) != 1 || dump(t, copies[0]) != before || !strings.Contains(said, "Copy "+copies[0]+" to jobs.db, and start 0.7.3") {
		t.Fatalf("the copy: %v, want one of what was there, named as the way back", copies)
	}
	if info, err := os.Stat(copies[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the copy's mode: %v %v", info.Mode(), err)
	}
	once := dump(t, path)
	files, _ := os.ReadDir(home)
	if out := upgraded(t, home); !strings.Contains(out, "Nothing was changed") {
		t.Errorf("the second run says %q", out)
	}
	again, _ := os.ReadDir(home)
	if dump(t, path) != once || len(files) != len(again) {
		t.Error("the second run changed the folder")
	}
	if now, _ := os.ReadFile(filepath.Join(home, "settings.db")); !bytes.Equal(now, settings) {
		t.Error("settings.db changed")
	}
}

// Stopped before any one of its writes, it leaves jobs.db as it was, and the next
// run does all of it.
func TestAStopBetweenAnyTwoWrites(t *testing.T) {
	t.Parallel()
	home, _ := folder073(t)
	path := filepath.Join(home, "jobs.db")
	before, stops := dump(t, path), 0
	for at := 1; ; at++ {
		err := (&upgrade{home: home, out: io.Discard, stopAt: at, clock: clock.Now}).run()
		if err == nil {
			break
		}
		if !errors.Is(err, errStopped) {
			t.Fatalf("stopped before write %d: %v", at, err)
		}
		stops++
		if dump(t, path) != before {
			t.Fatalf("stopped before write %d: jobs.db changed", at)
		}
	}
	if stops < 25 {
		t.Errorf("%d stops, want one before each write", stops)
	}
	openQueue(t, home)
}

// It changes nothing while agentbus has the folder, while a turn runs or is set
// up, and in a folder of another release.
func TestRefusals(t *testing.T) {
	t.Parallel()
	t.Run("the service runs", func(t *testing.T) {
		home, _ := folder073(t)
		lock, err := os.OpenFile(filepath.Join(home, "events.db.lock"), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		refused(t, home, "agentbus is running")
	})
	for state, says := range map[string]string{queue.Running: "runs", queue.Taken: "is being set up"} {
		t.Run("a turn that "+says, func(t *testing.T) {
			home, fx := folder073(t)
			change(t, home, "jobs.db", `UPDATE jobs SET state = ? WHERE turn = ?`, state, fx.Waiting["Lead"])
			refused(t, home, "turn "+fx.Waiting["Lead"]+" of session "+fx.Sessions["Lead"]+" "+says)
		})
	}
	t.Run("a folder from before 0.7.3", func(t *testing.T) {
		home, _ := folder073(t)
		change(t, home, "jobs.db", `DELETE FROM meta WHERE key = 'shape'`)
		refused(t, home, "install 0.7.3 and run its upgrade073")
	})
	t.Run("a folder of a later release", func(t *testing.T) {
		home, _ := folder073(t)
		change(t, home, "jobs.db", `UPDATE meta SET value = '0.9.0' WHERE key = 'shape'`)
		refused(t, home, "does not know")
	})
	t.Run("settings that cannot be read", func(t *testing.T) {
		home, _ := folder073(t)
		change(t, home, "settings.db", `UPDATE settings SET value = '{' WHERE name = 'permissions'`)
		refused(t, home, "settings")
	})
	t.Run("no data folder", func(t *testing.T) {
		if err := run(t.TempDir(), io.Discard); err == nil || !strings.Contains(err.Error(), "holds no jobs.db") {
			t.Errorf("%v", err)
		}
	})
	// 0.7.3 does not start beside integrations it has not brought in.
	t.Run("integrations 0.7.3 has not read", func(t *testing.T) {
		home, _ := folder073(t)
		file := filepath.Join(home, "integrations", "integrations.json")
		text := []byte(`{"integrations":[]}`)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, text, 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, home, "integrations.json", "upgrade073 of 0.7.3")
		sum := sha256.Sum256(text)
		change(t, home, "jobs.db", `INSERT INTO meta(key, value) VALUES ('integrations.json', ?)`, hex.EncodeToString(sum[:]))
		upgraded(t, home)
	})
}

// It tells each value the person set that stops applying, the instructions
// whole, and those that stay; what looks like a secret is hidden. Who set
// nothing is told of none.
func TestWhatStopsApplyingIsTold(t *testing.T) {
	t.Parallel()
	home, _ := folder073(t)
	secret := "sk-ant-api03-" + strings.Repeat("Ab1", 30)
	change(t, home, "settings.db", `UPDATE settings SET value = json_object('text', ?) WHERE name = 'instructions'`, "Be brief in {session}.\nUse "+secret+" for it.\nSay what you did.\n")
	said := upgraded(t, home)
	for _, want := range []string{"cost cap of 2.5 USD", "7 idle days", "limit of 45 minutes", `allow rules: ["go test"]`, `ask rules: ["git push"]`, `forbid rules: ["rm"]`,
		"Be brief in {session}.\nUse ", " for it.\nSay what you did.\n", `home files: ["~/.aws/config"]`, "history budget: 0.3", "put away: 20", "No screen and no route"} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, secret) {
		t.Error("it printed a secret")
	}

	home, _ = folder073(t)
	change(t, home, "settings.db", `DELETE FROM settings`)
	if said := upgraded(t, home); strings.Contains(said, "stop applying") || strings.Contains(said, "keep the value") {
		t.Errorf("nothing was set, and it says:\n%s", said)
	}
	// 0 meant no limit, which stops applying too. A default stored is not told.
	home, _ = folder073(t)
	change(t, home, "settings.db", `DELETE FROM settings WHERE name = 'instructions'`)
	change(t, home, "settings.db", `UPDATE settings SET value = '{"limits.max_minutes_per_agent_turn":0,"limits.max_cost_usd_per_tree":0,"allow":["*", "tool:*"],"ask":[],"home_files":[]}'`)
	if said := upgraded(t, home); !strings.Contains(said, "limit of 0 minutes") || strings.Contains(said, "cost cap") || strings.Contains(said, "rules:") || strings.Contains(said, "keep the value") || strings.Contains(said, "instructions text") {
		t.Errorf("only the time limit was set, and it says:\n%s", said)
	}
}

// It tells what an agent may do that it could not, and names the keys to narrow.
func TestWhatIsGainedIsTold(t *testing.T) {
	t.Parallel()
	home, _ := folder073(t)
	said := upgraded(t, home)
	claude := one(t, home, `SELECT key FROM agents WHERE id = 'claude'`)
	for _, want := range []string{"Copy agents (Builder, Boxed, Flip, Narrow) may read, stop and rename every session", "may apply any copy", "claude (" + claude + ")"} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	// With Agents may apply on, a Direct agent applied any copy before.
	home, _ = folder073(t)
	change(t, home, "settings.db", `UPDATE settings SET value = '{"agent_api.apply":true}' WHERE name = 'permissions'`)
	if said := upgraded(t, home); strings.Contains(said, "may apply any copy") {
		t.Errorf("it could before:\n%s", said)
	}
}
