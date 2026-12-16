package jobs

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A piece reserves room for all its parts when it starts, so one started
// always finishes: with the room full of started pieces, a new one waits,
// and each started one still takes its last part (CodeRabbit: four pieces
// short of their last part filled the room, so no last part was taken and
// none could end).
func TestPartsStartedPieceFinishes(t *testing.T) {
	u := &partUploads{max: 4 * 2 * PartSize}
	now := time.Now()
	part := func(h string, i int) RecordPart {
		return RecordPart{Hash: h, Index: i, Count: 2, Bytes: bytes.Repeat([]byte("x"), PartSize)}
	}
	hs := []string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64)}
	// Four attempts, one piece each: the room is full.
	for i, h := range hs {
		if whole, _ := u.add(uploadKey{fmt.Sprint(i), h}, part(h, 0), now); whole != nil {
			t.Fatal("whole after one of two parts")
		}
	}
	fifth := strings.Repeat("5", 64)
	u.add(uploadKey{"a", fifth}, part(fifth, 0), now)
	if u.get(uploadKey{"a", fifth}) != nil {
		t.Fatal("a fifth piece started with no room for it")
	}
	for i, h := range hs {
		if whole, _ := u.add(uploadKey{fmt.Sprint(i), h}, part(h, 1), now); len(whole) != 2*PartSize {
			t.Fatalf("a started piece could not finish: %d bytes", len(whole))
		}
	}
	if u.reserved != 0 {
		t.Fatalf("%d bytes still reserved", u.reserved)
	}
	// Room again: the fifth starts.
	u.add(uploadKey{"a", fifth}, part(fifth, 0), now)
	if u.get(uploadKey{"a", fifth}) == nil {
		t.Fatal("the fifth piece did not start once there was room")
	}
	// A piece left past PartsMaxAge gives its room back.
	u.add(uploadKey{"b", hs[0]}, part(hs[0], 0), now.Add(PartsMaxAge+time.Minute))
	if u.get(uploadKey{"a", fifth}) != nil {
		t.Fatal("a piece past its age was kept")
	}
}

// One attempt reserves at most a quarter of the room, so one that stalls
// with pieces started leaves room for every other attempt (CodeRabbit).
func TestPartsOneAttemptTakesItsShare(t *testing.T) {
	u := &partUploads{max: 4 * 2 * PartSize}
	now := time.Now()
	part := func(h string) RecordPart {
		return RecordPart{Hash: h, Index: 0, Count: 2, Bytes: bytes.Repeat([]byte("x"), PartSize)}
	}
	for i := range 4 {
		h := strings.Repeat(fmt.Sprint(i), 64)
		u.add(uploadKey{"stalled", h}, part(h), now)
	}
	if u.reserved != 2*PartSize {
		t.Fatalf("one attempt reserved %d, want its share %d", u.reserved, 2*PartSize)
	}
	h := strings.Repeat("9", 64)
	u.add(uploadKey{"other", h}, part(h), now)
	if u.get(uploadKey{"other", h}) == nil {
		t.Fatal("another attempt found no room")
	}
}
