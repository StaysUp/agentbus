package api

// POST /api/v0/ons, GET /api/v0/ons and DELETE /api/v0/ons/{id}: register,
// list and remove an on, the standing instruction "when this event happens, do
// this" (queue/watchon.go). The public on watches an event kind on the record
// with a filter: for now turn.completed, filtered by session, so every turn of
// that session that ends from now on has its reply delivered to a session as
// that session's next turn. ask_agent and review_turn compose it themselves
// (apps.go). The on over one turn, and POST /api/v0/turns' delivery, were
// removed in 0.6.8 (ARCHITECTURE, "no shortcuts in the API"): both answer 410.
//
// The caller's token decides what it may do. A turn token may register an on
// whose watched session and target session are both in its reach
// (inAuthority), its own session as the target when it names none; it may
// remove an on its own turn made or one that delivers to a session it may
// read, and it lists those same ons (agentOn). Registering an on is free;
// each turn it delivers counts as work its maker asked for (queue/asked.go). An API key may register an on
// over any session, naming the session to deliver to, and list and remove any.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// OnRequest is the body of POST /api/v0/ons.
type OnRequest struct {
	Event   string    `json:"event" doc:"The event to react to. turn.completed: a turn ended, however it ended. Required."`
	Filter  *OnFilter `json:"filter" doc:"Which events it reacts to. Required: filter.session."`
	Report  string    `json:"report,omitempty" doc:"When it delivers. done (the default): once the watched session's work is done, the reply of its latest turn, held until that session has nothing of its own in flight (a turn queued or running, a result delivered into it and not yet read, an ask, review or command it started that has not come back); a turn that fails or is stopped with nothing in flight is delivered too. every: each turn's reply as the turn ends."`
	Session string    `json:"session,omitempty" doc:"The session each reply is delivered to as its next turn. An API key must set it. A turn token may name any session it may read, and its own is used when it leaves this out. It may not be the watched session, nor one whose replies already reach the watched session through other ons (409): that would deliver in a circle."`
	// IdempotencyKey is the same mechanism POST /api/v0/turns takes: a key
	// already used returns the on it made, so a retry does not add a second.
	IdempotencyKey string `json:"idempotency_key,omitempty" doc:"An optional idempotency key, as POST /api/v0/turns takes: the same key with the same fields returns the same on; with other fields it is 409."`
}

// OnFilter narrows an on's event.
type OnFilter struct {
	Session string `json:"session" doc:"The session whose turns it watches. A turn token may name any session it may read, its own too."`
}

// OnView is a registered on, as the API shows it. The queue's job id stays out.
type OnView struct {
	ID     string    `json:"id" doc:"The on's id (on_...), to remove it with DELETE /api/v0/ons/{id}."`
	Event  string    `json:"event" doc:"The event it reacts to: turn.completed, or command.ended for a command an agent handed to AgentBus through POST /api/v0/commands before that route was removed."`
	Filter *OnFilter `json:"filter,omitempty" doc:"For an on over a session: the session whose turns it watches. It stays until it is removed."`
	Turn   string    `json:"turn,omitempty" doc:"For an on over one turn or command, which control registers itself (a command's delivery, or an on made before 0.6.8): the turn it watches, or for command.ended the command (c_...). It goes once it fires."`
	// Session is where the on delivers, for both shapes.
	Session string `json:"session" doc:"The session its action delivers to."`
	Report  string `json:"report,omitempty" doc:"For an on over a session, when it delivers: done (once the watched session's work is done, its latest turn's reply) or every (each turn's reply)."`
	// By is who registered it, as the queue's Maker names it.
	By *OnMaker `json:"by,omitempty" doc:"The turn whose token registered the on, and that turn's session. Absent for an on an API key registered."`
}

// OnMaker is the turn that registered an on.
type OnMaker struct {
	Session string `json:"session" doc:"The registering turn's session."`
	Turn    string `json:"turn" doc:"The registering turn."`
}

// OnList is the reply of GET /api/v0/ons.
type OnList struct {
	Ons []OnView `json:"ons" doc:"The ons waiting to react, oldest first. Empty when none."`
}

