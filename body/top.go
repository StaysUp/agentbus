package body

// A request's top-level fields (Request.Top) can carry a large value a vendor
// resends whole on every call. Seen 2026-12-09 on control's store: one field
// of the top held a list resent whole on each call, its entries repeating
// about 35 times over 300 calls, so the top grew the store by about 0.45 GB a
// day. SplitTop keeps such values out of the call's row: each becomes a piece,
// kept once under its hash, as a request's other pieces are.
//
// The rule knows no field names. A value under TopInline bytes stays where it
// is. A larger object is split field by field, by the same rule. A larger
// array keeps each element under TopInline in place and makes each larger
// element one piece, but an element of TopWhole bytes or more that is an
// object or an array is split by the same rule. A larger string is one
// piece. A number, true, false and null stay in place.
//
// TopWhole is there for the shape seen: the growing list sat in an object
// that was the one element of an array, so that element changed on every
// call and, kept whole, was a new piece each time.
//
// What is left, the skeleton, is the top with a one-byte placeholder (0) where
// each piece was, so it is still JSON. A piece is named by the placeholder's
// byte offset in the skeleton. JoinTop puts the pieces back, byte for byte.

import (
	"encoding/json"
	"errors"
	"slices"
)

// TopInline is the size, in bytes, under which a value of the top stays in
// the skeleton. A piece costs its hash and offset in the call's row (about
// 34 bytes) and a row of the pieces table once; a value this small is not
// worth it.
const TopInline = 128

// TopWhole is the size, in bytes, from which an array's element that is an
// object or an array is split further rather than kept as one piece. Under
// it, an element such as one entry of a list is kept whole: it repeats
// whole from call to call.
const TopWhole = 4096

// Placeholder is the byte that stands for a piece in a skeleton.
const Placeholder = '0'

// TopPiece is one value taken out of the top: where its placeholder sits in
// the skeleton, and its bytes as the top carried them.
type TopPiece struct {
	At   int
	JSON []byte
}

// Hash is the piece's SHA-256, in hex, as Piece.Hash.
func (p TopPiece) Hash() string { return Piece{JSON: p.JSON}.Hash() }

// SplitTop splits top into its skeleton and its pieces, in order. top that is
// not one valid JSON object, or has no value large enough, comes back
// unchanged with no pieces.
func SplitTop(top []byte) (skeleton []byte, pieces []TopPiece) {
	i := skipSpace(top, 0)
	if i >= len(top) || top[i] != '{' || !json.Valid(top) {
		return top, nil
	}
	s := splitter{b: top}
	end := scanValue(top, i)
	s.container(i, end)
	if len(s.pieces) == 0 {
		return top, nil
	}
	s.out = append(s.out, top[s.cur:]...)
	return s.out, s.pieces
}

// CutFields takes the values of obj's own fields named names, those of min
// bytes or more, out of it: SplitTop's skeleton and pieces, by name and not by
// size alone. obj that is not one valid JSON object, or has none, comes back
// unchanged with no pieces. JoinTop puts them back.
func CutFields(obj []byte, min int, names ...string) (skeleton []byte, pieces []TopPiece) {
	i := skipSpace(obj, 0)
	if i >= len(obj) || obj[i] != '{' || !json.Valid(obj) {
		return obj, nil
	}
	s := splitter{b: obj}
	for k := skipSpace(obj, i+1); obj[k] == '"'; {
		e := scanValue(obj, k)
		name := string(obj[k+1 : e-1])
		v := skipSpace(obj, skipSpace(obj, e)+1)
		e = scanValue(obj, v)
		if e-v >= min && slices.Contains(names, name) {
			s.piece(v, e)
		}
		k = skipSpace(obj, e)
		if obj[k] == ',' {
			k = skipSpace(obj, k+1)
		}
	}
	if len(s.pieces) == 0 {
		return obj, nil
	}
	return append(s.out, obj[s.cur:]...), s.pieces
}

