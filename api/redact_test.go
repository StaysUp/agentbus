package api

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
)

// r3#6: a key control accepts is a known value from then on, before any call
// uses it. Made up.
func TestAcceptedKeyIsKnown(t *testing.T) {
	t.Parallel()
	const key = "sk-ant-api03-FAKEaccepted0123456789abcdef"
	e, _, _ := modelsEnv(t)
	if resp, raw := do(t, e.req(t, "PUT", "/api/v0/subscriptions/anthropic/key", strings.NewReader(`{"key":"`+key+`"}`))); resp.StatusCode != 204 {
		t.Fatalf("set the key: %d %s", resp.StatusCode, raw)
	}
	if got := redact.Known.Hide("text " + key); got != "text "+redact.Marker {
		t.Fatalf("not known: %q", got)
	}
}

// A participant's credential is a known value from the request that
// authenticates with it, and from the moment it is made, so the record hides
// it glued after a word, where its shape (which needs a word boundary) does
// not. Made up.
func TestParticipantCredentialIsKnown(t *testing.T) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("make synthetic credential: %v", err)
	}
	cred := "abx_" + hex.EncodeToString(b[:])
	e, q := partEnv(t)
	if _, err := q.CreateParticipant(queue.DefaultTeam, "carrie", HashOf(cred), time.Now()); err != nil {
		t.Fatal(err)
	}
	glued := "prefix" + cred
	if got := redact.Known.Hide(glued); got != glued {
		t.Fatalf("hidden before any use of it: %q", got)
	}
	if code, raw := callAs(t, e, cred, "GET", "/api/v0/participants", ""); code != http.StatusOK {
		t.Fatalf("list as the participant: %d %s", code, raw)
	}
	if got := redact.Known.Hide(glued); got != "prefix"+redact.Marker {
		t.Errorf("not known after it authenticated: %q", got)
	}

	made, err := NewParticipantKey()
	if err != nil {
		t.Fatal(err)
	}
	if got := redact.Known.Hide("prefix" + made); got != "prefix"+redact.Marker {
		t.Errorf("not known after it was made: %q", got)
	}
}
