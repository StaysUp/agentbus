package redact

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"sort"
)

// A matcher finds exact values in a text in one pass, whatever their number
// and lengths, with Rabin-Karp hashing: modulo the prime 2^61-1 with a base
// drawn at random once per process, so no text can be made to collide on
// purpose. A rolling hash runs over each window of MinKnown bytes, the
// shortest value's length; each value is filed under the hash of its first
// MinKnown bytes. Where a window's hash matches, each value filed there is
// checked by its whole hash, read in constant time from the text's prefix
// hashes, and its bytes are compared only when that hash matches too. So a
// text costs its length times the number of values that share a first
// MinKnown bytes, which credentials, random past a short prefix, do not.
// strings.Replacer, which it replaces, compared a long value at every place
// a text nearly held it; a pass per value length cost the text times the
// number of lengths.
type matcher struct {
	byHead map[uint64][]cand // hash of a value's first MinKnown bytes
	// hashes are pinned SHA-256 sums (Set.PinHash): each run of exactly 64
	// hex digits whose sum is one is found too (findHashed).
	hashes map[[32]byte]bool
}

// isHex says c is a hex digit.
func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// findHashed calls add with the place of each run of exactly 64 hex digits
// in s, bounded by no other hex digit, whose SHA-256 sum is pinned.
func (m *matcher) findHashed(s string, add func(i, j int)) {
	if len(m.hashes) == 0 {
		return
	}
	for i := 0; i < len(s); {
		if !isHex(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isHex(s[j]) {
			j++
		}
		if j-i == 2*sha256.Size && m.hashes[sha256.Sum256([]byte(s[i:j]))] {
			add(i, j)
		}
		i = j
	}
}

// cand is a value and its whole hash.
type cand struct {
	v string
	h uint64
}

const mersenne61 = 1<<61 - 1

// hashBase is the rolling hash's base, drawn once per process.
var hashBase = func() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.LittleEndian.Uint64(b[:])%(mersenne61-256) + 256
}()

// basePow[n] is hashBase^n, for n up to MaxKnownLen.
var basePow = func() []uint64 {
	p := make([]uint64, MaxKnownLen+1)
	p[0] = 1
	for i := 1; i < len(p); i++ {
		p[i] = mulmod(p[i-1], hashBase)
	}
	return p
}()

func mulmod(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	// (hi*2^64 + lo) mod 2^61-1
	r := (hi<<3 | lo>>61) + (lo & mersenne61)
	for r >= mersenne61 {
		r -= mersenne61
	}
	return r
}

func addmod(a, b uint64) uint64 {
	r := a + b
	if r >= mersenne61 {
		r -= mersenne61
	}
	return r
}

func hashOf(s string) uint64 {
	var h uint64
	for i := 0; i < len(s); i++ {
		h = addmod(mulmod(h, hashBase), uint64(s[i]))
	}
	return h
}

func newMatcher(vals []string) *matcher {
	m := &matcher{byHead: map[uint64][]cand{}}
	for _, v := range vals {
		h := hashOf(v[:MinKnown])
		m.byHead[h] = append(m.byHead[h], cand{v, hashOf(v)})
	}
	for _, cs := range m.byHead {
		sort.Slice(cs, func(i, j int) bool { return len(cs[i].v) > len(cs[j].v) })
	}
	return m
}

// Replace is s with every value replaced by Marker.
func (m *matcher) Replace(s string) string {
	var sp spans
	m.find(s, sp.add)
	return sp.apply(s)
}

// find calls add with the place of the longest value that starts at each
// place of s, left to right. Every place is tried, so a value that starts
// inside another is found too; the caller merges overlapping places.
func (m *matcher) find(s string, add func(i, j int)) {
	// Every reading of s (readings): an AgentBus key right after a line
	// break a tool's output wrote as an escape is found here too, so in a
	// kept body and an event, not only in error text (String). A pinned
	// sum's key is too: the hex digits of \u000a or %20 right before it
	// make its run longer than 64.
	texts, n := readings(s)
	for _, text := range texts[:n] {
		for _, loc := range ownShape.FindAllStringIndex(text, -1) {
			add(keyStart(text, loc[0]), loc[1])
		}
		m.findHashed(text, add)
	}
	if len(s) < MinKnown || len(m.byHead) == 0 {
		return
	}
	var prefix []uint64 // prefix[k] is the hash of s[:k], made at the first match of a head
	i := 0
	h := hashOf(s[:MinKnown])
	for {
		if cs, ok := m.byHead[h]; ok {
			if prefix == nil {
				prefix = make([]uint64, len(s)+1)
				for k := 0; k < len(s); k++ {
					prefix[k+1] = addmod(mulmod(prefix[k], hashBase), uint64(s[k]))
				}
			}
			if n := longestAt(cs, s, i, prefix); n > 0 {
				// Every place is still tried: another value may start
				// inside this one (overlapping parts are merged by spans).
				add(i, i+n)
			}
		}
		if i+MinKnown >= len(s) {
			return
		}
		// Drop s[i], add s[i+MinKnown].
		h = addmod(mulmod(addmod(h, mersenne61-mulmod(uint64(s[i]), basePow[MinKnown-1])), hashBase), uint64(s[i+MinKnown]))
		i++
	}
}

// longestAt is the length of the longest of cs that s holds at i, or 0.
func longestAt(cs []cand, s string, i int, prefix []uint64) int {
	for _, c := range cs {
		j := i + len(c.v)
		if j > len(s) {
			continue
		}
		// The hash of s[i:j], from the prefix hashes.
		sub := addmod(prefix[j], mersenne61-mulmod(prefix[i], basePow[len(c.v)]))
		if sub == c.h && s[i:j] == c.v {
			return len(c.v)
		}
	}
	return 0
}
