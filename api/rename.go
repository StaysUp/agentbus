package api

// PATCH /api/v0/sessions/{id}: name a session. Each rename is a
// session.renamed event, so the earlier names stay in the record; the latest
// names the session in the snapshot (store.Rename). A session is removed by
// DELETE (sessionremove.go).

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/store"
)

// SessionUpdate is the body of PATCH /api/v0/sessions/{id}.
type SessionUpdate struct {
	Title *string `json:"title,omitempty" doc:"The session's new name: 1 to 120 characters on one line. Spaces at either end are dropped. Required."`
}

// Renamed is the answer to PATCH /api/v0/sessions/{id}.
type Renamed struct {
	ID       string `json:"id"`
	Seq      int64  `json:"seq,omitempty" doc:"The seq of the session.renamed stored."`
	Title    string `json:"title,omitempty" doc:"The new name, as stored."`
	OldTitle string `json:"old_title,omitempty" doc:"The name the session had before. Absent when it had none."`
}

const (
	badRename    = "the body must be one JSON object with title"
	titleEmpty   = "title must hold at least one character that is not a space"
	titleTooLong = "title is at most 120 characters"
	titleNotLine = "title is one line: no newline, line separator, tab or other control character"
	// archiveGone: archived and closed left in 0.7.5.
	archiveGone = "archived and closed are gone: DELETE /api/v0/sessions/{id} removes a session, for good, and GET /api/v0/sessions/{id}/made says first what that would end. Nothing was changed"
)

// breaksLine says r ends a line or is a control character. Unicode's line and
// paragraph separators are neither control characters nor allowed.
func breaksLine(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

// PATCH /api/v0/sessions/{id}
func (a *API) updateSession(w http.ResponseWriter, r *http.Request, id string) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, badRename)
		return
	}
	// Before anything is written, so a title sent with it changes nothing.
	if sentField(data, "archived") || sentField(data, "closed") {
		writeError(w, http.StatusGone, archiveGone)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	var body SessionUpdate
	if !decodeObject(r, &body) || body.Title == nil {
		writeError(w, http.StatusBadRequest, badRename)
		return
	}
	t, msg := normalizeTitle(*body.Title)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	known, err := a.cfg.Store.Known(id)
	if err != nil {
		a.internal(w)
		return
	}
	if !known {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	var ev event.Event
	err = a.withLive(r, func() error {
		var err error
		ev, err = a.cfg.Store.Rename(event.Event{ID: newEventID(), Time: a.cfg.Now().UTC(), Session: id, Title: t})
		return err
	})
	if writeRevoked(w, err) {
		return
	}
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, Renamed{ID: id, Seq: ev.Seq, Title: ev.Title, OldTitle: ev.OldTitle})
}

// lifecycle is control's part in the life of sessions' files.
func (a *API) lifecycle() *jobs.Lifecycle {
	return &jobs.Lifecycle{Queue: a.cfg.Queue, Record: a.cfg.Store}
}

// normalizeTitle trims a session title and says what is wrong with it, or ""
// and the trimmed title. POST /api/v0/sessions and PATCH /api/v0/sessions/{id}
// both use it, so a title is validated and stored one way: a whitespace-only
// title is refused, and leading or trailing spaces are dropped (his rule,
// 2026-11-21: share one implementation, do not re-check titles per handler).
func normalizeTitle(raw string) (title, msg string) {
	title = strings.TrimSpace(raw)
	return title, checkTitle(title)
}

// checkTitle says what is wrong with a session's new name, or "".
func checkTitle(t string) string {
	switch {
	case t == "":
		return titleEmpty
	case utf8.RuneCountInString(t) > store.TitleRunes:
		return titleTooLong
	case strings.IndexFunc(t, breaksLine) >= 0:
		return titleNotLine
	}
	return ""
}
