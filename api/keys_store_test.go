package api

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// memKeys is a KeyStore in memory, for an API a test builds with no queue.
type memKeys struct {
	mu   sync.Mutex
	n    int
	keys map[string]*memKey // by id
	due  []queue.Due        // what the record is owed
}

type memKey struct {
	k       queue.Key
	hash    string
	signIn  bool
	revoked bool
}

// keysIn is q as the key store, with one key, named test, that is key: an
// API built on a real queue keeps its keys there, as control does, so the
// walk up a job's keys (queue.Live) finds them.
func keysIn(q *queue.Queue, key string) *queue.Queue {
	if _, _, err := q.CreateKey(queue.DefaultTeam, "test", false, "direct", "", HashOf(key), time.Now()); err != nil {
		panic(err)
	}
	return q
}

// keysOf is a key store whose one key, named test, is key.
func keysOf(key string) *memKeys {
	m := &memKeys{keys: map[string]*memKey{}}
	if _, _, err := m.CreateKey(queue.DefaultTeam, "test", false, "direct", "", HashOf(key), time.Now()); err != nil {
		panic(err)
	}
	return m
}

func (m *memKeys) CreateKey(team, name string, signIn bool, mode, maker, hash string, now time.Time) (queue.Key, *queue.Key, error) {
	return m.CreateKeyBy(team, name, signIn, mode, maker, hash, nil, now)
}

// SettleDue gives each key's making and end to write, in order, as the queue
// does, but for the first key's making, which control records at its start.
func (m *memKeys) SettleDue(_ int, write func(queue.Due) error, _ func(queue.Due)) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for ; len(m.due) > 0; m.due = m.due[1:] {
		if err := write(m.due[0]); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (m *memKeys) CreateKeyBy(_, name string, signIn bool, mode, maker, hash string, actor json.RawMessage, now time.Time) (queue.Key, *queue.Key, error) {
	if !queue.ValidKeyName(name) {
		return queue.Key{}, nil, queue.ErrKeyName
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live(maker) != nil {
		return queue.Key{}, nil, queue.ErrMakerRevoked
	}
	// The acting key makes it, as in the queue: a sign-in's maker, the root for
	// the person with none, and for a turn its agent's key, made here the
	// first time the turn makes one.
	root := ""
	for id, k := range m.keys {
		if k.k.MadeBy == "" && !k.revoked {
			root = id
		}
	}
	switch k, ok := m.keys[maker]; {
	case maker == "":
		maker = root
	case !ok:
		id := "key_of_" + maker
		if m.keys[id] == nil {
			m.keys[id] = &memKey{k: queue.Key{ID: id, Name: "agent of " + maker, Created: now.UTC(), Policy: mode, MadeBy: root, Agent: ids.AgentID("agent_of_" + maker)}}
		}
		maker = id
	case k.signIn && k.k.MadeBy != "":
		maker = k.k.MadeBy
	}
	m.n++
	k := queue.Key{ID: fmt.Sprintf("key_%016x", m.n), Name: name, Created: now.UTC(), Policy: mode, MadeBy: maker}
	m.keys[k.ID] = &memKey{k: k, hash: hash, signIn: signIn}
	if m.n > 1 {
		m.due = append(m.due, queue.Due{What: queue.DueKeyMade, ID: k.ID, APIKey: k, Actor: actor, At: now.UnixNano()})
	}
	return k, nil, nil
}

func (m *memKeys) KeyByHash(hash string) (queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if k.hash == hash && !k.revoked && m.live(k.k.ID) == nil {
			return k.k, nil
		}
	}
	return queue.Key{}, queue.ErrNotFound
}

// Live is queue.Live over memKeys' keys.
func (m *memKeys) Live(_, ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live(ref)
}

func (m *memKeys) WithLive(_, ref string, fn func() error) error {
	if ref == "" {
		return fn()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.live(ref); err != nil {
		return err
	}
	return fn()
}

// live walks ref's made_by chain over the keys; m.mu is held.
func (m *memKeys) live(ref string) error {
	for seen := map[string]bool{}; strings.HasPrefix(ref, "key_") && !seen[ref]; {
		seen[ref] = true
		k, ok := m.keys[ref]
		if !ok || k.revoked {
			return queue.ErrTreeRevoked
		}
		ref = k.k.MadeBy
	}
	return nil
}

func (m *memKeys) Keys(string) ([]queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []queue.Key{}
	for _, k := range m.keys {
		if !k.revoked && m.live(k.k.ID) == nil {
			out = append(out, k.k)
		}
	}
	// Oldest first, as the queue lists them: ids are made in order.
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *memKeys) RevokeKey(team, id string, now time.Time) (queue.Key, error) {
	return m.RevokeKeyBy(team, id, "", nil, now)
}

func (m *memKeys) RevokeKeyBy(_, id, by string, actor json.RawMessage, now time.Time) (queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.live(by); err != nil {
		return queue.Key{}, err
	}
	k, ok := m.keys[id]
	if !ok || k.revoked {
		return queue.Key{}, queue.ErrNotFound
	}
	k.revoked = true
	m.due = append(m.due, queue.Due{What: queue.DueKeyRevoked, ID: id, APIKey: k.k, Actor: actor, At: now.UnixNano()})
	return k.k, nil
}

func (m *memKeys) KeyUsed(id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.keys[id]; ok {
		u := now.UTC().Truncate(time.Minute)
		k.k.LastUsed = &u
	}
	return nil
}
