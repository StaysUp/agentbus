package api

// A workspace's changes not applied yet: GET /api/v0/workspaces/{id}/changes.
// It pages the apply's dry run - what POST /api/v0/workspaces/{id}/apply would
// do - from the record. A preview runs on the folder's machine
// (connector.Preview, nothing written) and control stores it as a
// changes.previewed event, the one source; the route serves and pages that
// event. A later request reuses the stored preview until the workspace changes
// or ?fresh=true asks for a new one; an apply always re-checks the folder
// itself, so the safety stays there.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// WorkspaceChangesPage is the answer to GET /api/v0/workspaces/{id}/changes: a
// page of the apply preview, from the record's latest changes.previewed.
type WorkspaceChangesPage struct {
	Workspace           string              `json:"workspace"`
	Isolated            bool                `json:"isolated" doc:"The workspace works in an isolated copy of the person's folder, so its changes reach the folder only by an apply. false: it works in the folder as it is, there is nothing to apply, and why says so."`
	DiscardPreview      bool                `json:"discard_preview,omitempty" doc:"True when this service has a queue and supports POST /api/v0/workspaces/{id}/discard-preview."`
	DiscardPreviewEvent string              `json:"discard_preview_event,omitempty" doc:"Send this id as preview_event to confirm Discard. Present only for a current preview with no pending or unrecorded work. After unrecorded edits, a later turn must capture the copy before a refresh can offer Discard. The discard route checks the revision again before queuing."`
	Unapplied           bool                `json:"unapplied" doc:"An apply would change the person's folder: files or conflicts is not empty. false when every change is applied, when the folder already holds them, or when nothing can be applied (why says why)."`
	Turn                string              `json:"turn,omitempty" doc:"The workspace's latest ended turn with changes: the turn to name on POST /api/v0/workspaces/{id}/apply to apply everything. Also set when it is applied already. Absent when the workspace has none, or its first turn has not ended."`
	Turns               []string            `json:"turns,omitempty" doc:"Every turn whose changes that apply would carry, oldest first."`
	PreviewedAt         *time.Time          `json:"previewed_at,omitempty" doc:"When this preview was taken. A reused preview is as of then, not now; ?fresh=true takes a new one. Absent when there is nothing to preview."`
	Store               string              `json:"store" doc:"The store id."`
	Event               string              `json:"event,omitempty" doc:"The changes.previewed event this page is from; send it back as event to page the same preview."`
	Count               int                 `json:"count" doc:"Every file the apply would write or remove, and every conflict, counted whole; files is a page of them, continued by next_before, or fewer than count with truncated when the stored preview omitted some."`
	Truncated           bool                `json:"truncated,omitempty" doc:"The stored preview kept fewer files than count: they were too many to send, so some are not in the record at all, and count still counts them. This is not paging: a page holding fewer than count is continued by next_before."`
	DiffsCut            bool                `json:"diffs_cut,omitempty" doc:"Some text files have no diff here: all diffs together passed 1 MiB, and the later ones were left out (each marked diff_left_out)."`
	DiffsWhy            string              `json:"diffs_why,omitempty" doc:"Why no file has a diff or line counts here, when the runner could make none: its git, from AgentBus's tools bundle, is missing (a build without the bundle, and no git on PATH). Fixed wording. Each such file is diff_left_out, with added and removed 0."`
	Files               []PreviewFile       `json:"files" doc:"A page of the files the apply would write or remove, and the conflicts, sorted by path, each with its change against the person's folder now."`
	Conflicts           []event.RefusedFile `json:"conflicts" doc:"Each file in the person's folder that is neither as it was at the start of the changes nor already as they leave it, with why: exactly the files that would refuse the apply. Not empty: the apply would write nothing."`
	NextBefore          *int64              `json:"next_before" doc:"The before for the next, earlier page, or null when the page reaches the first file."`
	Stale               bool                `json:"stale,omitempty" doc:"This saved preview is out of date. A request pinned to its event still pages that preview. Ask without event for a new preview when the runner is online."`
	Why                 string              `json:"why,omitempty" doc:"Why nothing can be applied: the workspace does not work in an isolated copy, or it was closed; or, with stale, that the runner is offline."`
}

