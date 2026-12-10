package redact

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// Bounds of a Set.
const (
	// MinKnown is the shortest value remembered. Credentials are longer; a
	// shorter value would hide ordinary words.
	MinKnown = 16
	// MaxKnownLen is the longest value remembered. A longer one is no
	// credential AgentBus hands out or sees in a header.
	MaxKnownLen = 8 << 10
	// MaxKnownBytes bounds all the values a Set remembers, pinned ones
	// included. Past it the values remembered first, not pinned, are
	// forgotten first.
	MaxKnownBytes = 1 << 20
)

// Known is this process's set: every credential it handled. A gateway
// remembers each credential header and key parameter it gets or sends, as
// the call comes in and before anything of the call is written; the run
// engine each token and key it hands a turn or a command, before the child
// starts; the service its own tokens, pinned. What the process writes or
// sends (its record, kept bodies, run logs, what a runner sends control) has
// them hidden. It lives in memory only and is never written, logged or sent,
// so each process knows only the credentials it handled itself.
var Known = &Set{}

// A Set is credentials known by their exact value. Safe for concurrent use.
// It has no method that returns a value.
type Set struct {
	mu     sync.Mutex
	vals   map[string]bool // value -> pinned
	order  []string        // not pinned, oldest first
	bytes  int
	gen    int // moves on every change
	built  int // the gen r was built at
	r      *matcher
	hasAny bool
	// hashes are SHA-256 sums of credentials whose value the process no
	// longer holds (PinHash): a value of 64 hex digits whose sum is here is
	// hidden too.
	hashes map[[32]byte]bool
}

// plainWords is a value of small letters, digits-free, and the punctuation of
// names and paths: an event kind, a MIME type, a word. Never a credential
// AgentBus hands out, so never remembered: it would hide ordinary text.
var plainWords = regexp.MustCompile(`^[a-z._:/-]+$`)

// rememberable says v may be remembered: MinKnown to MaxKnownLen bytes, with
// no white space, not plain words and not only digits.
func rememberable(v string) bool {
	if len(v) < MinKnown || len(v) > MaxKnownLen || strings.ContainsFunc(v, unicode.IsSpace) {
		return false
	}
	if plainWords.MatchString(v) || strings.Trim(v, "0123456789") == "" {
		return false
	}
	return true
}

// Remember adds each of vals: an exact credential. One that is not
// rememberable is ignored.
func (s *Set) Remember(vals ...string) { s.add(false, vals) }

// Pin is Remember of values never forgotten: the service's own tokens.
func (s *Set) Pin(vals ...string) { s.add(true, vals) }

func (s *Set) add(pin bool, vals []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if !rememberable(v) {
			continue
		}
		if was, ok := s.vals[v]; ok {
			if pin && !was {
				s.vals[v] = true
				s.unorder(v)
				s.gen++
			}
			continue
		}
		if s.vals == nil {
			s.vals = map[string]bool{}
		}
		s.vals[v] = pin
		s.bytes += len(v)
		if !pin {
			s.order = append(s.order, v)
		}
		for s.bytes > MaxKnownBytes && len(s.order) > 0 {
			old := s.order[0]
			s.order = s.order[1:]
			delete(s.vals, old)
			s.bytes -= len(old)
		}
		s.gen++
	}
	s.hasAny = len(s.vals) > 0 || len(s.hashes) > 0
}

func (s *Set) unorder(v string) {
	for i, o := range s.order {
		if o == v {
			s.order = append(s.order[:i], s.order[i+1:]...)
			return
		}
	}
}

// PinHash pins a credential known only by its SHA-256 sum, in hex: a value
// of 64 hex digits, a word on its own in the text, whose sum this is, is
// hidden. Control keeps API keys as their sums; a key made before 0.6.15
// has no prefix the shapes know it by (redact.go). Never forgotten. A sum
// that is not 64 hex digits is ignored.
func (s *Set) PinHash(sumHex string) {
	b, err := hex.DecodeString(strings.TrimSpace(sumHex))
	if err != nil || len(b) != sha256.Size {
		return
	}
	var h [32]byte
	copy(h[:], b)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hashes[h] {
		return
	}
	if s.hashes == nil {
		s.hashes = map[[32]byte]bool{}
	}
	s.hashes[h] = true
	s.gen++
	s.hasAny = true
}

// RememberHeader adds the credential a header value carries: the value, or
// after a scheme word (Bearer, Basic) the value after it.
func (s *Set) RememberHeader(v string) {
	v = strings.TrimSpace(v)
	if i := strings.IndexFunc(v, unicode.IsSpace); i > 0 && !strings.ContainsAny(v[:i], "=:") {
		v = strings.TrimSpace(v[i:])
	}
	s.Remember(v)
}

// Knows says v itself is a value of the set, remembered or pinned: not
// whether Hide would hide it, which AgentBus's own shape does for any value
// of that look. Tests use it to see what a process learned.
func (s *Set) Knows(v string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.vals[strings.TrimSpace(v)]
	return ok
}

// Bytes is how many bytes of values the set holds.
func (s *Set) Bytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bytes
}

// replacer is the set's matcher (match.go). It is built outside the lock: a
// slow build never holds up a Remember.
func (s *Set) replacer() *matcher {
	s.mu.Lock()
	if !s.hasAny {
		s.mu.Unlock()
		// No value yet: AgentBus's own shape is still hidden (ownShape).
		return shapeOnly
	}
	if s.r != nil && s.built == s.gen {
		r := s.r
		s.mu.Unlock()
		return r
	}
	gen := s.gen
	vals := make([]string, 0, len(s.vals))
	for v := range s.vals {
		vals = append(vals, v)
	}
	var hashes map[[32]byte]bool
	if len(s.hashes) > 0 {
		hashes = make(map[[32]byte]bool, len(s.hashes))
		for h := range s.hashes {
			hashes[h] = true
		}
	}
	s.mu.Unlock()
	r := newMatcher(vals)
	r.hashes = hashes
	s.mu.Lock()
	if s.gen == gen {
		s.r, s.built = r, gen
	}
	s.mu.Unlock()
	return r
}

// shapeOnly is the matcher of a set with no value: it finds ownShape.
var shapeOnly = &matcher{}

// find calls add with the place of each of the set's values in str.
func (s *Set) find(str string, add func(i, j int)) {
	if r := s.replacer(); r != nil {
		r.find(str, add)
	}
}

// Hide is str with every value of the set replaced by Marker.
func (s *Set) Hide(str string) string {
	r := s.replacer()
	if r == nil || str == "" {
		return str
	}
	return r.Replace(str)
}

// HideJSON is b, JSON, with every value of the set replaced by Marker in the
// strings rule matches, each decoded first, so an escaped value is found too
// (\u0046 for F). Only a string that held a value is encoded again; every
// other byte stays as it was, and the result is valid JSON when b is.
// changed says whether any value was hidden.
func (s *Set) HideJSON(b []byte, rule *JSONRule) (out []byte, changed bool) {
	r := s.replacer()
	if r == nil || len(b) == 0 {
		return b, false
	}
	out = walkStrings(b, rule, func(str string) string {
		h := r.Replace(str)
		if h != str {
			changed = true
		}
		return h
	})
	if !changed {
		return b, false
	}
	return out, true
}
