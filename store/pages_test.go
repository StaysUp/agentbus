package store

import (
	"strconv"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A record that held many events and lost them gives their pages back: the
// file shrinks, and what it still holds reads as before. One with no free
// page is left as it is.
func TestReturnFreePages(t *testing.T) {
	s := newStore(t)
	big := make([]byte, 4096)
	for i := range big {
		big[i] = 'x'
	}
	for i := range 300 {
		if _, _, err := s.Append(event.Event{ID: "evt_" + strconv.Itoa(i), Kind: event.RunStarted, Time: t0,
			Session: "s1", Turn: "t" + strconv.Itoa(i), Text: string(big)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.w.Exec(`DELETE FROM events WHERE turn != 't0'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	freed, err := s.ReturnFreePages()
	if err != nil || freed <= 0 {
		t.Fatalf("ReturnFreePages: %d %v, want bytes given back", freed, err)
	}
	var free int64
	if err := s.r.QueryRow(`SELECT freelist_count FROM pragma_freelist_count`).Scan(&free); err != nil || free != 0 {
		t.Fatalf("free pages after: %d %v", free, err)
	}
	var n int
	if err := s.r.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("events kept: %d %v, want 1", n, err)
	}
	if again, err := s.ReturnFreePages(); err != nil || again != 0 {
		t.Fatalf("a second time: %d %v, want nothing to give back", again, err)
	}
}