// onView is on as the API shows it.
func onView(on queue.On) OnView {
	v := OnView{ID: on.ID, Event: on.Event, Turn: on.Subject, Session: on.Session, Report: on.Report}
	if on.Filter.Session != "" {
		v.Filter = &OnFilter{Session: on.Filter.Session}
	}
	if on.Maker.Turn != "" {
		v.By = &OnMaker{Session: on.Maker.Session, Turn: on.Maker.Turn}
	}
	return v
}

const (
	turnOnRemoveRefused = "a turn token may remove only an on its own turn registered or one that delivers to a session it may read"
	// onTurnGone and deliveryGone answer the forms removed in 0.6.8.
	onTurnGone    = "an on over one turn was removed in 0.6.8: register an on over the turn's session instead, {\"event\":\"turn.completed\",\"filter\":{\"session\":\"<session>\"},\"report\":\"every\"}, which delivers the reply of each of its turns that ends from now on (leave report out to hear once, when the session's work is done)"
	deliveryGone  = "delivery was removed in 0.6.8: first register an on over the session (POST /api/v0/ons {\"event\":\"turn.completed\",\"filter\":{\"session\":\"<session>\"}}), then start the turn without delivery"
	onOtherReport = "an on over this session already delivers to that session with another report (GET /api/v0/ons); remove it first"
	onCircle      = "this on would deliver in a circle: replies to the session it delivers to already reach the session it watches, through other ons (GET /api/v0/ons); remove one of them first"
)

// sentField says the JSON object data has a top-level field name.
func sentField(data []byte, name string) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return false
	}
	_, ok := m[name]
	return ok
}

// POST /api/v0/ons
func (a *API) registerOn(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Queue == nil || a.cfg.Store == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the body must be a JSON object with an event and a filter")
		return
	}
	if sentField(data, "turn") {
		writeError(w, http.StatusGone, onTurnGone)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	var body OnRequest
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, "the body must be a JSON object with an event and a filter")
		return
	}
	if body.Event != queue.OnTurnCompleted {
		writeError(w, http.StatusBadRequest, "event is required: turn.completed is the event an on may watch")
		return
	}
	if body.Filter == nil || !sessionID.MatchString(body.Filter.Session) {
		writeError(w, http.StatusBadRequest, "filter.session is required: the session whose turns it watches")
		return
	}
	if body.Report != "" && body.Report != queue.OnReportDone && body.Report != queue.OnReportEvery {
		writeError(w, http.StatusBadRequest, "report must be done or every")
		return
	}
	if body.Session != "" && !sessionID.MatchString(body.Session) {
		writeError(w, http.StatusBadRequest, "session must match "+sessionID.String())
		return
	}
	// The same key validator as POST /turns (his call, 2026-11-19): a key with a
	// '/' is refused here too, so no caller can land on an internal delivery/
	// result/ or apply/ key and collide with work the core registers itself.
	if msg := checkIdempotencyKey(body.IdempotencyKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	c := callerOf(r)
	to, maker, held, ok := c.limits.watch(a, w, &body)
	if !ok {
		return
	}
	// An on a key registers is made by that key: what it delivers is made
	// by it too, and goes with it when it is revoked (queue.Live).
	if maker.Turn == "" {
		maker.Key = c.Acts
	}
	// The on reads the session it watches and writes into the one it
	// delivers to: the caller's policy decides registerOn on both.
	if !c.decideIn(a, w, "registerOn", body.Filter.Session) || !c.decideIn(a, w, "registerOn", to) {
		return
	}
	// Both sessions must exist, whoever asks: a session the record does not
	// hold would make an on that can never fire, or never deliver.
	for _, s := range []string{body.Filter.Session, to} {
		switch _, found, err := a.workspaceOf(s); {
		case err != nil:
			a.internal(w)
			return
		case !found:
			writeError(w, http.StatusNotFound, "no such session: "+s)
			return
		}
	}
	// The delivered turns are held to the caps of the turn that made the on,
	// its cost cap among them; an API key's are held to none.
	var budget *queue.Limits
	if held {
		lim := queueLimits(c.rules)
		budget = &lim
	}
	on, err := a.cfg.Queue.RegisterWatchOn(queue.DefaultTeam, body.Event, queue.OnFilter{Session: body.Filter.Session}, to, body.Report, body.IdempotencyKey, maker, budget, a.cfg.Store.Last())
	switch {
	case writeRevoked(w, err):
		return
	case errors.Is(err, queue.ErrCycle):
		writeError(w, http.StatusConflict, onCircle)
		return
	case errors.Is(err, queue.ErrOtherReport):
		writeError(w, http.StatusConflict, onOtherReport)
		return
	case errors.Is(err, queue.ErrKeyConflict):
		writeError(w, http.StatusConflict, "idempotency_key was already used to register an on with other fields; send a new key")
		return
	case err != nil:
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusCreated, onView(on))
}

