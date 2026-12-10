package api

import (
	"fmt"
	"sort"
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

// keysOf is a key store whose one key, named test, is key.
func keysOf(key string) *memKeys {
	m := &memKeys{keys: map[string]*memKey{}}
	if _, _, err := m.CreateKey(queue.DefaultTeam, "test", false, "", HashOf(key), time.Now()); err != nil {
		panic(err)
	}
	return m
}

func (m *memKeys) CreateKey(_, name string, _ bool, maker, hash string, now time.Time) (queue.Key, *queue.Key, error) {
	if !queue.ValidKeyName(name) {
		return queue.Key{}, nil, queue.ErrKeyName
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if mk, ok := m.keys[maker]; maker != "" && (!ok || mk.revoked) {
		return queue.Key{}, nil, queue.ErrMakerRevoked
	}
	m.n++
	k := queue.Key{ID: fmt.Sprintf("key_%016x", m.n), Name: name, Created: now.UTC()}
	m.keys[k.ID] = &memKey{k: k, hash: hash}
	return k, nil, nil
}

func (m *memKeys) KeyByHash(hash string) (queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys {
		if k.hash == hash && !k.revoked {
			return k.k, nil
		}
	}
	return queue.Key{}, queue.ErrNotFound
}

func (m *memKeys) Keys(string) ([]queue.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []queue.Key{}
	for _, k := range m.keys {
		if !k.revoked {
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

func (m *memKeys) KeyUsed(id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.keys[id]; ok {
		u := now.UTC().Truncate(time.Minute)
		k.k.LastUsed = &u
	}
	return nil
}
