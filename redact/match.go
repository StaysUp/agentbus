package redact

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"slices"
	"strings"
	"unicode"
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
	// short are the values under MinKnown bytes (RememberCredential), found
	// only as whole words (findShort); shortLens their lengths.
	short     map[string]bool
	shortLens []int
	// pairs are the values under MinCredential (RememberPair), by their
	// name in small letters, found only right after it (findPairs).
	pairs map[string][]pairVal
	// hashes are pinned SHA-256 sums (Set.PinHash): each run of exactly 64
	// hex digits whose sum is one is found too (findHashed).
	hashes map[[32]byte]bool
}

// isHex says c is a hex digit.
func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// findHashed calls add with the place of each run of exactly 64 hex digits
// in p, bounded by no other hex digit, whose SHA-256 sum is pinned. A seam
// bounds a run too, as a space would; inside one it is read as nothing.
func (m *matcher) findHashed(p seamText, add func(i, j int)) {
	if len(m.hashes) == 0 {
		return
	}
	s := p.s
	for i := 0; i < len(s); {
		if !isHex(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && isHex(s[j]) {
			j++
		}
		// The run is s[i:j]; with seams, each seam in it may start or end one.
		for a := i; a+2*sha256.Size <= j; a++ {
			if a > i && !p.seamAt(a) {
				continue
			}
			b := a + 2*sha256.Size
			if (b == j || p.seamAt(b)) && m.hashes[sha256.Sum256([]byte(s[a:b]))] {
				add(a, b)
			}
			if p.seam == nil {
				break
			}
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
		if name, sep, pv, ok := splitPairKey(v); ok {
			if m.pairs == nil {
				m.pairs = map[string][]pairVal{}
			}
			m.pairs[name] = append(m.pairs[name], pairVal{sep, pv})
			continue
		}
		if len(v) < MinKnown {
			if m.short == nil {
				m.short = map[string]bool{}
			}
			if !slices.Contains(m.shortLens, len(v)) {
				m.shortLens = append(m.shortLens, len(v))
			}
			m.short[v] = true
			continue
		}
		h := hashOf(v[:MinKnown])
		m.byHead[h] = append(m.byHead[h], cand{v, hashOf(v)})
	}
	return m
}

// wordByte says c is an ASCII letter or digit: what a short value may not
// touch on a side where it has one itself.
func wordByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// findShort calls add with the place of each short value in p that stands as
// a whole word: at each end, the value's own byte or the text's next byte is
// no letter or digit, or a seam stands there (wordBreak). So the cookie
// "48213977" is found in "sid=48213977;" and not in "748213977", and a short
// value costs a text only the places it fully spells. Only places a word can
// start at are tried, each with the few lengths the set holds.
func (m *matcher) findShort(p seamText, add func(i, j int)) {
	if len(m.short) == 0 {
		return
	}
	s := p.s
	for i := 0; i < len(s); i++ {
		if !p.wordBreak(i) {
			continue
		}
		for _, n := range m.shortLens {
			j := i + n
			if j > len(s) || !p.wordBreak(j) {
				continue
			}
			if m.short[s[i:j]] {
				add(i, j)
			}
		}
	}
}

// pairVal is a value under MinCredential and the separator it was sent
// after its name with.
type pairVal struct {
	sep byte
	v   string
}

// nameByte says c may be part of a header, cookie or parameter name: a name
// that follows one is a longer name, not this one.
func nameByte(c byte) bool { return wordByte(c) || c == '-' || c == '_' }

// findPairs calls add with the place of each pair's value in p that stands
// right after its name, in the shape it was sent in (RememberPair): the name,
// in any case, not inside a longer name; an optional quote; blanks; the
// pair's separator; blanks; an optional quote; for ':' an optional scheme
// word and white space (schemeSkip, the rule the value was learned by);
// then the value as a whole word. Only the value is hidden. A seam is read
// as nothing, or as the white space a scheme word ends at or the border a
// name and a value need.
// The cost is a search for each name the set holds.
func (m *matcher) findPairs(p seamText, add func(i, j int)) {
	if len(m.pairs) == 0 {
		return
	}
	s := p.s
	low := asciiLower(s)
	for name, pvs := range m.pairs {
		for off := 0; off < len(low); {
			k := strings.Index(low[off:], name)
			if k < 0 {
				break
			}
			i := off + k
			off = i + 1
			if i > 0 && nameByte(s[i-1]) && !p.seamAt(i) {
				continue
			}
			for _, pv := range pvs {
				pairValueAt(p, i+len(name), pv, add)
			}
		}
	}
}

// pairValueAt calls add with the place of pv's value in p after its name,
// which ends at k, in the shape findPairs reads.
func pairValueAt(p seamText, k int, pv pairVal, add func(i, j int)) {
	s := p.s
	k = skipBlank(s, skipQuote(s, k))
	if k >= len(s) || s[k] != pv.sep {
		return
	}
	k = skipQuote(s, skipBlank(s, k+1))
	if j, ok := wordAt(p, k, pv.v); ok {
		add(k, j)
		return
	}
	if pv.sep != ':' {
		return
	}
	// The scheme word, by the rule the value was learned by (schemeSkip): it
	// ends at white space, or at a seam read as a space.
	e := k + strings.IndexFunc(s[k:], unicode.IsSpace)
	if e < k {
		e = len(s)
	}
	if c := strings.IndexAny(s[k:e], "=:"); c >= 0 {
		e = k + c // a scheme word holds neither; one that ends at a seam before it may
	} else if e < len(s) {
		if j := e + schemeSkip(s[e-1:]) - 1; j >= e {
			if end, ok := wordAt(p, j, pv.v); ok {
				add(j, end)
			}
		}
	}
	for b := k + 1; b <= e && p.seam != nil; b++ {
		if !p.seamAt(b) {
			continue
		}
		j := b + len(s[b:]) - len(strings.TrimLeftFunc(s[b:], unicode.IsSpace))
		if end, ok := wordAt(p, j, pv.v); ok {
			add(j, end)
		}
	}
}

// wordAt says p holds v at i as a whole word at its end (findShort's rule),
// and where it ends.
func wordAt(p seamText, i int, v string) (int, bool) {
	s := p.s
	j := i + len(v)
	if j > len(s) || s[i:j] != v || !p.wordBreak(j) {
		return 0, false
	}
	return j, true
}

func skipBlank(s string, k int) int {
	for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
		k++
	}
	return k
}

func skipQuote(s string, k int) int {
	if k < len(s) && (s[k] == '"' || s[k] == '\'') {
		k++
	}
	return k
}

// Replace is s with every value replaced by Marker.
func (m *matcher) Replace(s string) string {
	var sp spans
	m.find(s, false, sp.add)
	return sp.apply(s, nil)
}

// find calls add with the place of each value in s, however JSON spells it
// (nested). No value the matcher holds has white space in it, but a pair's is
// known by the name some way before it. isMarked says s marks its seams
// (seams.go).
func (m *matcher) find(s string, isMarked bool, add func(i, j int)) {
	nested(s, false, func(text string, add func(i, j int)) { m.look(text, isMarked, add) }, add)
	if len(m.pairs) > 0 {
		nested(s, true, func(text string, add func(i, j int)) { m.lookPairs(text, isMarked, add) }, add)
	}
}

// lookPairs is findPairs on every reading of s (look).
func (m *matcher) lookPairs(s string, isMarked bool, add func(i, j int)) {
	texts, n := readings(s)
	for _, text := range texts[:n] {
		p := seamTextOf(text, isMarked)
		m.findPairs(p, p.adder(add))
	}
}

// seamTextOf is text as plain text: with its marks left out when isMarked, else
// as it is.
func seamTextOf(text string, isMarked bool) seamText {
	if !isMarked {
		return seamText{s: text}
	}
	return unmark(text)
}

// look calls add with the place of each value but the pairs' that starts at each place of s,
// left to right, and not only the longest: one that JSON's own quote cuts is
// left out later (placed), and a shorter one in it still counts. Every place is tried, so a value that starts
// inside another is found too; the caller merges overlapping places. A seam
// inside a value is read as nothing.
func (m *matcher) look(s string, isMarked bool, add func(i, j int)) {
	// Every reading of s (readings): an AgentBus key right after a line
	// break a tool's output wrote as an escape is found here too, so in a
	// kept body and an event, not only in error text (String). A pinned
	// sum's key is too: the hex digits of \u000a or %20 right before it
	// make its run longer than 64.
	texts, n := readings(s)
	own := seamOf(ownShape, isMarked)
	for _, text := range texts[:n] {
		p := seamTextOf(text, isMarked)
		if mayHoldOwn(p.s) {
			for _, loc := range own.FindAllStringIndex(text, -1) {
				add(keyStart(text, loc[0]), loc[1])
			}
		}
		padd := p.adder(add)
		m.findHashed(p, padd)
		// A short value (and a pair: lookPairs) right after an escaped line
		// break or tab is found too: the escape's letter would read as a word
		// byte. A reading is as long as s, so a place in it is the same in s.
		m.findShort(p, padd)
	}
	p := seamTextOf(s, isMarked)
	s, add = p.s, p.adder(add)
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
			// Every place is still tried: another value may start
			// inside this one (overlapping parts are merged by spans).
			allAt(cs, s, i, prefix, add)
		}
		if i+MinKnown >= len(s) {
			return
		}
		// Drop s[i], add s[i+MinKnown].
		h = addmod(mulmod(addmod(h, mersenne61-mulmod(uint64(s[i]), basePow[MinKnown-1])), hashBase), uint64(s[i+MinKnown]))
		i++
	}
}

// allAt calls add with the place of each of cs that s holds at i.
func allAt(cs []cand, s string, i int, prefix []uint64, add func(i, j int)) {
	for _, c := range cs {
		j := i + len(c.v)
		if j > len(s) {
			continue
		}
		// The hash of s[i:j], from the prefix hashes.
		sub := addmod(prefix[j], mersenne61-mulmod(prefix[i], basePow[len(c.v)]))
		if sub == c.h && s[i:j] == c.v {
			add(i, j)
		}
	}
}
