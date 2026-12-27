package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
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
func keysIn(q *queue.Queue, key string) queueKeys {
	k, _, err := q.CreateKey(queue.DefaultTeam, "test", false, policy.Root(), "", HashOf(key), time.Now())
	if err != nil {
		panic(err)
	}
	return queueKeys{q, k.ID}
}

// queueKeys is a queue as the key store. A turn that a test's fake token names
// (fakeTurns) and no job holds has no agent, so its chain is the test key's.
type queueKeys struct {
	*queue.Queue
	first string
}

func (k queueKeys) Chain(team, ref string) ([]policy.Link, error) {
	chain, err := k.Queue.Chain(team, ref)
	if err != nil || len(chain) > 0 || ref == "" {
		return chain, err
	}
	chain, err = k.Queue.Chain(team, k.first)
	return copyLines(ref, chain), err
}

// keysOf is a key store whose one key, named test, is key.
func keysOf(key string) *memKeys {
	m := &memKeys{keys: map[string]*memKey{}}
	if _, _, err := m.CreateKey(queue.DefaultTeam, "test", false, policy.Root(), "", HashOf(key), time.Now()); err != nil {
		panic(err)
	}
	return m
}

func (m *memKeys) CreateKey(team, name string, signIn bool, spec policy.Spec, maker, hash string, now time.Time) (queue.Key, *queue.Key, error) {
	return m.CreateKeyBy(team, name, signIn, spec, maker, hash, nil, now)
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

func (m *memKeys) CreateKeyBy(_, name string, signIn bool, spec policy.Spec, maker, hash string, actor json.RawMessage, now time.Time) (queue.Key, *queue.Key, error) {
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
	by, root := maker, ""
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
			m.keys[id] = &memKey{k: queue.Key{ID: id, Name: "agent of " + maker, Created: now.UTC(), Policy: &policy.Spec{}, Version: 1, MadeBy: root, Agent: ids.AgentID("agent_of_" + maker)}}
		}
		maker = id
	case k.signIn && k.k.MadeBy != "":
		maker = k.k.MadeBy
	}
	if signIn {
		spec = policy.Spec{}
	}
	if gap := policy.Covered(m.chain(maker), spec); gap != nil {
		return queue.Key{}, nil, gap
	}
	m.n++
	k := queue.Key{ID: fmt.Sprintf("key_%016x", m.n), Name: name, Created: now.UTC(), Policy: &spec, Version: 1, MadeBy: maker, SignIn: signIn}
	if by != "" && !strings.HasPrefix(by, "key_") {
		k.ByTurn = by
	}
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
			return m.full(k), nil
		}
	}
	return queue.Key{}, queue.ErrNotFound
}

// chain is key ref's policy chain, the root first; m.mu is held.
func (m *memKeys) chain(ref string) []policy.Link {
	var up []policy.Link
	for k := m.keys[ref]; k != nil; k = m.keys[k.k.MadeBy] {
		up = append([]policy.Link{{Key: k.k.ID, Spec: k.k.Policy}}, up...)
	}
	return up
}

// firstMem is the store's first key, the test key: the root.
const firstMem = "key_0000000000000001"

// Chain is queue.Chain over memKeys' keys. A turn has no job here, so it acts
// with the test key.
func (m *memKeys) Chain(_, ref string) ([]policy.Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ref == "" {
		return nil, nil // no turn, no key
	}
	turn := ref
	if !strings.HasPrefix(ref, "key_") {
		ref = firstMem
	}
	if err := m.live(ref); err != nil {
		return nil, err
	}
	return copyLines(turn, m.chain(ref)), nil
}

// copyLines is chain, and for turn t_copy the key of an agent that works in a
// copy at its end, as a create makes one (policy.CopyLines). Every other turn a
// test names acts with the test key itself.
func copyLines(turn string, chain []policy.Link) []policy.Link {
	if turn != "t_copy" {
		return chain
	}
	return append(slices.Clone(chain), policy.Link{Key: "key_copy", Spec: &policy.Spec{Forbid: policy.CopyLines()}})
}

// full is k with its chain and the key it acts with; m.mu is held.
func (m *memKeys) full(k *memKey) queue.Key {
	out := k.k
	out.Chain, out.Acts = m.chain(out.ID), out.ID
	if k.signIn && out.MadeBy != "" {
		out.Acts = out.MadeBy
	}
	return out
}

func (m *memKeys) KeyName(_, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k := m.keys[id]; k != nil {
		return k.k.Name, nil
	}
	return "", queue.ErrNotFound
}

func (m *memKeys) Key(_, id string) (queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.keys[id]
	if k == nil || m.live(id) != nil {
		return queue.Key{}, queue.ErrNotFound
	}
	return m.full(k), nil
}

// UpdateKey, MadeBelow and OpenWork need the queue's rows: a test of them runs
// on one (newJobsEnv).
func (m *memKeys) UpdateKey(string, string, string, int, policy.Spec, json.RawMessage, time.Time) (queue.Key, error) {
	return queue.Key{}, errors.New("memKeys changes no key: use newJobsEnv")
}

func (m *memKeys) MadeBelow(string, string) ([]queue.Key, []queue.On, error) {
	return nil, nil, errors.New("memKeys lists nothing a key made: use newJobsEnv")
}

func (m *memKeys) OpenWork(string, string) ([]queue.Job, []queue.On, bool, error) {
	return nil, nil, false, errors.New("memKeys keeps no jobs: use newJobsEnv")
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
