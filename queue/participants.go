package queue

// External participants (programs outside AgentBus such as external agents,
// cockpits, or bespoke tools) exchange mail with team sessions. They are
// provisioned via the operator CLI (cmd/agentbus/participant.go) rather than
// the HTTP API, and are restricted to run.ActMail.
//
// Only the SHA-256 hash of the credential (abx_ + 64 hex chars, api.HashOf)
// is stored; the plaintext token is shown once on creation or rotation.
//
// By default, scope is an empty JSON array, restricting the participant to
// messaging other external participants on the same team. Addressing a managed
// session requires an explicit grant via `agentbus participant allow --session`.
//
// Unlike API keys, participants have no maker chain: revocation takes effect
// immediately on the next lookup, and credential rotation atomically replaces
// key_hash while preserving the participant ID, scope, and mail history.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const participantsSchema = `
-- An external participant (participants.go): a program outside AgentBus
-- that its team's sessions exchange mail with. Only its credential's hash
-- is kept. scope is a JSON array of session references it may address,
-- empty by default: its team's external participants only, and one session
-- at a time only when the operator's CLI wrote the reference here.
CREATE TABLE IF NOT EXISTS participants (
	id         TEXT PRIMARY KEY,
	team       TEXT NOT NULL REFERENCES teams(id),
	name       TEXT NOT NULL,
	key_hash   TEXT NOT NULL UNIQUE,
	scope      TEXT NOT NULL DEFAULT '[]',
	created    INTEGER NOT NULL,
	last_used  INTEGER,
	revoked    INTEGER
);
`

// MaxParticipantName bounds a participant's name, in bytes: the same bound
// and the same characters as a key's name (ValidKeyName).
const MaxParticipantName = MaxKeyName

// MaxParticipants caps the number of active (non-revoked) participants per team.
const MaxParticipants = 200

// MaxSessionRef bounds a session reference in a scope array, in bytes.
const MaxSessionRef = 128

var (
	// ErrParticipantName: a name is empty, too long, or holds a character
	// other than a letter, a digit, a space or , . _ -.
	ErrParticipantName = errors.New("queue: a participant's name needs 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores")
	// ErrTooManyParticipants: MaxParticipants participants are live.
	ErrTooManyParticipants = errors.New("queue: too many participants; revoke one first")
	// ErrSessionRef: a session reference is empty, too long, or holds a
	// character other than a letter, a digit, a space or , . _ -.
	ErrSessionRef = errors.New("queue: a session reference needs 1 to 128 letters, digits, spaces, commas, dots, dashes or underscores")
)

// Participant is an external participant as it is listed: never its
// credential or its hash.
type Participant struct {
	ID      string    `json:"id" doc:"The participant's id (pax_ and 16 hex digits)."`
	Name    string    `json:"name" doc:"The name it was made with. The record names it on everything done with it."`
	Created time.Time `json:"created" doc:"When it was made."`
	// LastUsed is when it was last used, to the minute; absent if never.
	LastUsed *time.Time `json:"last_used,omitempty" doc:"When it was last used, to the minute. Absent if it was never used."`
	// Scope are the sessions it may address, by reference. Empty: its
	// team's external participants only.
	Scope []string `json:"scope" doc:"The sessions it may address. Empty: its team's external participants only. The operator's CLI grants and withdraws these (agentbus participant allow and withdraw)."`
}

// ValidSessionRef says s may name a session in a scope: what the record and
// the service log may hold as it is.
func ValidSessionRef(s string) bool {
	if s == "" || len(s) > MaxSessionRef || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '.' && r != ',' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

// CreateParticipant keeps a new participant of team by its credential's
// hash (api.HashOf of its abx_ value). The credential's value is never kept.
func (q *Queue) CreateParticipant(team, name, keyHash string, now time.Time) (Participant, error) {
	if !ValidKeyName(name) {
		return Participant{}, ErrParticipantName
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return Participant{}, fmt.Errorf("queue: participant id: %w", err)
	}
	p := Participant{ID: "pax_" + hex.EncodeToString(b), Name: name, Created: now.UTC(), Scope: []string{}}
	err := q.tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM participants WHERE team = ? AND revoked IS NULL`, team).Scan(&n); err != nil {
			return fmt.Errorf("queue: count participants: %w", err)
		}
		if n >= MaxParticipants {
			return ErrTooManyParticipants
		}
		if _, err := tx.Exec(`INSERT INTO participants (id, team, name, key_hash, scope, created) VALUES (?, ?, ?, ?, '[]', ?)`,
			p.ID, team, name, keyHash, nanos(now)); err != nil {
			return fmt.Errorf("queue: keep participant: %w", err)
		}
		return nil
	})
	if err != nil {
		return Participant{}, err
	}
	return p, nil
}

// ParticipantByHash returns the active (non-revoked) participant matching
// keyHash, or ErrNotFound.
func (q *Queue) ParticipantByHash(keyHash string) (Participant, error) {
	p, err := q.participant(`key_hash = ? AND revoked IS NULL`, keyHash)
	if err != nil {
		return Participant{}, err
	}
	return p, nil
}

