package store

// An event of the record by its id.

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/event"
)

// eventByIDSQL reads an event by its session, turn and id, through events_id.
const eventByIDSQL = `SELECT data, beside FROM events WHERE session = ? AND turn = ? AND json_extract(data, '$.id') = ?
	ORDER BY seq LIMIT 1`

// EventByID reads the event with id of session and turn (turn empty for an
// event of no turn). found is false when the record holds none.
func (s *Store) EventByID(session, turn, id string) (e event.Event, found bool, err error) {
	var form eventForm
	err = s.r.QueryRow(eventByIDSQL, session, turn, id).Scan(&form.data, &form.beside)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, fmt.Errorf("store: read event: %w", err)
	}
	if err := form.decode(&e); err != nil {
		return e, false, fmt.Errorf("store: read event: %w", err)
	}
	return e, true, nil
}
