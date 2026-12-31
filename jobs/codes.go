package jobs

import (
	"crypto/sha256"
	"sync"
	"time"

	"github.com/staysup/agentbus/queue"
)

// CodeTTL is how long a one-time code works.
const CodeTTL = 10 * time.Minute

// MaxCodes bounds the codes one list holds at once; the oldest goes first.
const MaxCodes = 32

// Codes are the one-time codes of one use that wait to be used, by their
// SHA-256: the cockpit's sign-in codes (api/signin.go), or the codes a machine
// joins with (login.go). Each use has a list of its own, so a code of one is no
// code of the other, and many of one push out none of the other. They are kept
// in memory only: a restart of control ends them. The zero value is ready.
type Codes struct {
	mu    sync.Mutex
	codes map[[32]byte]Code
}

// Code is what a code stands for.
type Code struct {
	// By made it; nil is the person with no key.
	By *queue.By
	// Machine is the one machine a join code lets in; "" is any new one.
	Machine string
	exp     time.Time
}

// Keep keeps code from now for CodeTTL. Only its hash is kept.
func (c *Codes) Keep(code string, what Code, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.codes == nil {
		c.codes = map[[32]byte]Code{}
	}
	var oldest [32]byte
	var oldestAt time.Time
	for k, w := range c.codes {
		if !now.Before(w.exp) {
			delete(c.codes, k)
			continue
		}
		if oldestAt.IsZero() || w.exp.Before(oldestAt) {
			oldest, oldestAt = k, w.exp
		}
	}
	if len(c.codes) >= MaxCodes {
		delete(c.codes, oldest)
	}
	what.exp = now.Add(CodeTTL)
	c.codes[sha256.Sum256([]byte(code))] = what
}

// Take uses code up: what it stands for, and true once, while it has not
// expired.
func (c *Codes) Take(code string, now time.Time) (Code, bool) {
	sum := sha256.Sum256([]byte(code))
	c.mu.Lock()
	defer c.mu.Unlock()
	what, ok := c.codes[sum]
	if !ok {
		return Code{}, false
	}
	delete(c.codes, sum)
	return what, now.Before(what.exp)
}

// Len is how many codes wait, expired ones not yet dropped included.
func (c *Codes) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.codes)
}
