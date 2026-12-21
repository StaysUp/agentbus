package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/staysup/agentbus/body"
)

// A turn's reply is the reply to its main thread's last call (#104). A hook,
// a plugin or a sub-agent can call the model in the same turn, after the
// agent's answer, so the turn's last call is not always the agent's. The
// main thread is told apart as own replay tells it (body's main-thread rule):
// its identity is the system prompt of the turn's oldest call in the main
// layout, and its last call is the newest call with that identity. When that
// cannot be read, the turn keeps its last call, as before.

// mainCall is the seq of the main thread's last model.requested in the turn,
// up to upTo. A side call (event.Event Side) is never the main thread's and
// never fixes its identity, as in replay (isMain), so it is left out. ok is false when the turn's last call stands: the turn has
// fewer than two calls, every call has the same system prompt, none has the
// main layout, or the format keeps no identity the store can read back
// (OpenAI Responses: codex's stored requests carry a rewritten thread id).
func (s *Store) mainCall(session, turn string, upTo int64) (seq int64, ok bool, err error) {
	calls, err := s.callIdentities(session, turn, upTo)
	if err != nil || len(calls) < 2 {
		return 0, false, err
	}
	same, first := true, ""
	for _, c := range calls {
		switch {
		case c.responses:
			return 0, false, nil
		case c.unread:
		case first == "":
			first = c.key
		default:
			same = same && c.key == first
		}
	}
	if same {
		return 0, false, nil
	}
	prompt, _, _, found, err := s.TurnStart(session, turn)
	if err != nil || !found {
		return 0, false, err
	}
	bytes := map[string][]byte{}
	main, known := "", false
	for _, c := range calls {
		if c.unread {
			continue
		}
		ctx, found, err := s.CallContext(c.exchange, true)
		if err != nil {
			return 0, false, err
		}
		if !found {
			continue
		}
		var msgs []json.RawMessage
		for _, p := range ctx.Pieces {
			if p.Kind == body.Message {
				msgs = append(msgs, p.JSON)
			}
			bytes[p.Hash] = p.JSON
		}
		if c.claude && body.ClaudeMainLayout(msgs, prompt) || !c.claude && body.HasPrompt(msgs, prompt) {
			if main, err = s.identity(c, bytes); err != nil {
				return 0, false, err
			}
			known = true
			break
		}
	}
	if !known {
		return 0, false, nil
	}
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].unread {
			// Its request is not stored: it could be the main thread's
			// last call, so the turn's last call stands.
			return 0, false, nil
		}
		id, err := s.identity(calls[i], bytes)
		if err != nil {
			return 0, false, err
		}
		if id == main {
			return calls[i].seq, true, nil
		}
	}
	return 0, false, nil
}

// callIdentity is one stored call of a turn and the pieces that make its
// identity: Anthropic's system blocks, or Chat Completions' system and
// developer messages.
type callIdentity struct {
	seq       int64
	exchange  string
	claude    bool
	responses bool     // OpenAI Responses (codex): no identity to read back
	unread    bool     // its request is not stored
	refs      []string // the identity pieces' hashes, in order
	key       string   // the hashes the identity is named by, joined
}

// callIdentities lists the turn's stored calls, oldest first, with their
// identity pieces' hashes (none when its request is not stored), read from each call's piece list by SQLite
// (json_each), never the whole list into Go: a call's list names every
// message of its context.
func (s *Store) callIdentities(session, turn string, upTo int64) ([]callIdentity, error) {
	rows, err := s.r.Query(`SELECT q.seq, COALESCE(json_extract(q.data, '$.exchange'), ''), k.exchange IS NULL,
			COALESCE(k.vendor, ''),
			COALESCE(EXISTS(SELECT 1 FROM json_each(k.pieces) WHERE json_extract(value, '$.k') = 'input_item'), 0),
			COALESCE((SELECT json_group_array(json_extract(value, '$.h')) FROM json_each(k.pieces)
				WHERE json_extract(value, '$.k') = 'system'
					OR (k.vendor <> 'anthropic' AND json_extract(value, '$.k') = 'message'
						AND json_extract(value, '$.l') IN ('system', 'developer'))), '[]')
		FROM events q LEFT JOIN calls k ON k.exchange = json_extract(q.data, '$.exchange')
		WHERE q.session = ? AND q.turn = ? AND q.kind = 'model.requested' AND q.seq <= ?
			AND COALESCE(json_extract(q.data, '$.probe'), 0) <> 1
			AND COALESCE(json_extract(q.data, '$.side'), 0) = 0
		ORDER BY q.seq`, session, turn, upTo)
	if err != nil {
		return nil, fmt.Errorf("store: read a turn's calls: %w", err)
	}
	defer rows.Close()
	var out []callIdentity
	for rows.Next() {
		var c callIdentity
		var vendor, refs string
		if err := rows.Scan(&c.seq, &c.exchange, &c.unread, &vendor, &c.responses, &refs); err != nil {
			return nil, fmt.Errorf("store: read a turn's calls: %w", err)
		}
		if err := json.Unmarshal([]byte(refs), &c.refs); err != nil {
			return nil, fmt.Errorf("store: read a call's pieces: %w", err)
		}
		c.claude = vendor == "anthropic"
		named := c.refs
		if c.claude && len(named) > 1 {
			named = named[1:] // ClaudeIdentity skips the first block
		}
		b, _ := json.Marshal(named)
		c.key = string(b)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read a turn's calls: %w", err)
	}
	return out, nil
}

// identity names a call's system prompt as own replay does, reading the
// pieces it lacks into bytes.
func (s *Store) identity(c callIdentity, bytes map[string][]byte) (string, error) {
	pieces := make([]json.RawMessage, len(c.refs))
	for i, h := range c.refs {
		b, ok := bytes[h]
		if !ok {
			var found bool
			var err error
			if b, found, err = s.PieceBytes(h); err != nil {
				return "", err
			} else if !found {
				return "", errors.New("store: a call's piece is not stored")
			}
			bytes[h] = b
		}
		pieces[i] = b
	}
	if c.claude {
		return body.ClaudeIdentity(pieces), nil
	}
	return body.ChatIdentity(pieces), nil
}

// callReply reads a model.requested's model and its reply, paired as Turns
// pairs them: the model.responded with the same exchange, the first if there
// are several; a request with no exchange takes the first reply after it that
// has none either.
func (s *Store) callReply(q, upTo int64) (model string, status int64, errText, text string, err error) {
	var t sql.NullString
	err = s.r.QueryRow(`SELECT COALESCE(json_extract(q.data, '$.model'), ''),
			COALESCE(json_extract(r.data, '$.status'), 0), COALESCE(json_extract(r.data, '$.error'), ''),
			json_extract(r.data, '$.text')
		FROM events q LEFT JOIN events r ON r.seq = (SELECT p.seq FROM events p
			WHERE p.session = q.session AND p.turn = q.turn AND p.kind = 'model.responded' AND p.seq <= ?2
			AND CASE WHEN COALESCE(json_extract(q.data, '$.exchange'), '') <> ''
				THEN json_extract(p.data, '$.exchange') = json_extract(q.data, '$.exchange')
				ELSE COALESCE(json_extract(p.data, '$.exchange'), '') = '' AND p.seq > q.seq END
			ORDER BY p.seq LIMIT 1)
		WHERE q.seq = ?1`, q, upTo).Scan(&model, &status, &errText, &t)
	if err != nil {
		return "", 0, "", "", fmt.Errorf("store: read a turn's reply: %w", err)
	}
	return model, status, errText, t.String, nil
}

// noBound is upTo for a reader that reads the whole record.
const noBound = math.MaxInt64
