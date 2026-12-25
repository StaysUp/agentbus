package queue

// The saved agents, and the key each acts with (0.7.3, DESIGN_policy.md
// sections 6 and 7). They are here, beside the keys, so an agent and its key
// are made in one transaction and end in one.
//
// An agent's key is a row of api_keys with the agent's id and no hash: no
// value of it exists, so nothing can present it from outside. AgentBus uses it
// when the agent's turns run. The schema holds the rule that every agent has
// one: agents.key is NOT NULL, and names a key of that same agent.
//
// Agent rows come in three states (agentrow): the person's; removed, whose key
// has ended; and built in, one for each harness a turn may name by itself
// (claude, the shell), so such a turn acts with a key too.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// AgentsSchema makes the agents' tables. The one-time upgrade
// (tools/upgrade073) makes them from it too.
const AgentsSchema = `
CREATE TABLE IF NOT EXISTS agents (
	id      TEXT PRIMARY KEY,
	ord     INTEGER NOT NULL,
	data    TEXT,
	state   TEXT NOT NULL DEFAULT '',
	key     TEXT NOT NULL UNIQUE,
	updated INTEGER NOT NULL,
	FOREIGN KEY (key, id) REFERENCES api_keys(id, agent)
);
-- One row per change of an agent: the settings.changed event the record gets
-- (due.go). due is its mark, cleared once the record holds it.
CREATE TABLE IF NOT EXISTS agent_changes (
	seq     INTEGER PRIMARY KEY AUTOINCREMENT,
	id      TEXT NOT NULL UNIQUE,
	time    INTEGER NOT NULL,
	keys    TEXT NOT NULL,
	actor   TEXT NOT NULL DEFAULT '',
	package TEXT NOT NULL DEFAULT '',
	due     INTEGER
);
`

// ErrNoAgentKey: a turn names an agent that has no row, so no key.
var ErrNoAgentKey = errors.New("queue: the turn's agent has no key")

// BuiltIns are the harnesses a turn may name by themselves: each with a
// subscription of its own, and each with no model (the shell).
func BuiltIns() []string {
	var out []string
	for _, h := range harness.All() {
		if i := h.Info(); i.NoModel || harness.Offers(i, harness.Subscription) {
			out = append(out, i.Name)
		}
	}
	return out
}

// AgentKeyName is the name of agent id's key.
func AgentKeyName(id string) string { return "agent " + id }

// NewKeyID is a new key's id: key_ and 16 hex digits.
func NewKeyID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("queue: key id: %w", err)
	}
	return "key_" + hex.EncodeToString(b), nil
}

// Agents are every agent row, in the order they were made.
func (q *Queue) Agents() ([]agentrow.Row, error) {
	rows, err := q.rd.Query(`SELECT id, data, state, key FROM agents ORDER BY ord, id`)
	if err != nil {
		return nil, fmt.Errorf("queue: read agents: %w", err)
	}
	var out []agentrow.Row
	for rows.Next() {
		var r agentrow.Row
		var data sql.NullString
		if err := rows.Scan(&r.ID, &data, &r.State, &r.Key); err != nil {
			rows.Close()
			return nil, fmt.Errorf("queue: read agents: %w", err)
		}
		if data.Valid {
			r.Data = json.RawMessage(data.String)
		}
		out = append(out, r)
	}
	if err := closeRows(rows); err != nil {
		return nil, fmt.Errorf("queue: read agents: %w", err)
	}
	return out, nil
}

// AddAgent makes an agent and its key in one transaction, with their events
// due, and answers the key's id. The key is made by the caller's acting key
// (actingKey), and spec is its own lines, held to that key's as any new key's are
// (policyUnder, *policy.Gap).
func (q *Queue) AddAgent(id string, data json.RawMessage, spec policy.Spec, c agentrow.Change) (key string, err error) {
	now := q.now()
	err = q.tx(func(tx *sql.Tx) error {
		if err := live(tx, DefaultTeam, []string{c.Ref}); err != nil {
			return err
		}
		maker, err := actingKey(tx, DefaultTeam, c.Ref)
		if err != nil {
			return err
		}
		if key, err = agentKeyTx(tx, id, maker, spec, c.By, now); err != nil {
			return err
		}
		if err := putAgentTx(tx, id, data, agentrow.Saved, key, now); err != nil {
			return err
		}
		return agentChangedTx(tx, c, now)
	})
	if err != nil {
		return "", err
	}
	q.tell()
	return key, nil
}

// SetAgent replaces agent id's data. Its key stays, and forbids each of lose too
// from then on, in the same transaction: both land, or neither.
func (q *Queue) SetAgent(id string, data json.RawMessage, lose []policy.Rule, c agentrow.Change) error {
	return q.changeAgent(c, func(tx *sql.Tx, now time.Time) error {
		if err := agentLosesTx(tx, id, lose, c.By, now); err != nil {
			return err
		}
		return oneRow(tx.Exec(`UPDATE agents SET data = ?, updated = ? WHERE id = ? AND state = ?`, string(data), nanos(now), id, agentrow.Saved))
	})
}

