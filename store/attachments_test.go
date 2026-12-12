package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

func TestAttachmentsRoundTrip(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	a1 := event.Attachment{
		ID:        "att_0123456789abcdef",
		SHA256:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		MediaType: "image/png",
		Name:      "shot.png",
		Size:      128,
	}
	a2 := event.Attachment{
		ID:        "att_fedcba9876543210",
		SHA256:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		MediaType: "image/jpeg",
		Name:      "photo.jpg",
		Size:      256,
	}
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := st.SaveAttachment(a1, "s1", now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAttachment(a2, "", now); err != nil {
		t.Fatal(err)
	}

	got, ok, err := st.Attachment(a1.ID)
	if err != nil || !ok || got != a1 {
		t.Fatalf("Attachment(a1) = %+v, %v, %v; want %+v", got, ok, err, a1)
	}
	if _, ok, err := st.Attachment("att_missing"); err != nil || ok {
		t.Fatalf("Attachment(missing) = %v, %v; want false, nil", ok, err)
	}

	list, err := st.Attachments([]string{a2.ID, a1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(list, []event.Attachment{a2, a1}) {
		t.Fatalf("Attachments order = %+v, want [%+v %+v]", list, a2, a1)
	}
	if _, err := st.Attachments([]string{a1.ID, "att_missing"}); !errors.Is(err, ErrAttachmentNotFound) {
		t.Fatalf("Attachments(missing) err = %v, want ErrAttachmentNotFound", err)
	}

	// Uploader session is bound; turning on turn.started also binds sessions.
	if sess, err := st.AttachmentSessions(a1.ID); err != nil || !slices.Equal(sess, []string{"s1"}) {
		t.Fatalf("AttachmentSessions(a1) = %v, %v; want [s1]", sess, err)
	}
	if _, _, err := st.Append(event.Event{
		ID: "evt_1", Kind: event.TurnStarted, Session: "s2", Turn: "t_1",
		Time: now, Attachments: []event.Attachment{a1, a2},
	}); err != nil {
		t.Fatal(err)
	}
	if sess, err := st.AttachmentSessions(a1.ID); err != nil || !slices.Equal(sess, []string{"s1", "s2"}) {
		t.Fatalf("AttachmentSessions(a1) after turn.started = %v, %v; want [s1 s2]", sess, err)
	}
	if sess, err := st.AttachmentSessions(a2.ID); err != nil || !slices.Equal(sess, []string{"s2"}) {
		t.Fatalf("AttachmentSessions(a2) after turn.started = %v, %v; want [s2]", sess, err)
	}

	if err := st.BindAttachments([]string{a2.ID}, "s3"); err != nil {
		t.Fatal(err)
	}
	if sess, err := st.AttachmentSessions(a2.ID); err != nil || !slices.Equal(sess, []string{"s2", "s3"}) {
		t.Fatalf("AttachmentSessions(a2) after BindAttachments = %v, %v; want [s2 s3]", sess, err)
	}

	hashes, err := st.AttachmentHashes()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(hashes)
	if !slices.Equal(hashes, []string{a1.SHA256, a2.SHA256}) {
		t.Fatalf("AttachmentHashes = %v, want [%s %s]", hashes, a1.SHA256, a2.SHA256)
	}

	turns, err := st.Turns(TurnQuery{Session: "s2", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns.Turns) != 1 || !slices.Equal(turns.Turns[0].Attachments, []event.Attachment{a1, a2}) {
		t.Fatalf("Turns(s2) attachments = %+v, want [%+v %+v]", turns.Turns, a1, a2)
	}
}
