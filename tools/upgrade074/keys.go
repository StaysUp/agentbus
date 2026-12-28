package main

// What the upgrade does to the keys. First the Copy agents' (copyAgents), then
// whoever runs with no box (noBox). The order says what wins on a key where the
// two meet, a Copy agent's that made a Direct agent: it gets forbid permissions
// except box, so the agent it made runs as before. The Copy agent itself stays
// in the box: a copy always is (queue/box.go).

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// key is one key: as 0.7.3 kept it, and as it is to be.
type key struct {
	id, name, agent string
	ended           bool // revoked itself
	col             string
	was             *policy.Spec // nil when its lines cannot be read
	wasBy           string

	lines *policy.Spec
	by    string
}

func (k *key) String() string { return k.id + " (" + k.name + ")" }

func (u *upgrade) readKeys(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, name, COALESCE(agent, ''), revoked IS NOT NULL, policy, COALESCE(made_by, '') FROM api_keys ORDER BY created, rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	u.byID = map[string]*key{}
	for rows.Next() {
		k := &key{}
		if err := rows.Scan(&k.id, &k.name, &k.agent, &k.ended, &k.col, &k.wasBy); err != nil {
			return err
		}
		k.by = k.wasBy
		if spec, err := queue.ColumnSpec(k.col); err == nil {
			lines := spec.Clone()
			k.was, k.lines = &spec, &lines
		}
		u.keys, u.byID[k.id] = append(u.keys, k), k
	}
	return rows.Err()
}

// chain is id's key and those above it, the root first, as they are to be. nil
// when one has ended or is not there: then the key works no more.
func (u *upgrade) chain(id string) []*key {
	var out []*key
	for id != "" {
		k := u.byID[id]
		if k == nil || k.ended || slices.Contains(out, k) {
			return nil
		}
		out, id = append(out, k), k.by
	}
	slices.Reverse(out)
	return out
}

func links(chain []*key) []policy.Link {
	var out []policy.Link
	for _, k := range chain {
		out = append(out, policy.Link{Key: k.id, Spec: k.lines})
	}
	return out
}

// copyAgents makes each Copy agent's key lose what the agent's mode took away
// in 0.7.3 (policy.CopyLines). The mode took it from the agent's turns alone,
// and a line holds for every key below too. So what such a key made, an agent or
// a key, moves up to the first key that does not lose them so, and keeps what it
// had: a key with no lines of its own narrowed nothing. Below one that had
// lines a move would widen, so what it made stays there and is told.
func (u *upgrade) copyAgents(said *strings.Builder) {
	lost, bare := map[*key]*agent{}, map[*key]bool{}
	n := 0
	for _, a := range u.agents {
		if a.state != agentrow.Saved || a.mode != policy.Copy && a.mode != "sandbox" {
			continue
		}
		k := u.byID[a.key]
		switch {
		case u.chain(a.key) == nil:
			fmt.Fprintf(said, "Agent %s (%s) has a key that ended, so it runs no turn. Its key was left as it is.\n", a.id, a.name)
			continue
		case k.lines == nil:
			fmt.Fprintf(said, "Agent %s (%s) has key %s, whose lines cannot be read, so it may do nothing. Its key was left as it is. Give it lines again: %s.\n", a.id, a.name, k.id, patch(k.id))
			continue
		}
		lines, added := k.lines.Losing(policy.CopyLines())
		if !added {
			continue
		}
		bare[k] = k.lines.Allow == nil && len(k.lines.Forbid) == 0
		k.lines, lost[k] = &lines, a
		n++
	}
	if n > 0 {
		fmt.Fprintf(said, "%d Copy agents: their keys now hold forbid permissions and forbid applyWorkspace, which their mode did before.\n", n)
	}
	for _, k := range u.keys {
		m := u.byID[k.by]
		if k.ended || !bare[m] {
			continue
		}
		from := m
		for bare[m] {
			m = u.byID[m.by]
		}
		k.by = m.id
		fmt.Fprintf(said, "Key %s was made by the Copy agent %s (%s). It is below key %s now, so it keeps what it had. Removing that agent no longer ends it: revoke it yourself if you do not need it.\n",
			k, lost[from].id, lost[from].name, m)
	}
	for _, k := range u.keys {
		chain := u.chain(k.id)
		if chain == nil || lost[k] != nil {
			continue
		}
		var under *key
		held := policy.Spec{} // all that is forbidden on the way
		for _, up := range chain {
			if lost[up] != nil {
				under = up
			}
			if up.was != nil {
				held.Forbid = append(held.Forbid, up.was.Forbid...)
			}
		}
		if under == nil {
			continue
		}
		if _, loses := held.Losing(policy.CopyLines()); loses {
			a := lost[under]
			fmt.Fprintf(said, "Key %s is below the key of the Copy agent %s (%s), which had lines of its own, so it stays there and does less now: it may no longer change permissions or apply a copy. To give that back, take the two lines off key %s: %s. The Copy agent may do both then too.\n",
				k, a.id, a.name, under.id, patch(under.id))
		}
	}
}

