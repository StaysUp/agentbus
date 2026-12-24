package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// Workspace is a workspace as its events describe it. A workspace is where
// turns run: it owns the folder, the machine, the sandbox mode (a copy behind a
// wall, or the person's real folder), its checkpoints, Apply and Discard. One
// workspace backs the sessions that run in it: the person's and any it asks,
// which share its one copy.
//
// The core facts (folder, folder_ref, machine, sandbox, created) come from the
// single workspace.created. The apply and discard history comes from the
// workspace's workspace.applied and workspace.discarded, and, for a workspace
// migrated from a pre-workspace session, its old turn.applied events (read the
// same way, since a migrated workspace's id is its session's id). head_turn is
// the workspace's latest turn that recorded a changeset.
type Workspace struct {
	ID        string `json:"workspace"`
	Folder    string `json:"folder,omitempty" doc:"The person's folder the workspace runs in, for a workspace made before 0.6.11. Absent since: control keeps no path, and GET /api/v0/folders names the folder of folder_ref and machine."`
	FolderRef string `json:"folder_ref,omitempty" doc:"The folder's reference (fld_ and 16 hex digits), as its connector issued it."`
	Machine   string `json:"machine,omitempty" doc:"The machine that owns the folder (con_ and 16 hex digits). Absent only on a workspace recorded before machines were named."`
	Sandbox   bool   `json:"sandbox" doc:"True for a copy behind a wall (mode copy or sandbox), false for the person's real folder (mode direct). Kept for clients from before mode."`
	// Mode is the workspace's mode, one of ModeDirect, ModeCopy and
	// ModeSandbox, from its workspace.created: Sandbox false is direct, and
	// a copy is sandbox when the event's mode says so, else copy.
	Mode string `json:"mode" doc:"The mode. direct: turns run in the person's folder as it is, with no wall and no permission rules. copy: turns run in a copy behind the Copy wall, with no permission rules; their changes reach the folder only by an apply. sandbox: as copy, and its turns run under the permission rules (allow, ask, forbid, the tool rules), in the Sandbox wall."`
	// Folders are the workspace's folders, in order: one for a workspace made
	// with one folder (also in Folder and FolderRef, as before), several for
	// one made with several (Folder and FolderRef then empty, so nothing reads
	// one folder as the whole workspace). Empty for a workspace with no folder.
	Folders []WorkspaceFolder `json:"folders,omitempty" doc:"The workspace's folders, in order. One for a workspace with one folder, which folder and folder_ref also name; several for a workspace made with several, whose folder and folder_ref are then absent."`
	Created time.Time         `json:"created" doc:"When the workspace was created."`
	// From: the workspace's copy is made from another workspace's copy, at one
	// of its checkpoints (workspace.created's made_from). Nil for one made from
	// its folders.
	// Asked: AgentBus made it for an asked session (event.Event.Asked).
	Asked bool                 `json:"asked,omitempty" doc:"True for a workspace AgentBus made for an asked agent whose mode was narrower than its asker's workspace (ask_agent, review_turn). Its copy is put away when a turn of it ends with nothing left to apply. Absent otherwise."`
	From  *event.WorkspaceFrom `json:"from,omitempty" doc:"For a workspace made from another workspace's copy: that workspace and the checkpoint its copy starts from. Its changes are kept in the record and never applied to the folders. Absent for a workspace made from its folders."`
	// HeadTurn is the workspace's latest turn that recorded a changeset
	// (turn.changed), the turn an apply would go up to. Empty when no turn of
	// the workspace has ended with a changeset.
	HeadTurn string `json:"head_turn,omitempty" doc:"The workspace's latest turn that recorded a changeset; an apply goes up to it. Absent when none has."`
	// AppliedTurn is the turn the workspace's latest successful apply went up
	// to (workspace.applied, or a pre-workspace turn.applied with result
	// applied). Empty when nothing was applied.
	AppliedTurn string `json:"applied_turn,omitempty" doc:"The turn the workspace's latest successful apply went up to. Absent when nothing was applied."`
	// DiscardedAt is set when the workspace's latest apply-or-discard action
	// was a discard, so its unapplied changes were dropped and no apply has run
	// since. Nil otherwise.
	DiscardedAt *time.Time `json:"discarded_at,omitempty" doc:"When the workspace's latest action was a discard. Absent when its latest action was an apply, or it has neither."`
	Closed      *time.Time `json:"closed,omitempty" doc:"When the copy was removed, by Close or by AgentBus putting it away once its work was settled and quiet. Absent once a later turn starts and rebuilds it."`
	// LastAction is the newest outcome of an apply, discard, update or close
	// of the workspace, as the record holds it. The routes answer before the
	// work runs and name the outcome's id; this is where a caller reads it.
	LastAction *event.Event `json:"last_action,omitempty" doc:"The newest outcome of an apply, discard, update or close of the workspace, as the record holds it: workspace.applied (applied, refused with the files and why, or failed), workspace.discarded, workspace.updated (updated, merged or conflict, with the files), workspace.closed, or workspace.failed (the action did nothing, and why). Those routes answer 202 before the work runs and name the event it will be; read your own by that event with GET /api/v0/workspaces/{id}/outcome, since a later action replaces this one. Absent when the workspace has had none."`
}