// PreviewFile is one file of a session changes page.
type PreviewFile struct {
	Path        string  `json:"path"`
	Change      string  `json:"change" doc:"added, modified or deleted, against the person's folder now."`
	Added       int     `json:"added" doc:"Lines the change adds, as git diff --numstat counts them. 0 when no diff could be made."`
	Removed     int     `json:"removed" doc:"Lines the change removes, as git diff --numstat counts them. 0 when no diff could be made."`
	Diff        *string `json:"diff,omitempty" doc:"git's unified diff from the file in the person's folder now to what the apply would write, when both are small text (at most 256 KiB)."`
	DiffLeftOut bool    `json:"diff_left_out,omitempty" doc:"No diff is here, and the content may change: a binary file, a link, a file over 256 KiB, a folder in the way, or past the 1 MiB of all diffs. A change of mode only, whose bytes the folder side found the same, is never diff_left_out."`
	OldMode     string  `json:"old_mode,omitempty" doc:"The file's permission bits in the person's folder now, in octal such as 0644, when the apply changes them; with new_mode. A change of mode only has no diff and is not diff_left_out."`
	NewMode     string  `json:"new_mode,omitempty" doc:"The permission bits the apply leaves, in octal such as 0755, when they change; with old_mode."`
}

// Answers of the changes route, in fixed wording.
const (
	changesNotIsolated = "this workspace works in your folder as it is, not in an isolated copy, so its changes are already there: there is nothing to apply"
	changesSlow        = "the folder's machine did not answer in time, so no preview was made; nothing was written: ask again"
	changesFailed      = "the preview could not be made; nothing was written"
	changesStale       = "the workspace changed after this preview was taken, so it is not current: ?fresh=true takes a new one, which needs the folder's machine online"
)

// GET /api/v0/workspaces/<id>/changes: what applying the workspace's changes
// would do to the person's folder now. id is the workspace, so the preview
// event, the reuse gate and the page are all keyed by the workspace id.
func (a *API) workspaceChanges(w http.ResponseWriter, r *http.Request, id string) {
	before, limit, ok := pageParams(w, r)
	if !ok {
		return
	}
	// Validate the id is a real workspace, so a session id (or any other) cannot
	// probe a workspace's copy; the sandbox mode comes from the same record.
	ws := ids.WorkspaceID(id)
	wsp, found, err := a.cfg.Store.Workspace(ws)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such workspace")
		return
	}
	sandbox := wsp.Sandbox
	if wsp.From != nil {
		// Its changes are never applied, so there is no apply to preview.
		a.writeChangesPage(w, WorkspaceChangesPage{Workspace: id, Isolated: true, Store: a.cfg.Store.ID(),
			Files: []PreviewFile{}, Conflicts: []event.RefusedFile{}, Why: forkNotApplied})
		return
	}
	q := r.URL.Query()
	// Paging a preview already served: read the pinned event and page it, so
	// every page is of the same snapshot even if the folder changes meanwhile.
	if pin := q.Get("event"); pin != "" {
		e, found, err := a.cfg.Store.PreviewByID(id, pin)
		if err != nil {
			a.internal(w)
			return
		}
		if !found || e.Previewed == nil {
			writeError(w, http.StatusNotFound, "no such preview; ask again without event")
			return
		}
		// A pinned page carries the same stale status as the first: if the
		// session has moved off this preview's cursor (or was closed), every
		// page of it is out of date, not only the first.
		status, err := a.previewStatus(ws, e.Previewed)
		if err != nil {
			a.internal(w)
			return
		}
		a.writePreviewPage(w, id, e, before, limit, status)
		return
	}
	// Fast path: reuse the session's latest preview, without taking the gate,
	// when it is already current.
	if a.servedCurrent(w, r, id, ws, before, limit) {
		return
	}
	// Otherwise take the session's preview gate, so GETs that arrive together
	// run one preview, not several racing to store: wait for any in-flight one,
	// then reuse its result or run a preview. A ?fresh GET reuses nothing, so it
	// runs its own once the in-flight one is done. One deadline covers the wait
	// and the run together -- the same budget the await uses -- so a line of
	// waiters cannot each add a full await; it is passed on to runPreview.
	wait := a.cfg.TurnWait
	if wait == 0 {
		wait = DefaultTurnWait
	}
	ctx, cancel := context.WithTimeout(r.Context(), wait)
	defer cancel()
	leave, ok := a.previews.enter(ctx, id)
	if !ok {
		// Timed out waiting for the gate, revoked in flight, or the client
		// went away.
		switch {
		case ctx.Err() == context.DeadlineExceeded:
			writeError(w, http.StatusGatewayTimeout, changesSlow)
		case a.revoked(r):
			writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
		}
		return
	}
	defer leave()
	r = r.WithContext(ctx)
	if a.servedCurrent(w, r, id, ws, before, limit) {
		return
	}
	a.runPreview(w, r, id, ws, sandbox, before, limit)
}

