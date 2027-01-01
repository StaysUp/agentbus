package store

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
)

// noise is n letters of no pattern, the same for the same seed: compressing
// them saves a quarter at most, so a test's record has the size it means.
func noise(seed, n int) string {
	r := mrand.New(mrand.NewPCG(uint64(seed), 1))
	b := make([]byte, n)
	for i := range b {
		b[i] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"[r.IntN(64)]
	}
	return string(b)
}

// Bytes of any kind come back as they were, each in the smaller form.
func TestPackAndUnpack(t *testing.T) {
	random := make([]byte, 100_000)
	_, _ = rand.Read(random)
	for _, tc := range []struct {
		name string
		b    []byte
		want form
	}{
		{"none", nil, heldPlain}, {"empty", []byte{}, heldPlain}, {"short", []byte(`{"a":1}`), heldPlain},
		{"random", random, heldPlain},
		{"text", []byte(strings.Repeat("the agent read a file. ", 50)), heldZstd},
		{"over the window", bytes.Repeat([]byte("line of a very long tool output\n"), 200_000), heldZstd},
	} {
		f, kept := pack(tc.b)
		if f != tc.want || len(kept) > len(tc.b) || kept == nil {
			t.Errorf("%s: %d bytes kept as form %d in %d", tc.name, len(tc.b), f, len(kept))
		}
		if got, err := unpack(f, int64(len(tc.b)), kept); err != nil || !bytes.Equal(got, tc.b) {
			t.Errorf("%s: read back %d bytes, %v", tc.name, len(got), err)
		}
	}
}

// What a row states bounds what reading it makes: a frame that holds more, or
// less, than the row says is refused, and so are bytes of no known form.
func TestUnpackIsBoundByTheStatedSize(t *testing.T) {
	big := bytes.Repeat([]byte{'a'}, 64<<20)
	_, kept := pack(big)
	for _, size := range []int64{0, 1, 100, int64(len(big)) - 1, int64(len(big)) + 1, -1, math.MaxInt64} {
		if got, err := unpack(heldZstd, size, kept); !errors.Is(err, errHeld) || got != nil {
			t.Errorf("said %d of %d: %d bytes, %v", size, len(big), len(got), err)
		}
	}
	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			_, _ = unpack(heldZstd, 100, kept)
		}
	})
	if res.AllocedBytesPerOp() > 1<<20 {
		t.Errorf("a row that says 100 bytes made %d", res.AllocedBytesPerOp())
	}
	for _, tc := range []struct {
		f form
		b string
	}{{heldPlain, "abcd"}, {heldZstd, "abc"}, {2, "abc"}, {-1, "abc"}} {
		if _, err := unpack(tc.f, 3, []byte(tc.b)); !errors.Is(err, errHeld) {
			t.Errorf("form %d of %q: %v", tc.f, tc.b, err)
		}
	}
}

// Pieces are kept compressed when that is smaller, and every way to read one
// gives the raw bytes, under the hash and size of the raw bytes.
func TestPiecesAreKeptCompressed(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	long := `{"role":"user","content":"` + strings.Repeat("the agent read a file. ", 100) + `"}`
	short := `{"role":"user","content":"hi"}`
	reply := `{"role":"assistant","content":"` + strings.Repeat("I read the needle file. ", 100) + `"}`
	if err := s.KeepCall(call("x-1", long, short)); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Stop: "end_turn", Time: time.Unix(1, 0), Message: json.RawMessage(reply)}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{long, short, reply} {
		h := body.Piece{JSON: json.RawMessage(raw)}.Hash()
		var f form
		var size, kept int
		if err := s.r.QueryRow(`SELECT held, size, length(bytes) FROM pieces WHERE hash = ?`, h).Scan(&f, &size, &kept); err != nil {
			t.Fatal(err)
		}
		if size != len(raw) || (f == heldZstd) != (raw != short) || (f == heldZstd) != (kept < size) {
			t.Errorf("%.40s: form %d, size %d, %d bytes kept", raw, f, size, kept)
		}
		if b, ok, err := s.PieceBytes(h); err != nil || !ok || string(b) != raw {
			t.Errorf("%.40s: read back %q %v %v", raw, b, ok, err)
		}
	}
	c, _, err := s.CallContext("x-1", true)
	if err != nil || string(c.Pieces[0].JSON) != long || c.Pieces[0].Size != len(long) || string(c.Reply.JSON) != reply || c.Reply.Size != len(reply) {
		t.Errorf("the call reads back %+v, %v", c, err)
	}
	if c, _, err := s.CallContext("x-1", false); err != nil || c.Pieces[0].Size != len(long) || c.Pieces[0].JSON != nil {
		t.Errorf("the call without bytes reads back %+v, %v", c, err)
	}
	if p, _, err := s.CallPiece("x-1", 0, false); err != nil || string(p.JSON) != long || p.Size != len(long) {
		t.Errorf("the piece reads back %+v, %v", p, err)
	}
	if p, _, err := s.CallPiece("x-1", 0, true); err != nil || string(p.JSON) != reply {
		t.Errorf("the reply reads back %+v, %v", p, err)
	}
}

// A piece whose kept bytes cannot be read fails the read, and never reads as
// other bytes.
func TestAnUnreadablePieceFails(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	if err := s.KeepCall(call("x-1", `"`+strings.Repeat("word ", 100)+`"`)); err != nil {
		t.Fatal(err)
	}
	for _, set := range []string{`size = size + 1`, `held = 0`, `held = 7`, `bytes = zeroblob(20)`} {
		t.Run(set, func(t *testing.T) {
			if _, err := s.w.Exec(`BEGIN; UPDATE pieces SET ` + set + `; COMMIT`); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.CallContext("x-1", true); err == nil {
				t.Error("the call read with no error")
			}
			if _, _, err := s.CallPiece("x-1", 0, false); err == nil {
				t.Error("the piece read with no error")
			}
			if _, _, err := s.PieceBytes(call("", fmt.Sprintf("%q", strings.Repeat("word ", 100))).Pieces[0].Hash()); err == nil {
				t.Error("the bytes read with no error")
			}
		})
	}
}

// A piece a sweep takes between the work done ahead and the write is still
// kept: the write decides by what the record holds then.
func TestAPieceSweptBeforeTheWriteIsKept(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	p := []newPiece{{hash: "h", bytes: []byte(strings.Repeat("again ", 50))}}
	if err := putPiece(s.w, p[0], 1); err != nil {
		t.Fatal(err)
	}
	s.packNew(p) // held: nothing to do ahead
	if p[0].packed != nil {
		t.Fatal("a held piece was packed")
	}
	if _, err := s.w.Exec(`DELETE FROM pieces`); err != nil {
		t.Fatal(err)
	}
	tx, err := s.w.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.keepPieces(tx, p, 1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if b, err := pieceBytes(s.r, "h"); err != nil || !bytes.Equal(b, p[0].bytes) {
		t.Fatalf("the piece reads back %q, %v", b, err)
	}
}