// WorkspaceFolder is one folder of a workspace.
type WorkspaceFolder struct {
	Name      ids.FolderName `json:"name" doc:"The folder's name: where it sits under the copy's top when the workspace has several folders, and the group its files are listed under. Empty for a workspace with one folder, whose copy is the folder itself."`
	Folder    string         `json:"folder,omitempty" doc:"The folder's path, kept only on the machine that owns it."`
	FolderRef string         `json:"folder_ref,omitempty" doc:"The folder's reference (fld_ and 16 hex digits)."`
}

// A workspace's modes (Workspace.Mode).
const (
	ModeDirect  = "direct"
	ModeCopy    = "copy"
	ModeSandbox = "sandbox"
)

// modeOf is a workspace's mode from its workspace.created's sandbox and mode.
func modeOf(sandbox bool, mode string) string {
	switch {
	case !sandbox:
		return ModeDirect
	case mode == ModeSandbox:
		return ModeSandbox
	}
	return ModeCopy
}

// ErrNoWorkspace means no workspace.created names the id.
var ErrNoWorkspace = errors.New("store: no such workspace")

// resolvedWorkspace is the id a turn.started names as its workspace, or the
// session's own id when it names none (a pre-workspace turn, whose session is
// its workspace). A workspace's turns are the turns whose resolved workspace is
// its id.
const resolvedWorkspace = `COALESCE(NULLIF(json_extract(ts.data, '$.workspace'), ''), ts.session)`

// Workspace reads one workspace by id. found is false, with no error, when no
// workspace.created names it.
func (s *Store) Workspace(id ids.WorkspaceID) (w Workspace, found bool, err error) {
	w.ID = string(id)
	var folder, ref, machine, list, from, mode sql.NullString
	var sandbox, asked int
	var created int64
	err = s.r.QueryRow(`SELECT json_extract(data, '$.folder'), json_extract(data, '$.folder_ref'),
			json_extract(data, '$.machine'), COALESCE(json_extract(data, '$.sandbox'), 0), time,
			json_extract(data, '$.folders'), json_extract(data, '$.made_from'), json_extract(data, '$.mode'),
			COALESCE(json_extract(data, '$.asked'), 0)
		FROM events WHERE kind = ? AND json_extract(data, '$.workspace') = ? ORDER BY seq LIMIT 1`,
		string(event.WorkspaceCreated), string(id)).Scan(&folder, &ref, &machine, &sandbox, &created, &list, &from, &mode, &asked)
	if errors.Is(err, sql.ErrNoRows) {
		return w, false, nil
	}
	if err != nil {
		return w, false, fmt.Errorf("store: read workspace: %w", err)
	}
	w.Folder, w.FolderRef, w.Machine = folder.String, ref.String, machine.String
	if list.String != "" {
		var fs []event.WorkspaceFolderEntry
		if err := json.Unmarshal([]byte(list.String), &fs); err != nil {
			return w, false, fmt.Errorf("store: read workspace folders: %w", err)
		}
		for _, f := range fs {
			w.Folders = append(w.Folders, WorkspaceFolder{Name: ids.FolderName(f.Name), Folder: f.Folder, FolderRef: f.FolderRef})
		}
	} else if w.Folder != "" || w.FolderRef != "" {
		// A workspace with one folder, and every one made before several: a list
		// of one, with no name, as its copy is the folder itself.
		w.Folders = []WorkspaceFolder{{Folder: w.Folder, FolderRef: w.FolderRef}}
	}
	if from.String != "" {
		var f event.WorkspaceFrom
		if err := json.Unmarshal([]byte(from.String), &f); err != nil {
			return w, false, fmt.Errorf("store: read workspace source: %w", err)
		}
		w.From = &f
	}
	w.Sandbox = sandbox != 0
	w.Asked = asked != 0
	w.Mode = modeOf(w.Sandbox, mode.String)
	w.Created = time.Unix(0, created).UTC()
	if err := s.workspaceState(&w); err != nil {
		return w, false, err
	}
	return w, true, nil
}