// servedCurrent serves the session's latest stored preview when it may be
// reused -- the request is not ?fresh, and the stored preview still matches
// the workspace -- and returns true. It returns false when a preview must be run;
// on an internal error it writes the error and returns true, the request done.
func (a *API) servedCurrent(w http.ResponseWriter, r *http.Request, id string, ws ids.WorkspaceID, before int64, limit int) bool {
	if r.URL.Query().Get("fresh") == "true" {
		return false
	}
	e, _, found, err := a.cfg.Store.LatestPreview(id)
	if err != nil {
		a.internal(w)
		return true
	}
	if !found || e.Previewed == nil {
		return false
	}
	status, err := a.previewStatus(ws, e.Previewed)
	if err != nil {
		a.internal(w)
		return true
	}
	if status.Stale {
		return false
	}
	a.writePreviewPage(w, id, e, before, limit, status)
	return true
}

// previewStatus checks both the saved apply plan and whether the copy
// holds work outside that plan. Pinned, cached and fresh pages all use it.
func (a *API) previewStatus(ws ids.WorkspaceID, p *event.Previewed) (queue.PreviewStatus, error) {
	if a.sessionClosed(ws) {
		return queue.PreviewStatus{Stale: true}, nil
	}
	if a.cfg.Queue == nil {
		return queue.PreviewStatus{}, nil
	}
	// A preview stored by an older service cannot be used for guarded Discard.
	if p.WorkEnd == nil {
		return queue.PreviewStatus{Stale: true}, nil
	}
	saved := queue.PreviewCursor{Turn: p.Turn, Applies: p.Applies, WorkEnd: *p.WorkEnd}
	return a.cfg.Queue.CheckPreview(queue.DefaultTeam, ws, saved)
}

// sessionClosed says the session's workspace copy is gone, so any stored preview
// of it is stale. Workspace Close is in the record; permanent session closes
// from older builds are still held by the queue.
func (a *API) sessionClosed(ws ids.WorkspaceID) bool {
	if a.cfg.Store != nil {
		w, ok, err := a.cfg.Store.Workspace(ws)
		if err == nil && ok && w.Closed != nil {
			return true
		}
	}
	if a.cfg.Queue == nil {
		return false
	}
	w, ok, err := a.cfg.Queue.Workspace(queue.DefaultTeam, ws)
	return err == nil && ok && w.Closed != nil
}

