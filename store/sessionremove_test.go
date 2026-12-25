package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A removal takes the session and all below it, in one write, once and for
// good. What is beside it stays, and the record keeps everything.
func TestRemoveSessionTakesTheTree(t *testing.T) {
	s := newStore(t)
	for _, e := range []event.Event{
		scEvent("root", "", ""), scEvent("kid", "", "root"), scEvent("kid2", "", "root"), scEvent("grandkid", "", "kid"),
		scEvent("beside", "", ""),
	} {
		mustAppend(t, s, e)
	}
	at := time.Unix(100, 0).UTC()
	by := &event.By{Kind: event.ByPerson, KeyID: "key_1"}
	// One removed by itself before is no part of a later removal above it, and
	// what is below that one still is.
	if err := s.RemoveSession("kid2", []string{"kid2"}, by, at); err != nil {
		t.Fatal(err)
	}
	tree, err := s.Tree("root")
	if err != nil || !slices.Equal(tree, []string{"root", "kid", "grandkid"}) {
		t.Fatalf("the tree is %v, %v", tree, err)
	}
	last := s.Last()
	if err := s.RemoveSession("root", []string{"root", "kid"}, by, at); !errors.Is(err, ErrTreeGrew) || s.Last() != last {
		t.Fatalf("a tree read before one more opened: %v, want ErrTreeGrew and nothing stored", err)
	}
	for range 2 {
		if err := s.RemoveSession("root", tree, by, at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if s.Last() != last+3 {
		t.Errorf("%d events stored, want one for each of 3 sessions, once", s.Last()-last)
	}
	if got, err := s.RemovedWith("root"); err != nil || !slices.Equal(got, tree) {
		t.Errorf("removed with root: %v, %v", got, err)
	}
	if left, err := s.Tree("root"); err != nil || len(left) != 0 {
		t.Errorf("the tree of a removed session is %v, %v", left, err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	with := map[string]string{}
	for _, x := range snap.Sessions {
		if x.Removed == nil {
			with[x.ID] = "-"
			continue
		}
		with[x.ID] = x.RemovedWith
		if x.Resumable || x.Archived == nil || !x.Last.Equal(time.Unix(2, 0)) {
			t.Errorf("row %+v: want it not resumable, archived the same, and no activity", x)
		}
	}
	if want := map[string]string{"root": "", "kid": "root", "grandkid": "root", "kid2": "", "beside": "-"}; len(with) != len(want) {
		t.Errorf("rows %v, want %v", with, want)
	} else {
		for id, w := range want {
			if with[id] != w {
				t.Errorf("row %s removed with %q, want %q", id, with[id], w)
			}
		}
	}
}

// A turn that is being stopped opens nothing below its removed session: not
// the session, and nothing of its write.
func TestNothingOpensBelowARemovedSession(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, scEvent("root", "", ""))
	if err := s.RemoveSession("root", []string{"root"}, nil, time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	last := s.Last()
	if _, _, _, err := s.AppendForKey(scEvent("late", "", "root"), "$.session"); !errors.Is(err, ErrSessionRemoved) {
		t.Errorf("a session opened below a removed one: %v", err)
	}
	if known, _ := s.Known("late"); known || s.Last() != last {
		t.Errorf("the refused session is in the record, last %d want %d", s.Last(), last)
	}
	mustAppend(t, s, scEvent("free", "", ""))
}

// An archive from before 0.7.5 is no removal: only the upgrade says which are.
func TestAnOldArchiveRemovesNothing(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, scEvent("old", "", ""))
	mustAppend(t, s, event.Event{ID: "a1", Kind: event.SessionArchived, Session: "old", Time: time.Unix(9, 0), Archived: true, ArchiveWhy: "person"})
	if _, gone, err := s.RemovedAt("old"); err != nil || gone {
		t.Errorf("an archived session reads removed: %v %v", gone, err)
	}
}