// Participants returns all active (non-revoked) participants for team,
// ordered oldest first.
func (q *Queue) Participants(team string) ([]Participant, error) {
	rows, err := q.db.Query(`SELECT `+participantCols+` FROM participants WHERE team = ? AND revoked IS NULL ORDER BY created, id`, team)
	if err != nil {
		return nil, fmt.Errorf("queue: list participants: %w", err)
	}
	defer rows.Close()
	out := []Participant{}
	for rows.Next() {
		p, err := scanParticipant(rows)
		if err != nil {
			return nil, fmt.Errorf("queue: list participants: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: list participants: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("queue: list participants: %w", err)
	}
	return out, nil
}

// RevokeParticipant marks participant id on team as revoked. The row is
// retained for auditability (like revoked API keys). Returns ErrNotFound if
// the participant does not exist or is already revoked.
func (q *Queue) RevokeParticipant(team, id string, now time.Time) (Participant, error) {
	var p Participant
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		p, err = scanParticipant(tx.QueryRow(`SELECT `+participantCols+` FROM participants WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read participant: %w", err)
		}
		if _, err := tx.Exec(`UPDATE participants SET revoked = ? WHERE id = ?`, nanos(now), id); err != nil {
			return fmt.Errorf("queue: revoke participant: %w", err)
		}
		return nil
	})
	return p, err
}

// RotateParticipant replaces participant id's credential hash while preserving
// its ID, name, scope, and mail history. The previous credential stops
// working immediately on commit. Returns ErrNotFound if the participant does
// not exist or has been revoked.
func (q *Queue) RotateParticipant(team, id, keyHash string, now time.Time) (Participant, error) {
	var p Participant
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		p, err = scanParticipant(tx.QueryRow(`SELECT `+participantCols+` FROM participants WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read participant: %w", err)
		}
		if _, err := tx.Exec(`UPDATE participants SET key_hash = ? WHERE id = ?`, keyHash, id); err != nil {
			return fmt.Errorf("queue: rotate participant: %w", err)
		}
		return nil
	})
	if err != nil {
		return Participant{}, err
	}
	return p, nil
}

// ParticipantUsed notes that participant id was used at now, to the minute.
func (q *Queue) ParticipantUsed(id string, now time.Time) error {
	at := now.UTC().Truncate(time.Minute)
	_, err := q.db.Exec(`UPDATE participants SET last_used = ? WHERE id = ? AND revoked IS NULL AND (last_used IS NULL OR last_used < ?)`,
		nanos(at), id, nanos(at))
	if err != nil {
		return fmt.Errorf("queue: note participant use: %w", err)
	}
	return nil
}

// AllowParticipantSession adds session to participant id's allowed scope.
// Adding an already-present session is a no-op.
func (q *Queue) AllowParticipantSession(team, id, session string) (Participant, error) {
	if !ValidSessionRef(session) {
		return Participant{}, ErrSessionRef
	}
	return q.changeScope(team, id, session, true)
}

// WithdrawParticipantSession removes session from participant id's allowed
// scope. Removing a session that is not present is a no-op.
func (q *Queue) WithdrawParticipantSession(team, id, session string) (Participant, error) {
	if !ValidSessionRef(session) {
		return Participant{}, ErrSessionRef
	}
	return q.changeScope(team, id, session, false)
}

// changeScope is the read-modify-write of one scope row, in one transaction:
// add or remove session, and write back the whole array.
func (q *Queue) changeScope(team, id, session string, add bool) (Participant, error) {
	var p Participant
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		p, err = scanParticipant(tx.QueryRow(`SELECT `+participantCols+` FROM participants WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read participant: %w", err)
		}
		scope := p.Scope
		if scope == nil {
			scope = []string{}
		}
		out := scope[:0:0]
		seen := false
		for _, s := range scope {
			if s == session {
				if !add || seen {
					continue
				}
				seen = true
			}
			out = append(out, s)
		}
		if add && !seen {
			out = append(out, session)
		}
		if out == nil {
			out = []string{}
		}
		b, err := json.Marshal(out)
		if err != nil {
			return fmt.Errorf("queue: write scope: %w", err)
		}
		if _, err := tx.Exec(`UPDATE participants SET scope = ? WHERE id = ?`, string(b), id); err != nil {
			return fmt.Errorf("queue: write scope: %w", err)
		}
		p.Scope = out
		return nil
	})
	return p, err
}

func scanParticipant(sc interface{ Scan(...any) error }) (Participant, error) {
	var p Participant
	var scope string
	var created int64
	var used sql.NullInt64
	if err := sc.Scan(&p.ID, &p.Name, &created, &used, &scope); err != nil {
		return Participant{}, err
	}
	p.Created = time.Unix(0, created).UTC()
	if used.Valid {
		u := time.Unix(0, used.Int64).UTC()
		p.LastUsed = &u
	}
	if err := json.Unmarshal([]byte(scope), &p.Scope); err != nil {
		return Participant{}, fmt.Errorf("queue: read scope: %w", err)
	}
	if p.Scope == nil {
		p.Scope = []string{}
	}
	return p, nil
}

func (q *Queue) participant(where string, args ...any) (Participant, error) {
	p, err := scanParticipant(q.db.QueryRow(`SELECT `+participantCols+` FROM participants WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return Participant{}, ErrNotFound
	}
	if err != nil {
		return Participant{}, fmt.Errorf("queue: read participant: %w", err)
	}
	return p, nil
}

// participantCols are the columns scanParticipant reads, in its order.
const participantCols = `id, name, created, last_used, scope`
