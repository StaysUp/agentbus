package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/event"
)

// Creation reads the first creation of a workspace or session: its key and
// origin are authority's provenance. Old events have no key and grant a
// narrow key nothing. The event, not a second ownership table, owns this fact.
func (s *Store) Creation(kind event.Kind, id string) (e event.Event, found bool, err error) {
	path := "$.workspace"
	if kind == event.SessionCreated {
		path = "$.session"
	} else if kind != event.WorkspaceCreated {
		return e, false, errors.New("store: not a creation kind")
	}
	var raw string
	err = s.r.QueryRow(`SELECT data FROM events WHERE kind = ? AND json_extract(data, ?) = ? ORDER BY seq LIMIT 1`, string(kind), path, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, fmt.Errorf("store: read creation: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return e, false, fmt.Errorf("store: read creation: %w", err)
	}
	return e, true, nil
}