// reportToOpener registers the on over a session a turn opened that delivers
// each of its turns' ends to the opening turn's session: the one rule for who
// hears a session's turns end (his call, 2026-11-30). It is a process's
// parent, set at fork: whatever later starts a turn there (an ask, a follow-up
// POST /api/v0/turns, a result AgentBus delivers into it), the opener hears
// each end, once, and nothing else registers it. A session an API key
// opens reports nowhere new: the person watches it. The on is the opening
// turn's, as POST /api/v0/ons would make it: its maker is that turn, its
// delivered turns are held to that turn's caps, and that turn may remove it.
// Its key is the session's, so a retried POST /api/v0/sessions makes no second
// on, and does not make again one the opener removed.
//
// report is the opener's choice of when it hears (SessionRequest.Report):
// done, the default, once the session's work is done; every, each turn; none,
// never, so no on is made and the opener reads the record or registers its own.
//
// Prior art (_references/): Temporal records a child's parent when the child
// starts, and its close reports to that parent (service/history,
// transfer_queue_active_task_executor.go, RecordChildExecutionCompleted).
// Linux sets a process's parent at fork, and its exit sends SIGCHLD there for
// wait (kernel/exit.c, do_notify_parent). Kubernetes' Job controller hears its
// pods end through their ownerReferences, set when it makes them.
func (a *API) reportToOpener(session, report string, c *caller, opener *event.Origin) error {
	if opener == nil || report == ReportNone {
		return nil
	}
	return a.reportBack(session, report, "session/"+session, c, opener)
}

// reportToAsker is the same on for a turn token's turn into a session its
// own session did not open: whoever asks hears, whoever made the session
// (his rule, with gap b26f4f7 of 2026-12-12: turns asked into sessions made
// by another hand ended unheard). The tree rule (inBranch) lets a turn ask
// into a session below the ones its session opened, so the asker can be
// neither the opener nor anyone the opener reports to. It hears with report
// done, the default of POST /api/v0/sessions. The opener's on was made at the
// open, with the report it chose (none too), so its own later turns there add
// nothing; nor does a turn into its own session. Its key names the session
// and the asker, so one asker's many turns make one on, and once the asker
// removes that on it is not made again. A live on the asker made itself,
// reporting every, is kept as it is and binds no key, so after the asker
// removes it, its next ask makes this one.
func (a *API) reportToAsker(session string, c *caller) error {
	asker := c.origin()
	if asker == nil || asker.Session == session {
		return nil
	}
	opener, _, err := a.cfg.Store.SessionAsker(session)
	if err != nil || opener == asker.Session {
		return err
	}
	err = a.reportBack(session, queue.OnReportDone, "asked/"+session+"/"+asker.Session, c, asker)
	if errors.Is(err, queue.ErrOtherReport) {
		return nil
	}
	return err
}

