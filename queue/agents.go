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
// Agent rows come in two states (agentrow): the person's, and removed, whose key
// has ended. A command is no agent, so it has no row: it acts with its caller's
// key (box.go).

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// agentsSchema makes the agents' tables.
const agentsSchema = `
CREATE TABLE IF NOT EXISTS agents (
	id      TEXT PRIMARY KEY,
	ord     INTEGER NOT NULL,
	data    TEXT,
	state   TEXT NOT NULL DEFAULT '',
	key     TEXT NOT NULL UNIQUE,
	updated INTEGER NOT NULL,
	-- How often the agent was changed, its making and removal too (agentChangedTx).
	version INTEGER NOT NULL DEFAULT 0,
	FOREIGN KEY (key, id) REFERENCES api_keys(id, agent)
);
-- The agents whose turns are placed by needs, and those needs, their package's
-- and their own (needs.go): a take asks it for each queued turn, and reads no
-- agent's row, whose role is long. It replaces agents_with_needs, which held
-- only the package's (0.8.1), so a data folder of that release gets it at open.
DROP INDEX IF EXISTS agents_with_needs;
CREATE INDEX IF NOT EXISTS agents_needs ON agents(id, json_extract(data, '$.from.needs'), json_extract(data, '$.needs'))
	WHERE json_extract(data, '$.from.needs') IS NOT NULL OR json_extract(data, '$.needs') IS NOT NULL;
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

// ErrNoAgentKey: a turn names an agent that has no row, so no key, or a command
// has no caller whose key it could act with.
var ErrNoAgentKey = errors.New("queue: the turn's agent has no key")

// agentKeyName is the name of agent id's key.
func agentKeyName(id string) string { return "agent " + id }

// newKeyID is a new key's id: key_ and 16 hex digits.
func newKeyID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("queue: key id: %w", err)
	}
	return "key_" + hex.EncodeToString(b), nil
}

// Agents are every agent row, in the order they were made.
func (q *Queue) Agents() ([]agentrow.Row, error) {
	rows, err := q.rd.Query(`SELECT id, data, state, key, version FROM agents ORDER BY ord, id`)
	if err != nil {
		return nil, fmt.Errorf("queue: read agents: %w", err)
	}
	var out []agentrow.Row
	for rows.Next() {
		var r agentrow.Row
		var data sql.NullString
		if err := rows.Scan(&r.ID, &data, &r.State, &r.Key, &r.Version); err != nil {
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
	key, _, err = q.AddAgentAt(id, data, spec, c)
	return key, err
}

// AddAgentAt is AddAgent, answering the agent's version too.
func (q *Queue) AddAgentAt(id string, data json.RawMessage, spec policy.Spec, c agentrow.Change) (key string, version int64, err error) {
	now := q.now()
	err = q.tx(func(tx *sql.Tx) error {
		maker, err := q.agentMaker(tx, c.Asker)
		if err != nil {
			return err
		}
		if key, err = valuelessKeyTx(tx, agentKeyName(id), id, maker, spec, c.By, now); err != nil {
			return err
		}
		if err := putAgentTx(tx, id, data, agentrow.Saved, key, now); err != nil {
			return err
		}
		version, err = agentChangedTx(tx, id, c, now)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	q.tell()
	return key, version, nil
}

// agentMaker is the key that makes an agent for asker, which may make one still.
func (q *Queue) agentMaker(tx *sql.Tx, asker agentrow.Asker) (string, error) {
	by, err := askerOf(asker)
	if err != nil {
		return "", err
	}
	if err := q.askerLive(tx, DefaultTeam, by); err != nil {
		return "", err
	}
	maker, err := actingKey(tx, DefaultTeam, by.ref())
	if err != nil {
		return "", err
	}
	if maker == "" {
		return "", ErrMakerRevoked // no key is left to make it
	}
	return maker, live(tx, DefaultTeam, []string{maker})
}

// MayAddAgent says whether AddAgent would make an agent with the lines spec for by
// now, as its error. It writes nothing.
func (q *Queue) MayAddAgent(by *By, spec policy.Spec) error {
	return q.tx(func(tx *sql.Tx) error {
		maker, err := q.agentMaker(tx, by)
		if err != nil {
			return err
		}
		_, err = policyUnder(tx, DefaultTeam, maker, spec)
		return err
	})
}

// SetAgent replaces agent id's data. Its key stays as it is.
func (q *Queue) SetAgent(id string, data json.RawMessage, c agentrow.Change) error {
	_, err := q.SetAgentAt(id, data, c)
	return err
}

// SetAgentAt is SetAgent, answering the version the change made.
func (q *Queue) SetAgentAt(id string, data json.RawMessage, c agentrow.Change) (version int64, err error) {
	return q.changeAgent(id, c, setData(id, data))
}

// AgentData is one agent's new data, and who changes it.
type AgentData struct {
	ID     string
	Data   json.RawMessage
	Change agentrow.Change
}

// SetAgents is SetAgentAt of each of list, in one transaction: all are changed, or
// on an error none is.
func (q *Queue) SetAgents(list []AgentData) error {
	now := q.now()
	err := q.tx(func(tx *sql.Tx) error {
		for _, a := range list {
			if _, err := q.changeAgentTx(tx, a.ID, a.Change, now, setData(a.ID, a.Data)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	q.tell()
	return nil
}

// setData is the write of agent id's data, for changeAgent.
func setData(id string, data json.RawMessage) func(*sql.Tx, time.Time) error {
	return func(tx *sql.Tx, now time.Time) error {
		return oneRow(tx.Exec(`UPDATE agents SET data = ?, updated = ? WHERE id = ? AND state = ?`, string(data), nanos(now), id, agentrow.Saved))
	}
}

// RemoveAgent removes agent id and ends its key, and with it every key made
// below it (live.go), in one transaction. Its data stays in its row.
func (q *Queue) RemoveAgent(id string, c agentrow.Change) error {
	_, err := q.changeAgent(id, c, func(tx *sql.Tx, now time.Time) error {
		if err := oneRow(tx.Exec(`UPDATE agents SET state = ?, updated = ? WHERE id = ? AND state = ?`, agentrow.Removed, nanos(now), id, agentrow.Saved)); err != nil {
			return err
		}
		var key string
		if err := tx.QueryRow(`SELECT key FROM agents WHERE id = ?`, id).Scan(&key); err != nil {
			return fmt.Errorf("queue: read agent: %w", err)
		}
		// A key revoked before its agent was removed has ended already.
		if _, err := q.revokeTx(tx, DefaultTeam, key, c.By); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	})
	return err
}

// askerOf is the By a change of agentrow or integrationrow is asked by, nil for none.
// Those packages know no type of the queue's, so another Asker is a fault of the code.
func askerOf(a interface{ Asks() }) (*By, error) {
	by, ok := a.(*By)
	if a != nil && !ok {
		return nil, errNoCause
	}
	return by, nil
}

// changeAgent is one change c of saved agent id, whose key the caller's must be or be
// above (ErrNotAbove): the end of an agent is the end of its key. It answers the
// version it made. An agent no longer at the version c names is left as it is
// (agentrow.ErrChanged): the compare and the write are one transaction, which
// holds the write lock from its start, so no other write comes in between.
func (q *Queue) changeAgent(id string, c agentrow.Change, f func(*sql.Tx, time.Time) error) (version int64, err error) {
	now := q.now()
	err = q.tx(func(tx *sql.Tx) error {
		version, err = q.changeAgentTx(tx, id, c, now, f)
		return err
	})
	if err != nil {
		return 0, err
	}
	q.tell()
	return version, nil
}

func (q *Queue) changeAgentTx(tx *sql.Tx, id string, c agentrow.Change, now time.Time, f func(*sql.Tx, time.Time) error) (version int64, err error) {
	by, err := askerOf(c.Asker)
	if err != nil {
		return 0, err
	}
	if err := q.askerLive(tx, DefaultTeam, by); err != nil {
		return 0, err
	}
	var key string
	var at int64
	if err := tx.QueryRow(`SELECT key, version FROM agents WHERE id = ? AND state = ?`, id, agentrow.Saved).Scan(&key, &at); errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	} else if err != nil {
		return 0, fmt.Errorf("queue: read agent: %w", err)
	}
	if err := rules(tx, DefaultTeam, by, []string{key}); err != nil {
		return 0, err
	}
	if c.If != agentrow.Any && c.If != agentrow.VersionOf(at) {
		return 0, agentrow.ErrChanged
	}
	if err := f(tx, now); err != nil {
		return 0, err
	}
	return agentChangedTx(tx, id, c, now)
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

// agentChangedTx notes change c of agent id for the record, in the change's own
// transaction, so neither is kept without the other, and answers the agent's new
// version: one more than its row's. The count is the agent's own, never the seq
// of agent_changes, which would tell who reads it of changes to agents they may
// not see. No version comes back: a removed agent's row stays, so its id is never
// made again.
func agentChangedTx(tx *sql.Tx, id string, c agentrow.Change, now time.Time) (version int64, err error) {
	keys, err := json.Marshal(c.Keys)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO agent_changes(id, time, keys, actor, package, due) VALUES (?, ?, ?, ?, ?, `+nextDue+`)`,
		NewID("evt_"), nanos(now), string(keys), string(c.By), string(c.Package)); err != nil {
		return 0, fmt.Errorf("queue: write agent change: %w", err)
	}
	if err := tx.QueryRow(`UPDATE agents SET version = version + 1 WHERE id = ? RETURNING version`, id).Scan(&version); err != nil {
		return 0, fmt.Errorf("queue: write agent: %w", err)
	}
	return version, nil
}

// valuelessKeyTx inserts a key with no hash: an agent's, or a root nobody
// holds (newRootTx). Its key.created is due with it.
func valuelessKeyTx(tx *sql.Tx, name, agent, maker string, spec policy.Spec, by json.RawMessage, now time.Time) (string, error) {
	key, err := newKeyID()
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

// keyOfAgent is the key the agent of a turn of spec acts with. ErrNoAgentKey
// when no row holds the agent: such a turn is never made.
func keyOfAgent(db rowReader, spec Spec) (string, error) {
	var key string
	err := db.QueryRow(`SELECT key FROM agents WHERE id = ?`, string(spec.AgentID)).Scan(&key)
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

// actingKey is the key that makes what caller ref makes: a turn's agent's key,
// an API key itself, and the root for the person with none.
func actingKey(db rowReader, team, ref string) (string, error) {
	switch {
	case ref == "":
		return rootOf(db, team)
	case !isKey(ref):
		return keyOfTurn(db, team, ref)
	}
	return ref, nil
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
