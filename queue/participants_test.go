package queue

import (
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"
)

func participantQueue(t *testing.T) *Queue {
	t.Helper()
	q, err := Open(t.TempDir()+"/jobs.db", nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

var participantIDShape = regexp.MustCompile(`^pax_[0-9a-f]{16}$`)

func TestParticipantCreateAndLookup(t *testing.T) {
	q := participantQueue(t)
	now := time.Unix(1_800_000_000, 0)
	ps, err := q.Participants(DefaultTeam)
	if err != nil || len(ps) != 0 {
		t.Fatalf("a new team has participants: %v %v", ps, err)
	}
	one, err := q.CreateParticipant(DefaultTeam, "carrie lab", "hash-one", now)
	if err != nil {
		t.Fatal(err)
	}
	if !participantIDShape.MatchString(one.ID) {
		t.Fatalf("id shape: %q", one.ID)
	}
	if len(one.Scope) != 0 {
		t.Fatalf("a new participant has a scope: %v", one.Scope)
	}
	if _, err := q.CreateParticipant(DefaultTeam, "bad\nname", "hash-x", now); !errors.Is(err, ErrParticipantName) {
		t.Errorf("a name with a line break: %v", err)
	}
	got, err := q.ParticipantByHash("hash-one")
	if err != nil || got.ID != one.ID {
		t.Fatalf("the participant by its hash: %v", err)
	}
	if _, err := q.ParticipantByHash("hash-none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown hash: %v", err)
	}
	if _, err := q.CreateParticipant(DefaultTeam, "two", "hash-two", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	ps, err = q.Participants(DefaultTeam)
	if err != nil || len(ps) != 2 || ps[0].ID != one.ID {
		t.Fatalf("list %+v %v", ps, err)
	}
}

func TestParticipantRotateAndRevoke(t *testing.T) {
	q := participantQueue(t)
	now := time.Unix(1_800_000_000, 0)
	p, err := q.CreateParticipant(DefaultTeam, "one", "hash-one", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.AllowParticipantSession(DefaultTeam, p.ID, "ses-one", now); err != nil {
		t.Fatal(err)
	}
	rot, err := q.RotateParticipant(DefaultTeam, p.ID, "hash-two", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if rot.ID != p.ID || rot.Name != p.Name || !rot.Created.Equal(p.Created) {
		t.Fatalf("rotation kept the identity: %+v", rot)
	}
	if len(rot.Scope) != 1 || rot.Scope[0] != "ses-one" {
		t.Fatalf("rotation kept the scope: %v", rot.Scope)
	}
	if _, err := q.ParticipantByHash("hash-two"); err != nil {
		t.Fatalf("the new credential works: %v", err)
	}
	if _, err := q.ParticipantByHash("hash-one"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the old credential still works: %v", err)
	}
	if _, err := q.RotateParticipant(DefaultTeam, "pax_0000000000000000", "hash-x", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("rotating a missing participant: %v", err)
	}
	rev, err := q.RevokeParticipant(DefaultTeam, p.ID, now.Add(2*time.Hour))
	if err != nil || rev.ID != p.ID {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := q.ParticipantByHash("hash-two"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a revoked participant works: %v", err)
	}
	if _, err := q.RevokeParticipant(DefaultTeam, p.ID, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking twice: %v", err)
	}
	ps, err := q.Participants(DefaultTeam)
	if err != nil || len(ps) != 0 {
		t.Fatalf("a revoked participant is listed: %v %v", ps, err)
	}
}

func TestParticipantScope(t *testing.T) {
	q := participantQueue(t)
	now := time.Unix(1_800_000_000, 0)
	p, err := q.CreateParticipant(DefaultTeam, "one", "hash-one", now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := q.AllowParticipantSession(DefaultTeam, p.ID, "ses-one", now)
	if err != nil || len(got.Scope) != 1 || got.Scope[0] != "ses-one" {
		t.Fatalf("allow: %+v %v", got, err)
	}
	// Asking twice is not a second grant.
	got, err = q.AllowParticipantSession(DefaultTeam, p.ID, "ses-one", now)
	if err != nil || len(got.Scope) != 1 {
		t.Fatalf("allow twice: %+v %v", got, err)
	}
	got, err = q.AllowParticipantSession(DefaultTeam, p.ID, "ses-two", now)
	if err != nil || len(got.Scope) != 2 {
		t.Fatalf("allow second: %+v %v", got, err)
	}
	got, err = q.WithdrawParticipantSession(DefaultTeam, p.ID, "ses-one", now)
	if err != nil || len(got.Scope) != 1 || got.Scope[0] != "ses-two" {
		t.Fatalf("withdraw: %+v %v", got, err)
	}
	// A reference not there is not an error.
	got, err = q.WithdrawParticipantSession(DefaultTeam, p.ID, "ses-one", now)
	if err != nil || len(got.Scope) != 1 {
		t.Fatalf("withdraw twice: %+v %v", got, err)
	}
	if _, err := q.AllowParticipantSession(DefaultTeam, p.ID, "ses\none", now); !errors.Is(err, ErrSessionRef) {
		t.Errorf("a session reference with a line break: %v", err)
	}
	if _, err := q.AllowParticipantSession(DefaultTeam, "pax_0000000000000000", "ses-one", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("allow for a missing participant: %v", err)
	}
	// The scope survives a fresh read of the row.
	fresh, err := q.ParticipantByHash("hash-one")
	if err != nil || len(fresh.Scope) != 1 || fresh.Scope[0] != "ses-two" {
		t.Fatalf("re-read: %+v %v", fresh, err)
	}
}

func TestParticipantUsedThrottled(t *testing.T) {
	q := participantQueue(t)
	now := time.Unix(1_800_000_000, 0)
	p, err := q.CreateParticipant(DefaultTeam, "one", "hash-one", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.ParticipantUsed(p.ID, now.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := q.ParticipantByHash("hash-one")
	if err != nil || got.LastUsed == nil || !got.LastUsed.Equal(now.Add(time.Minute).UTC()) {
		t.Fatalf("last_used: %+v %v", got, err)
	}
	// A later note still moves it; an earlier one does not.
	if err := q.ParticipantUsed(p.ID, now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := q.ParticipantUsed(p.ID, now.Add(120*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, _ = q.ParticipantByHash("hash-one")
	if !got.LastUsed.Equal(now.Add(2 * time.Minute).UTC()) {
		t.Fatalf("last_used went backwards: %v", got.LastUsed)
	}
}

func TestParticipantLimit(t *testing.T) {
	q := participantQueue(t)
	now := time.Unix(1_800_000_000, 0)
	for i := 0; i < MaxParticipants; i++ {
		if _, err := q.CreateParticipant(DefaultTeam, string(rune('a'+i%26))+string(rune('a'+i/26%26)), fmt.Sprintf("hash-%d", i), now); err != nil {
			t.Fatalf("participant %d: %v", i, err)
		}
	}
	if _, err := q.CreateParticipant(DefaultTeam, "one too many", "hash-too-many", now); !errors.Is(err, ErrTooManyParticipants) {
		t.Fatalf("one too many: %v", err)
	}
	ps, err := q.Participants(DefaultTeam)
	if err != nil || len(ps) != MaxParticipants {
		t.Fatalf("list: %d %v", len(ps), err)
	}
	// A revoked participant holds no place: one more fits.
	if _, err := q.RevokeParticipant(DefaultTeam, ps[0].ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateParticipant(DefaultTeam, "in place", "hash-in-place", now); err != nil {
		t.Fatalf("after a revoke: %v", err)
	}
}