// workspaceState fills HeadTurn, AppliedTurn and DiscardedAt from the
// workspace's applied state (Applied), the one fold the queue reads too.
func (s *Store) workspaceState(w *Workspace) error {
	a, err := s.Applied(ids.WorkspaceID(w.ID))
	if err != nil {
		return err
	}
	w.HeadTurn, w.AppliedTurn, w.DiscardedAt = a.Head(), a.AppliedTurn, a.DiscardedAt
	w.Closed = a.ClosedAt
	last, found, err := s.lastAction(w.ID)
	if err != nil {
		return err
	}
	if found {
		w.LastAction = &last
	}
	return nil
}

// An outcome of a workspace's action, by its id, and its latest: each one
// read of events_workspace.
const (
	workspaceOutcomeSQL = `SELECT data FROM events WHERE kind IN ('workspace.applied', 'workspace.discarded',
		'workspace.updated', 'workspace.closed', 'workspace.failed')
		AND json_extract(data, '$.workspace') = ? AND json_extract(data, '$.id') = ? ORDER BY seq LIMIT 1`
	lastActionSQL = `SELECT data FROM events WHERE kind IN ('workspace.applied', 'workspace.discarded',
		'workspace.updated', 'workspace.closed', 'workspace.failed')
		AND json_extract(data, '$.workspace') = ? ORDER BY seq DESC LIMIT 1`
)

// WorkspaceOutcome reads the outcome of one apply, discard, update or close
// of the workspace by its event id, the id the route's 202 named. found is
// false while the action has not run (or the id names none of ws's outcomes).
// last_action holds only the newest, so a caller whose action was followed by
// another reads its own here.
func (s *Store) WorkspaceOutcome(ws, id string) (e event.Event, found bool, err error) {
	var data string
	err = s.r.QueryRow(workspaceOutcomeSQL, ws, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, fmt.Errorf("store: read outcome: %w", err)
	}
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		return e, false, fmt.Errorf("store: read outcome: %w", err)
	}
	return e, true, nil
}

// lastAction reads the workspace's newest outcome of an apply, discard, update
// or close (LastAction). A pre-workspace turn.applied is not one: it names a
// session, and its workspace's routes never queued it.
func (s *Store) lastAction(ws string) (e event.Event, found bool, err error) {
	var data string
	err = s.r.QueryRow(lastActionSQL, ws).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, fmt.Errorf("store: read last action: %w", err)
	}
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		return e, false, fmt.Errorf("store: read last action: %w", err)
	}
	return e, true, nil
}

// Workspaces lists every workspace, newest first. Low volume: one read per
// workspace for its apply/discard state.
func (s *Store) Workspaces() ([]Workspace, error) {
	rows, err := s.r.Query(`SELECT json_extract(data, '$.workspace') FROM events
		WHERE kind = ? ORDER BY seq DESC`, string(event.WorkspaceCreated))
	if err != nil {
		return nil, fmt.Errorf("store: list workspaces: %w", err)
	}
	var wsIDs []ids.WorkspaceID
	for rows.Next() {
		var id sql.NullString
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: list workspaces: %w", err)
		}
		if id.String != "" {
			wsIDs = append(wsIDs, ids.WorkspaceID(id.String))
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("store: list workspaces: %w", err)
	}
	rows.Close()
	out := make([]Workspace, 0, len(wsIDs))
	for _, id := range wsIDs {
		w, found, err := s.Workspace(id)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, w)
		}
	}
	return out, nil
}

