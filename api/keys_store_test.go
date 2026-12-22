package api

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/queue"
)

// memKeys is a KeyStore in memory, for an API a test builds with no queue.
type memKeys struct {
	mu   sync.Mutex
	n    int
	keys map[string]*memKey // by id
}

type memKey struct {
	k       queue.Key
	hash    string
	revoked bool
}

// keysIn is q as the key store, with one key, named test, that is key: an
// API built on a real queue keeps its keys there, as control does, so the
// walk of a job's maker chain (queue.Live) finds them.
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

func (m *memKeys) CreateKey(_, name string, _ bool, mode, maker, hash string, now time.Time) (queue.Key, *queue.KeyRevoke, error) {
	if !queue.ValidKeyName(name) {
		return queue.Key{}, nil, queue.ErrKeyName
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live(maker) != nil {
		return queue.Key{}, nil, queue.ErrMakerRevoked
	}
	m.n++
	k := queue.Key{ID: fmt.Sprintf("key_%016x", m.n), Name: name, Created: now.UTC(), Policy: mode, MadeBy: maker}
	m.keys[k.ID] = &memKey{k: k, hash: hash}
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

// Live is queue.Live over memKeys' keys. It keeps no jobs, so a turn is the
// top of its chain, as a turn no job holds is in the queue's walk.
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

func (m *memKeys) RevokeKey(_, id string, _ time.Time) (queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[id]
	if !ok || k.revoked {
		return queue.Key{}, queue.ErrNotFound
	}
	k.revoked = true
	return k.k, nil
}

// RevokeKeyTree revokes id; the keys below it stop working through live,
// and are named in Below. memKeys keeps no jobs, so it stops none.
func (m *memKeys) RevokeKeyTree(team, id string, now time.Time) (queue.KeyRevoke, error) {
	return m.RevokeKeyTreeBy(team, id, "", now)
}

func (m *memKeys) RevokeKeyTreeBy(_, id, by string, _ time.Time) (queue.KeyRevoke, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.live(by); err != nil {
		return queue.KeyRevoke{}, err
	}
	k, ok := m.keys[id]
	if !ok || k.revoked {
		return queue.KeyRevoke{}, queue.ErrNotFound
	}
	out := queue.KeyRevoke{Key: k.k}
	for below := []string{id}; len(below) > 0; {
		var next []string
		for _, o := range m.keys {
			for _, b := range below {
				if o.k.MadeBy == b && !o.revoked {
					out.Below = append(out.Below, o.k)
					next = append(next, o.k.ID)
				}
			}
		}
		below = next
	}
	k.revoked = true
	return out, nil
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
