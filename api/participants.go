package api

// External participant credentials (abx_ + 64 hex chars, queue/participants.go).
// Only the SHA-256 hash is stored. Because credentials carry the abx_ prefix,
// redaction hides them automatically via redact.ownShape without value pinning.
//
// A participant grant holds only run.ActMail with NowhereReach. Credentials
// are dispatched by prefix in API.authorized and never fall through to API keys
// or turn tokens, returning the same 401 when unknown or revoked.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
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

// noteParticipantUse updates last_used at most once per minute for an admitted
// participant request, using a separate throttle from keyUse.
func (a *API) noteParticipantUse(id string) {
	if a.cfg.Participants == nil {
		return
	}
	if now := a.cfg.Now(); a.partUse.due(id, now) {
		_ = a.cfg.Participants.ParticipantUsed(id, now)
	}
}