// CreatedByKey reads the id (at idPath) and request_hash of the noun an
// idempotency key first created: the first event of kind whose idempotency_key
// is key. It is the key-first check a store-backed POST runs before any side
// effect, so a retry does no work. found is false for an empty key or a key no
// event of that kind carries.
func (s *Store) CreatedByKey(kind event.Kind, idPath, key string) (id, hash string, found bool, err error) {
	if key == "" {
		return "", "", false, nil
	}
	var gotID, gotHash sql.NullString
	err = s.r.QueryRow(`SELECT json_extract(data, '`+idPath+`'), json_extract(data, '$.request_hash')
		FROM events WHERE kind = ? AND json_extract(data, '$.idempotency_key') = ? ORDER BY seq LIMIT 1`,
		string(kind), key).Scan(&gotID, &gotHash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("store: created by key: %w", err)
	}
	return gotID.String, gotHash.String, true, nil
}

// WorkspaceOf resolves the workspace a session's turns run in: the workspace
// its session.created or turn.started names, or, for a session migrated from
// before workspaces (no workspace field on its events), the session's own id,
// which the migration records as its workspace. found is false for a session
// the record does not know. It is the single resolver a turn uses to find where
// it runs, so the API and the runner agree with the snapshot's fold.
func (s *Store) WorkspaceOf(session ids.SessionID) (workspace ids.WorkspaceID, found bool, err error) {
	var ws sql.NullString
	err = s.r.QueryRow(`SELECT json_extract(data, '$.workspace') FROM events
		WHERE session = ? AND kind IN ('session.created', 'turn.started')
			AND COALESCE(json_extract(data, '$.workspace'), '') <> '' ORDER BY seq DESC LIMIT 1`, string(session)).Scan(&ws)
	if err == nil {
		return ids.WorkspaceID(ws.String), true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("store: workspace of: %w", err)
	}
	// A session with no workspace field is a migrated one: its workspace is its
	// own id. It is the session only when the record knows the session. This is
	// the one place a session becomes its own workspace id by conversion.
	known, err := s.Known(string(session))
	if err != nil {
		return "", false, err
	}
	if known {
		return ids.WorkspaceID(session), true, nil
	}
	return "", false, nil
}

// SessionWorkspace reads the workspace a session.created bound a session to,
// and its title. found is false when the session has no session.created (a
// session the record knows only through its turns, or an unknown one).
func (s *Store) SessionWorkspace(session string) (workspace, title string, found bool, err error) {
	var ws, t sql.NullString
	err = s.r.QueryRow(`SELECT json_extract(data, '$.workspace'), json_extract(data, '$.title') FROM events
		WHERE kind = ? AND session = ? ORDER BY seq LIMIT 1`, string(event.SessionCreated), session).Scan(&ws, &t)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("store: read session workspace: %w", err)
	}
	return ws.String, t.String, true, nil
}

// SessionReviews reads what a review session reviews, from its
// session.created: the one turn (ReviewsTurn), or the one workspace whose
// unapplied set it reviews (ReviewsWorkspace). Both are empty for any other
// session.
func (s *Store) SessionReviews(session string) (turn, workspace string, err error) {
	var t, w sql.NullString
	err = s.r.QueryRow(`SELECT json_extract(data, '$.reviews_turn'), json_extract(data, '$.reviews_workspace') FROM events
		WHERE kind = ? AND session = ? ORDER BY seq LIMIT 1`, string(event.SessionCreated), session).Scan(&t, &w)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("store: read session reviews: %w", err)
	}
	return t.String, w.String, nil
}

// SessionAsker reads the session that opened session (its session.created
// origin), set when a turn token created the session so only that token's tree
// may start the session's turn. found is false (asker "") when the session has
// no session.created or it was opened by an API key (no asker). It is the
// one source askChecks uses to tell an asked session from any other session in
// the same workspace.
func (s *Store) SessionAsker(session string) (asker string, found bool, err error) {
	var a sql.NullString
	err = s.r.QueryRow(`SELECT json_extract(data, '$.origin.session') FROM events
		WHERE kind = ? AND session = ? ORDER BY seq LIMIT 1`, string(event.SessionCreated), session).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: read session asker: %w", err)
	}
	return a.String, a.String != "", nil
}