// runPreview runs a fresh dry run, stores it as a changes.previewed event,
// and pages it. A session with nothing to apply answers without an event;
// only a real preview is stored.
func (a *API) runPreview(w http.ResponseWriter, r *http.Request, id string, ws ids.WorkspaceID, sandbox bool, before int64, limit int) {
	out := WorkspaceChangesPage{Workspace: id, Isolated: true, Store: a.cfg.Store.ID(),
		Files: []PreviewFile{}, Conflicts: []event.RefusedFile{}}
	if a.cfg.Queue == nil {
		a.changesWithoutQueue(w, id, sandbox)
		return
	}
	// Preview the workspace's changes. The stored preview is keyed by the
	// workspace id (the route's id), the one id its sessions share.
	job, cursor, err := a.cfg.Queue.PreviewBy(queue.DefaultTeam, ws, callerOf(r).actor())
	out.Turn = cursor.Turn
	switch {
	case writeRevoked(w, err):
		return
	case errors.Is(err, queue.ErrNotFound):
		a.changesWithoutQueue(w, id, sandbox)
		return
	case errors.Is(err, queue.ErrNotIsolated):
		out.Isolated, out.Why = false, changesNotIsolated
		a.writeChangesPage(w, out)
		return
	case errors.Is(err, queue.ErrNotApplicable):
		out.Why = applyNotApplicable
		a.writeChangesPage(w, out)
		return
	case errors.Is(err, queue.ErrSessionClosed):
		out.Isolated, out.Why = false, applySessionClosed
		a.writeChangesPage(w, out)
		return
	case errors.Is(err, queue.ErrAllApplied):
		a.writeChangesPage(w, out)
		return
	case errors.Is(err, queue.ErrNoCopyYet):
		// The first turn has not recorded its copy yet. The workspace's sandbox
		// is the one switch: a sandbox workspace is isolated while its first turn
		// runs (the copy is coming), a direct one is not (his rule, 2026-11-21).
		if !sandbox {
			out.Isolated, out.Why = false, changesNotIsolated
		}
		a.writeChangesPage(w, out)
		return
	case errors.Is(err, queue.ErrApplyBusy):
		writeError(w, http.StatusConflict, applyBusy)
		return
	case errors.Is(err, queue.ErrUpdateInTurn):
		writeError(w, http.StatusConflict, applyUpdateInTurn)
		return
	case errors.Is(err, queue.ErrTurnNotEnded):
		// Nothing in the record to apply, but a turn has not ended: its
		// changes are not ready, which is not nothing.
		writeError(w, http.StatusConflict, applyTurnNotEnded)
		return
	case errors.Is(err, queue.ErrMachineOffline):
		// The runner is offline, so a fresh preview cannot run. Serve the last
		// stored preview rather than nothing, marked stale only when the
		// session has moved off it (otherwise it is still current); only when
		// there is none to serve is this a 503.
		if se, _, found, serr := a.cfg.Store.LatestPreview(id); serr == nil && found && se.Previewed != nil {
			status, serr := a.previewStatus(ws, se.Previewed)
			if serr != nil {
				a.internal(w)
				return
			}
			a.writePreviewPage(w, id, se, before, limit, status)
			return
		}
		writeError(w, http.StatusServiceUnavailable, applyOffline)
		return
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many turns and applies are waiting; retry later")
		return
	case err != nil:
		a.internal(w)
		return
	}
	j, err := a.awaitEnd(r.Context(), job)
	if err != nil || j.Ended == nil {
		// Nobody will read it: a preview not ended is stopped, so it does
		// not take a folder place for nothing.
		_, _ = a.cfg.Queue.Cancel(queue.DefaultTeam, job.ID)
		switch {
		case errors.Is(r.Context().Err(), context.Canceled):
			if a.revoked(r) {
				writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
			}
			// Otherwise the client went away; there is nothing to answer.
		case err != nil && !errors.Is(err, context.DeadlineExceeded):
			a.internal(w)
		default:
			// The await's deadline (its own or the request's budget) passed.
			writeError(w, http.StatusGatewayTimeout, changesSlow)
		}
		return
	}
	// The preview job goes once read; store its result as the record's one
	// source, then page from it.
	defer func() { _ = a.cfg.Queue.DropPreview(queue.DefaultTeam, job.ID) }()
	res, _ := queue.ReadResult(j.Result)
	p := res.Preview
	if j.State != queue.Finished || p == nil {
		if j.Reason == queue.ReasonRevoked {
			writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
			return
		}
		msg := res.Refused
		if msg == "" {
			msg = changesFailed
		}
		writeError(w, http.StatusConflict, msg)
		return
	}
	// The route reuses the preview only while the recorded workspace revision
	// still holds. It is keyed by the WORKSPACE: keeping the session field
	// empty keeps the workspace id out of the session namespace.
	e := event.Event{Kind: event.ChangesPreviewed, Workspace: id, Previewed: previewedFrom(cursor, j.Links.AppliesTurns, p)}
	e.ID, e.Time = newEventID(), a.cfg.Now().UTC()
	if err := a.withLive(r, func() error {
		_, _, err := a.cfg.Store.Append(e)
		return err
	}); writeRevoked(w, err) {
		return
	} else if err != nil {
		a.internal(w)
		return
	}
	// Running the preview took time; if the session moved off its cursor while
	// it ran, it is already out of date, so it is served with that said.
	status, err := a.previewStatus(ws, e.Previewed)
	if err != nil {
		a.internal(w)
		return
	}
	a.writePreviewPage(w, id, e, before, limit, status)
}

// previewedFrom turns a preview job's result into the stored event's payload.
func previewedFrom(cursor queue.PreviewCursor, turns []string, p *queue.PreviewResult) *event.Previewed {
	pv := &event.Previewed{WorkEnd: &cursor.WorkEnd, Applies: cursor.Applies, Turn: cursor.Turn, Turns: turns, Count: p.Count, Truncated: p.Truncated, DiffsCut: p.DiffsCut,
		DiffsWhy: p.DiffsWhy, Files: make([]event.PreviewedFile, 0, len(p.Files))}
	for _, f := range p.Files {
		pv.Files = append(pv.Files, event.PreviewedFile{Path: f.Path, Change: f.Change, Added: f.Added, Removed: f.Removed,
			Diff: f.Diff, DiffLeftOut: f.DiffLeftOut, OldMode: f.OldMode, NewMode: f.NewMode})
	}
	for _, c := range p.Conflicts {
		pv.Conflicts = append(pv.Conflicts, event.RefusedFile{Path: c.Path, Why: c.Why, Markers: c.Markers})
	}
	return pv
}