// agentLosesTx makes the key of saved agent id forbid each of rules it does not
// forbid yet. It only takes away, so whoever may edit the agent may do it. A key
// that has ended, and one whose lines cannot be read, allow nothing already.
func agentLosesTx(tx *sql.Tx, id string, rules []policy.Rule, by json.RawMessage, now time.Time) error {
	if len(rules) == 0 {
		return nil
	}
	k, err := scanKey(tx.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE team = ? AND revoked IS NULL AND id = (SELECT key FROM agents WHERE id = ? AND state = ?)`,
		DefaultTeam, id, agentrow.Saved))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("queue: read key: %w", err)
	}
	if k.Policy == nil {
		return nil
	}
	spec, added := k.Policy.Losing(rules)
	if !added {
		return nil
	}
	return setLinesTx(tx, DefaultTeam, k.ID, spec, by, now)
}

// RemoveAgent removes agent id and ends its key, and with it every key made
// below it (live.go), in one transaction. Its data stays in its row.
func (q *Queue) RemoveAgent(id string, c agentrow.Change) error {
	return q.changeAgent(c, func(tx *sql.Tx, now time.Time) error {
		if err := oneRow(tx.Exec(`UPDATE agents SET state = ?, updated = ? WHERE id = ? AND state = ?`, agentrow.Removed, nanos(now), id, agentrow.Saved)); err != nil {
			return err
		}
		var key string
		if err := tx.QueryRow(`SELECT key FROM agents WHERE id = ?`, id).Scan(&key); err != nil {
			return fmt.Errorf("queue: read agent: %w", err)
		}
		// A key revoked before its agent was removed has ended already.
		if _, err := revokeTx(tx, DefaultTeam, key, c.By, now); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	})
}

func (q *Queue) changeAgent(c agentrow.Change, f func(*sql.Tx, time.Time) error) error {
	now := q.now()
	err := q.tx(func(tx *sql.Tx) error {
		if err := live(tx, DefaultTeam, []string{c.Ref}); err != nil {
			return err
		}
		if err := f(tx, now); err != nil {
			return err
		}
		return agentChangedTx(tx, c, now)
	})
	if err == nil {
		q.tell()
	}
	return err
}

// oneRow is a write's error, or ErrNotFound when it changed no row.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("queue: write agent: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("queue: write agent: %w", err)
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

func putAgentTx(tx *sql.Tx, id string, data json.RawMessage, state, key string, now time.Time) error {
	var d any
	if data != nil {
		d = string(data)
	}
	if _, err := tx.Exec(`INSERT INTO agents(id, ord, data, state, key, updated)
		VALUES (?, (SELECT COALESCE(MAX(ord), 0) + 1 FROM agents), ?, ?, ?, ?)`, id, d, state, key, nanos(now)); err != nil {
		return fmt.Errorf("queue: write agent: %w", err)
	}
	return nil
}

// agentChangedTx notes change c for the record, in the change's own
// transaction, so neither is kept without the other.
func agentChangedTx(tx *sql.Tx, c agentrow.Change, now time.Time) error {
	keys, err := json.Marshal(c.Keys)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO agent_changes(id, time, keys, actor, package, due) VALUES (?, ?, ?, ?, ?, `+nextDue+`)`,
		NewID("evt_"), nanos(now), string(keys), string(c.By), string(c.Package)); err != nil {
		return fmt.Errorf("queue: write agent change: %w", err)
	}
	return nil
}

// agentKeyTx makes the key of agent id, made by key maker, with its own lines
// spec: a row with no hash.
func agentKeyTx(tx *sql.Tx, id, maker string, spec policy.Spec, by json.RawMessage, now time.Time) (string, error) {
	if maker == "" {
		return "", ErrMakerRevoked // no key is left to make it
	}
	if err := live(tx, DefaultTeam, []string{maker}); err != nil {
		return "", err
	}
	return valuelessKeyTx(tx, AgentKeyName(id), id, maker, spec, by, now)
}