// reportBack registers the on over session that delivers its turns' ends to
// asker's session, made by asker's turn and held to its caps, under key.
func (a *API) reportBack(session, report, key string, c *caller, asker *event.Origin) error {
	if a.cfg.Queue == nil {
		return nil
	}
	o := a.reportBackOn(session, report, key, c, asker)
	_, err := a.cfg.Queue.RegisterWatchOn(queue.DefaultTeam, o.Event, o.Filter, o.To, o.Report, o.Key, o.Maker, o.Budget, o.From)
	if errors.Is(err, queue.ErrKeyConflict) {
		// The session's on is already there with another report: one made
		// before 0.6.11, which reports every turn. A retry keeps it.
		return nil
	}
	if errors.Is(err, queue.ErrCycle) {
		// Ons already make the asker's results reach this session (for a
		// session just opened, only on a retry): an on back would deliver in
		// a circle, and the record keeps none.
		return nil
	}
	return err
}

// reportBackOn is reportBack's on, as the queue writes it: by
// RegisterWatchOn, or in a first turn's job write (firstTurn).
func (a *API) reportBackOn(session, report, key string, c *caller, asker *event.Origin) queue.WatchOnRequest {
	lim := queueLimits(c.rules)
	return queue.WatchOnRequest{Event: queue.OnTurnCompleted, Filter: queue.OnFilter{Session: session}, To: asker.Session, Report: report,
		Key: key, Maker: queue.Maker{Session: asker.Session, Turn: asker.Turn}, Budget: &lim, From: a.cfg.Store.Last()}
}

// GET /api/v0/ons: the ons still waiting to react, oldest first, the ones the
// caller may remove: every one for an API key; for a turn token, agentOn's,
// the rule of DELETE /api/v0/ons/{id}. Control's own ons over the record (the
// put-away) are not listed: no caller registers or removes them.
func (a *API) listOns(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	session, sent, ok := sessionQuery(w, r)
	if !ok {
		return
	}
	out := OnList{Ons: []OnView{}}
	if a.cfg.Queue == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	ons, err := a.cfg.Queue.ListOns(queue.DefaultTeam)
	if err != nil {
		a.internal(w)
		return
	}
	c := callerOf(r)
	every := c.everywhere()
	for _, on := range ons {
		if !queue.Delivers(on.Event) || sent && on.Session != session {
			continue
		}
		// Each on is asked of the caller's policy, by the session it
		// delivers to and the session it watches: both must be readable.
		// An on over one turn (Turn, no Filter) is asked by the session it
		// delivers to only, and that is enough: nothing makes one now
		// (queue.RegisterOn and a create's Delivery have no caller but tests;
		// one left in a database was recorded with the turn its asker
		// started), and neither its view nor its removal holds the watched
		// turn's result: the view names the turn's id, and the reply lands
		// only in the session it delivers to, asked here.
		if !c.keepsIn("listOns", on.Session) ||
			on.Filter.Session != "" && !c.keepsIn("listOns", on.Filter.Session) {
			continue
		}
		if !every {
			in, err := a.agentOn(c.Grant, on)
			if err != nil {
				a.internal(w)
				return
			}
			if !in {
				continue
			}
		}
		out.Ons = append(out.Ons, onView(on))
	}
	writeJSON(w, http.StatusOK, out)
}

// DELETE /api/v0/ons/{id}
func (a *API) removeOn(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noOn)
		return
	}
	c := callerOf(r)
	// Removing an on changes what is delivered to its session: the caller's
	// policy decides removeOn on the session it delivers to and the one it
	// watches. One it cannot find is the queue's 404 below.
	if on, err := a.cfg.Queue.GetOn(queue.DefaultTeam, id); err == nil {
		if !c.decideIn(a, w, "removeOn", on.Session) ||
			on.Filter.Session != "" && !c.decideIn(a, w, "removeOn", on.Filter.Session) {
			return
		}
	} else if !errors.Is(err, queue.ErrNotFound) {
		a.internal(w)
		return
	}
	if !c.limits.removeOn(a, w, id) {
		return
	}
	switch err := a.cfg.Queue.RemoveOnBy(queue.DefaultTeam, id, callerRef(r)); {
	case writeRevoked(w, err):
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, noOn)
	case err != nil:
		a.internal(w)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

const noOn = "no such on"