type splitter struct {
	b      []byte
	out    []byte
	cur    int // the first byte of b not yet in out
	pieces []TopPiece
}

// piece takes b[i:j] out as a piece.
func (s *splitter) piece(i, j int) {
	s.out = append(s.out, s.b[s.cur:i]...)
	s.pieces = append(s.pieces, TopPiece{At: len(s.out), JSON: s.b[i:j]})
	s.out = append(s.out, Placeholder)
	s.cur = j
}

// value applies the rule to an object's field value b[i:j].
func (s *splitter) value(i, j int) {
	if j-i < TopInline {
		return
	}
	switch s.b[i] {
	case '{', '[':
		s.container(i, j)
	case '"':
		s.piece(i, j)
	}
}

// element applies the rule to an array's element b[i:j].
func (s *splitter) element(i, j int) {
	switch {
	case j-i < TopInline:
	case j-i >= TopWhole && (s.b[i] == '{' || s.b[i] == '['):
		s.container(i, j)
	default:
		s.piece(i, j)
	}
}

// container walks the object or array b[i:j], each field value by value and
// each element by element.
func (s *splitter) container(i, j int) {
	array := s.b[i] == '['
	k := i + 1
	for {
		k = skipSpace(s.b, k)
		if k >= j-1 || s.b[k] == '}' || s.b[k] == ']' {
			return
		}
		if !array {
			k = scanValue(s.b, k) // the key
			k = skipSpace(s.b, k) + 1
			k = skipSpace(s.b, k)
		}
		e := scanValue(s.b, k)
		if array {
			s.element(k, e)
		} else {
			s.value(k, e)
		}
		k = skipSpace(s.b, e)
		if k < j && s.b[k] == ',' {
			k++
		}
	}
}

// ErrBadSkeleton means a skeleton and the offsets of its pieces do not match.
var ErrBadSkeleton = errors.New("body: a piece's offset is not a placeholder of the skeleton")

// JoinTop puts pieces back into skeleton: pieces[n] in place of the
// placeholder at offset at[n]. The offsets must rise.
func JoinTop(skeleton []byte, at []int, pieces [][]byte) ([]byte, error) {
	if len(at) != len(pieces) {
		return nil, ErrBadSkeleton
	}
	n := len(skeleton) - len(at)
	for _, p := range pieces {
		n += len(p)
	}
	out := make([]byte, 0, n)
	prev := 0
	for k, a := range at {
		if a < prev || a >= len(skeleton) || skeleton[a] != Placeholder {
			return nil, ErrBadSkeleton
		}
		out = append(out, skeleton[prev:a]...)
		out = append(out, pieces[k]...)
		prev = a + 1
	}
	return append(out, skeleton[prev:]...), nil
}

// TopText is the skeleton's text around its pieces' placeholders: one more
// than the pieces, so the top is text[0], pieces[0], text[1] … joined. The
// runner protocol sends a top this way (jobs.CallManifest), so a piece
// control holds is not sent again, and hiding a credential in the text
// moves no offset.
func TopText(skeleton []byte, pieces []TopPiece) [][]byte {
	text := make([][]byte, 0, len(pieces)+1)
	prev := 0
	for _, p := range pieces {
		text = append(text, skeleton[prev:p.At])
		prev = p.At + 1
	}
	return append(text, skeleton[prev:])
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// scanValue is the end of the JSON value that starts at b[i]. b is valid
// JSON (SplitTop checked it).
func scanValue(b []byte, i int) int {
	switch b[i] {
	case '"':
		j := i + 1
		for b[j] != '"' {
			if b[j] == '\\' {
				j++
			}
			j++
		}
		return j + 1
	case '{', '[':
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '"':
				j = scanValue(b, j) - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1
				}
			}
		}
		return len(b)
	default:
		j := i
		for j < len(b) {
			switch b[j] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return j
			}
			j++
		}
		return j
	}
}