// valuelessKeyTx inserts a key with no hash: an agent's, or a root nobody
// holds (newRootTx). Its key.created is due with it.
func valuelessKeyTx(tx *sql.Tx, name, agent, maker string, spec policy.Spec, by json.RawMessage, now time.Time) (string, error) {
	key, err := NewKeyID()
	if err != nil {
		return "", err
	}
	col, err := policyUnder(tx, DefaultTeam, maker, spec)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO api_keys (id, team, name, created, policy, made_by, agent, made_actor, made_due) VALUES (?, ?, ?, ?, ?, ?, ?, ?, `+nextDue+`)`,
		key, DefaultTeam, name, nanos(now), col, nullable(maker), nullable(agent), string(by)); err != nil {
		return "", fmt.Errorf("queue: keep key: %w", err)
	}
	return key, nil
}

// builtInsTx gives every built-in harness that has no row one, with a key made
// by root. again also gives a new key to one whose key has ended: only when a
// new root was made, since the old root took them all with it.
func builtInsTx(tx *sql.Tx, root string, again bool, now time.Time) error {
	for _, name := range BuiltIns() {
		var state, key string
		err := tx.QueryRow(`SELECT state, key FROM agents WHERE id = ?`, name).Scan(&state, &key)
		found := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("queue: read agent: %w", err)
		}
		if found {
			if !again || state != agentrow.BuiltIn {
				continue
			}
			if err := live(tx, DefaultTeam, []string{key}); err == nil {
				continue
			} else if !errors.Is(err, ErrTreeRevoked) {
				return err
			}
		}
		if key, err = agentKeyTx(tx, name, root, policy.Spec{}, nil, now); err != nil {
			return err
		}
		if !found {
			if err := putAgentTx(tx, name, nil, agentrow.BuiltIn, key, now); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`UPDATE agents SET key = ?, updated = ? WHERE id = ?`, key, nanos(now), name); err != nil {
			return fmt.Errorf("queue: write agent: %w", err)
		}
	}
	return nil
}

// agentOfSpec is the id of the agent row a turn of spec acts as: its saved
// agent, or the harness it names by itself.
func agentOfSpec(spec Spec) string {
	if spec.AgentID != "" {
		return string(spec.AgentID)
	}
	return spec.Harness
}

// keyOfAgent is the key the agent of a turn of spec acts with. ErrNoAgentKey
// when no row holds the agent: such a turn is never made.
func keyOfAgent(db rowReader, spec Spec) (string, error) {
	var key string
	err := db.QueryRow(`SELECT key FROM agents WHERE id = ?`, agentOfSpec(spec)).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoAgentKey
	}
	if err != nil {
		return "", fmt.Errorf("queue: read agent: %w", err)
	}
	return key, nil
}

// keyOfTurn is the key turn acted with, its agent's; "" for a turn no job
// holds.
func keyOfTurn(db rowReader, team, turn string) (string, error) {
	var key string
	err := db.QueryRow(`SELECT COALESCE(json_extract(spec, '$.agent_key'), '') FROM jobs WHERE team = ? AND turn = ?`, team, turn).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("queue: read job: %w", err)
	}
	return key, nil
}

// actingKey is the key that makes what caller ref makes: a turn's agent's key;
// for a cockpit sign-in the key that made it, since a sign-in only holds its
// maker's key in a browser, so rotating sign-ins ends nothing they made; an
// API key itself; and the root for the person with none.
func actingKey(db rowReader, team, ref string) (string, error) {
	switch {
	case ref == "":
		return rootOf(db, team)
	case !isKey(ref):
		return keyOfTurn(db, team, ref)
	}
	k, err := scanKey(db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE team = ? AND id = ?`, team, ref))
	if err != nil {
		return "", fmt.Errorf("queue: read key: %w", err)
	}
	return k.acting(), nil
}

// acting is the key k acts with: for a cockpit sign-in the key it holds in the
// browser, its maker; any other key itself. A sign-in holds no lines of its own,
// and none can be given to it (UpdateKey). One whose row holds some all the same,
// or some that cannot be read, acts as itself, so that they bind what it makes.
func (k Key) acting() string {
	if k.SignIn && k.MadeBy != "" && k.Policy != nil && k.Policy.Allow == nil && len(k.Policy.Forbid) == 0 {
		return k.MadeBy
	}
	return k.ID
}

// AgentsBelow are the agents whose key is key or one made below it, at any
// depth: those a revoke of key ends.
func (q *Queue) AgentsBelow(team, key string) (out []ids.AgentID, removed map[ids.AgentID]bool, err error) {
	rows, err := q.rd.Query(`WITH RECURSIVE below(id) AS (
			SELECT ?2 UNION SELECT k.id FROM below b CROSS JOIN api_keys k ON k.team = ?1 AND k.made_by = b.id)
		SELECT a.id, a.state = '`+agentrow.Removed+`' FROM below b CROSS JOIN agents a ON a.key = b.id ORDER BY a.ord`, team, key)
	if err != nil {
		return nil, nil, fmt.Errorf("queue: read agents: %w", err)
	}
	removed = map[ids.AgentID]bool{}
	for rows.Next() {
		var id ids.AgentID
		var gone bool
		if err := rows.Scan(&id, &gone); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("queue: read agents: %w", err)
		}
		out, removed[id] = append(out, id), gone
	}
	if err := closeRows(rows); err != nil {
		return nil, nil, fmt.Errorf("queue: read agents: %w", err)
	}
	return out, removed, nil
}
