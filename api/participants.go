package api

// Participant credentials: abx_ and 64 hex digits, the credential of an
// external participant (queue/participants.go). Control keeps only the
// hash, in the queue's participants table, never the value (SECURITY.md).
// The value carries its prefix, so redaction hides it wherever it appears
// (redact.ownShape) and no pinning is needed: firstkey.go pins only the
// prefix-less keys made before 0.6.15.
//
// A participant's grant carries ActMail and nothing else, and reaches no
// place: communication is a capability
// independent of execution. Its credential is taken at the door beside the
// person's keys and never falls through to them (API.authorized): an
// unknown or revoked abx_ is refused as any other token is, with the one
// 401 wording, so nothing leaks which of the two it was.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/queue"
)

// ParticipantStore keeps external participants by hash and lists them for
// the mail roster (api/mail.go). Control's is its queue
// (queue/participants.go).
type ParticipantStore interface {
	ParticipantByHash(keyHash string) (queue.Participant, error)
	Participants(team string) ([]queue.Participant, error)
	ParticipantUsed(id string, now time.Time) error
}

// NewParticipantKey makes a participant's credential: abx_ and 64 hex digits.
func NewParticipantKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("the credential could not be made")
	}
	return gateway.ParticipantTokenPrefix + hex.EncodeToString(b), nil
}

// participantActive reports whether r's bearer token still names unrevoked
// participant id, the re-read after the door: a revoke that landed between
// authorized and here ends the request. Revocation is the operator's own
// agentbus participant revoke, in another process, so it cannot cancel a
// request in flight: this re-read is the stop, and a request that passed
// both runs to completion with no partial state.
func (a *API) participantActive(r *http.Request, id string) bool {
	if a.cfg.Participants == nil {
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	p, err := a.cfg.Participants.ParticipantByHash(HashOf(got))
	return err == nil && p.ID == id
}

// noteParticipantUse notes a use of participant id at most once a minute
// (its last_used), once the request has been admitted. Its own throttle,
// beside keyUse: a participant is not a key.
func (a *API) noteParticipantUse(id string) {
	if a.cfg.Participants == nil {
		return
	}
	if now := a.cfg.Now(); a.partUse.due(id, now) {
		_ = a.cfg.Participants.ParticipantUsed(id, now)
	}
}