// noBox lets each agent that ran with no box go on so: the Direct ones, and
// each harness a turn names by itself. Every key above one, from the root down,
// must let it, so they change together or not at all: where one still does not,
// by a line of the person's own that names the box or because its lines cannot
// be read, none of them is changed for that agent.
func (u *upgrade) noBox(said *strings.Builder) {
	n := 0
	var left []func() // told last, once every key is as it is to be
	for _, a := range u.agents {
		if a.state != agentrow.BuiltIn && (a.state != agentrow.Saved || a.mode != policy.Direct) {
			continue
		}
		what := "Agent " + a.id
		if a.name != "" {
			what += " (" + a.name + ")"
		}
		chain := u.chain(a.key)
		if chain == nil {
			fmt.Fprintf(said, "%s has a key that ended, so it runs no turn. Its key was left as it is.\n", what)
			continue
		}
		// Tried on copies of the lines first.
		tried, wider := links(chain), map[*key]*policy.Spec{}
		for i, k := range chain {
			if k.lines == nil {
				continue
			}
			if lines := k.lines.Clone(); letBox(&lines) {
				tried[i].Spec, wider[k] = &lines, &lines
			}
		}
		if d := policy.Decide(tried, policy.BoxAsk()); !d.Allow {
			left = append(left, func() {
				fmt.Fprintf(said, "%s asks for no box, as it ran before, and a key does not let it: %s. This was left as it is. Its turns in your folder itself end failed until you change that key (%s) or take box: none off the agent.", what, d.Rule, patch(d.Key))
				for _, l := range links(chain) {
					if l.Key != d.Key && !policy.Decide([]policy.Link{l}, policy.BoxAsk()).Allow {
						fmt.Fprintf(said, " Key %s does not let it either: change it too.", u.byID[l.Key])
					}
				}
				said.WriteByte('\n')
			})
			continue
		}
		for _, k := range chain {
			if lines := wider[k]; lines != nil {
				k.lines = lines
				fmt.Fprintf(said, "Key %s lets an agent run with no box now, since %s ran so.\n", k, strings.ToLower(what[:1])+what[1:])
			}
		}
		if a.state == agentrow.Saved {
			n++
		}
	}
	for _, tell := range left {
		tell()
	}
	if n > 0 {
		fmt.Fprintf(said, "%d Direct agents ask for no box, and run as before.\n", n)
	}
}

// letBox makes s let a turn run with no box, and says whether that changed it.
// Each forbid permissions on anything skips the box, and an allow list that
// does not name it allows it. A line that names the box stays as it is.
func letBox(s *policy.Spec) (changed bool) {
	allows := func(one policy.Spec) bool {
		return policy.Decide([]policy.Link{{Key: "one", Spec: &one}}, policy.BoxAsk()).Allow
	}
	ask := policy.BoxAsk()
	for i, r := range s.Forbid {
		if r.Action == policy.Permissions.String() && r.On == "" && !allows(policy.Spec{Forbid: []policy.Rule{r}}) {
			s.Forbid[i].Except, changed = append(r.Except, ask.Action), true
		}
	}
	names := func(r policy.Rule) bool {
		return r.Action == ask.Action || strings.HasPrefix(r.On, policy.Box+"::") ||
			slices.ContainsFunc(r.Except, func(x string) bool { return x == ask.Action || strings.HasPrefix(x, policy.Box+"::") })
	}
	if s.Allow != nil && !allows(policy.Spec{Allow: s.Allow}) && !slices.ContainsFunc(s.Allow, names) {
		s.Allow, changed = append(s.Allow, policy.Rule{Action: ask.Action, On: ask.On}), true
	}
	return changed
}

// writeKeys writes every key that changed, those above first: its lines under
// its next version, with the key.updated the record is owed (queue.UpdateKey),
// and the key it is below.
func (u *upgrade) writeKeys(tx *sql.Tx) error {
	done := map[*key]bool{}
	var write func(k *key) error
	write = func(k *key) error {
		if k == nil || done[k] {
			return nil
		}
		done[k] = true
		if err := write(u.byID[k.by]); err != nil {
			return err
		}
		if k.by != k.wasBy {
			if _, err := u.exec(tx, `UPDATE api_keys SET made_by = ? WHERE id = ?`, k.by, k.id); err != nil {
				return err
			}
		}
		if k.lines == nil {
			return nil
		}
		was, err := queue.SpecColumn(*k.was)
		if err != nil {
			return err
		}
		col, err := queue.SpecColumn(*k.lines)
		if err != nil || col == was {
			return err
		}
		if _, err := u.exec(tx, `INSERT INTO key_changes (id, key, time, version, policy, was, due) SELECT ?, id, ?, version + 1, ?, policy, ? FROM api_keys WHERE id = ?`,
			queue.NewID("evt_"), u.now.UnixNano(), col, u.owe(), k.id); err != nil {
			return err
		}
		_, err = u.exec(tx, `UPDATE api_keys SET policy = ?, version = version + 1 WHERE id = ?`, col, k.id)
		return err
	}
	for _, k := range u.keys {
		if err := write(k); err != nil {
			return err
		}
	}
	return nil
}

// patch is how the person changes key id.
func patch(id string) string {
	return "PATCH /api/v0/keys/" + id + ` with its "version" and the new "policy"`
}