// writePreviewPage pages a stored changes.previewed event's file list. key is
// the workspace id the preview is of (the page's workspace field).
func (a *API) writePreviewPage(w http.ResponseWriter, key string, e event.Event, before int64, limit int, status queue.PreviewStatus) {
	p := e.Previewed
	window, next := pageBefore(p.Files, before, limit)
	files := make([]PreviewFile, 0, len(window))
	for _, f := range window {
		files = append(files, PreviewFile{Path: f.Path, Change: f.Change, Added: f.Added, Removed: f.Removed,
			Diff: f.Diff, DiffLeftOut: f.DiffLeftOut, OldMode: f.OldMode, NewMode: f.NewMode})
	}
	conflicts := p.Conflicts
	if conflicts == nil {
		conflicts = []event.RefusedFile{}
	}
	at := e.Time
	why := ""
	if status.Stale {
		why = changesStale
	}
	discardEvent := ""
	if status.CanDiscard {
		discardEvent = e.ID
	}
	a.writeChangesPage(w, WorkspaceChangesPage{Workspace: key, Isolated: true, DiscardPreviewEvent: discardEvent,
		Unapplied: p.Count > 0 || len(conflicts) > 0, Turn: p.Turn, Turns: p.Turns, PreviewedAt: &at,
		Store: a.cfg.Store.ID(), Event: e.ID, Count: p.Count, Truncated: p.Truncated, DiffsCut: p.DiffsCut,
		DiffsWhy: p.DiffsWhy, Files: files, Conflicts: conflicts, NextBefore: next, Stale: status.Stale, Why: why})
}

func (a *API) writeChangesPage(w http.ResponseWriter, page WorkspaceChangesPage) {
	page.DiscardPreview = a.cfg.Queue != nil
	writeJSON(w, http.StatusOK, page)
}

// workspaceOf is the workspace a session's turns run in, and whether the record
// knows the id as a session at all. It is the ONE door from a session id to a
// workspace id: store.WorkspaceOf (which gives a migrated session its own id as
// its workspace), then, for a session the store does not yet know but whose
// turn the queue holds, queue.SessionWorkspace. found is false only for an id
// neither knows as a session -- a workspace id among them -- and the caller
// answers 404, never a raw cast that would let a workspace id masquerade as a
// session and probe its own copy row.
func (a *API) workspaceOf(session string) (ids.WorkspaceID, bool, error) {
	ws, found, err := a.cfg.Store.WorkspaceOf(ids.SessionID(session))
	if err != nil || found {
		return ws, found, err
	}
	if a.cfg.Queue == nil {
		return "", false, nil
	}
	return a.cfg.Queue.SessionWorkspace(queue.DefaultTeam, ids.SessionID(session))
}

// requireSession resolves session to its workspace and writes 404 ("no such
// session") or 500 when it cannot, so session routes share one existence gate.
func (a *API) requireSession(w http.ResponseWriter, session string) (ids.WorkspaceID, bool) {
	ws, found, err := a.workspaceOf(session)
	if err != nil {
		a.internal(w)
		return "", false
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such session")
		return "", false
	}
	return ws, true
}

// changesWithoutQueue answers for a workspace the queue holds no copy row for
// yet: before its first turn ends, or one that works in the folder as it is (a
// hook or gateway workspace). The workspace's sandbox is the one switch -- a
// sandbox workspace is isolated with nothing unapplied yet, a direct one is not
// -- so the route reads ws.Sandbox (his rule, 2026-11-21). The caller
// validated the workspace exists.
func (a *API) changesWithoutQueue(w http.ResponseWriter, ws string, sandbox bool) {
	out := WorkspaceChangesPage{Workspace: ws, Isolated: sandbox, Store: a.cfg.Store.ID(),
		Files: []PreviewFile{}, Conflicts: []event.RefusedFile{}}
	if !sandbox {
		out.Why = changesNotIsolated
	}
	a.writeChangesPage(w, out)
}