// WorkspaceMaker is the session whose turn made workspace id (its
// workspace.created origin), or "" for a workspace the person made, or none.
func (s *Store) WorkspaceMaker(id ids.WorkspaceID) (session string, err error) {
	var m sql.NullString
	err = s.r.QueryRow(`SELECT json_extract(data, '$.origin.session') FROM events
		WHERE kind = ? AND json_extract(data, '$.workspace') = ? ORDER BY seq LIMIT 1`,
		string(event.WorkspaceCreated), string(id)).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: read workspace maker: %w", err)
	}
	return m.String, nil
}

// EnsureDirectWorkspace creates a direct (sandbox false) workspace for a
// session that has none, using the session's own id as its workspace id. It
// is how a gateway or hook session gets its
// workspace at birth: whatever records such a session's first turn creates its
// workspace explicitly, so the one workspace reader never has a missing case
// (his rule, 2026-11-21). Idempotent (AppendOnce under wc_<session>), so a
// later turn of the same session changes nothing.
//
// machine is the connector that owns the folder, so the one workspace record
// carries where a turn runs (folder and machine), the way POST /workspaces
// does, and a multi-runner apply or preview of a direct workspace routes to the
// runner that holds it instead of misrouting on an empty machine. Empty means
// this service's own machine, as it does on every workspace.created.
func (s *Store) EnsureDirectWorkspace(session, folder, folderRef, machine string) error {
	if session == "" {
		return nil
	}
	sb := false
	_, err := s.AppendOnce(event.Event{ID: "wc_" + session, Kind: event.WorkspaceCreated,
		Time: time.Now().UTC(), Workspace: session, Folder: folder, FolderRef: folderRef, Machine: machine, Sandbox: &sb, Mode: ModeDirect})
	return err
}

// workspaceSessionsSQL is every (workspace, session) pair the record binds:
// a session.created or a turn.started that names its workspace. A session of
// no workspace field (from before workspaces) is its own workspace.
const workspaceSessionsSQL = `SELECT DISTINCT COALESCE(NULLIF(json_extract(data, '$.workspace'), ''), session), session FROM events
	WHERE kind IN ('session.created', 'turn.started') AND session <> ''`

// SessionsIn are the sessions of workspace ws, in one read: those whose
// session.created or turn.started names it, and ws itself when the record
// knows a session of that id from before workspaces. A policy's rule on a
// session holds for the workspace that holds it (api, decideWorkspace).
func (s *Store) SessionsIn(ws ids.WorkspaceID) ([]string, error) {
	rows, err := s.r.Query(`SELECT session FROM events WHERE json_extract(data, '$.workspace') = ?1 AND kind IN ('session.created', 'turn.started') AND session <> ''
		UNION SELECT session FROM events WHERE session = ?1 AND kind IN ('session.created', 'turn.started') AND COALESCE(json_extract(data, '$.workspace'), '') = ''
		ORDER BY 1`, string(ws))
	if err != nil {
		return nil, fmt.Errorf("store: read the workspace's sessions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: read the workspace's sessions: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the workspace's sessions: %w", err)
	}
	return out, nil
}

// WorkspaceSessions are the sessions of every workspace, by workspace, in one
// read: what a list of workspaces asks a policy about, once per request.
func (s *Store) WorkspaceSessions() (map[ids.WorkspaceID][]string, error) {
	rows, err := s.r.Query(workspaceSessionsSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read the workspaces' sessions: %w", err)
	}
	defer rows.Close()
	out := map[ids.WorkspaceID][]string{}
	for rows.Next() {
		var ws, session string
		if err := rows.Scan(&ws, &session); err != nil {
			return nil, fmt.Errorf("store: read the workspaces' sessions: %w", err)
		}
		out[ids.WorkspaceID(ws)] = append(out[ids.WorkspaceID(ws)], session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the workspaces' sessions: %w", err)
	}
	return out, nil
}
