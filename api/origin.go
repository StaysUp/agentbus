package api

// Where work came from: a turn's and a session's origin, the from of a turn's events, and
// the session that opened another. They name a session, a turn, an agent and a run that may
// be another key's, in a row or an event the caller reads for itself: a session it sees may
// hold the result of work it does not. Here is the one rule for them all: what the caller
// does not see is left out, and the kind of origin stays. What the turn was told in its
// prompt is the session's content, and is read with it.

import (
	"reflect"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

var originType, callerType = reflect.TypeFor[*event.Origin](), reflect.TypeFor[*event.Caller]()

// hidesWork says the caller does not see session, or, when it is not said, the one turn is
// of, and so may not be told of them in a row or an event of session in. A line that
// refuses a read of a thing it sees hides nothing here: that is answered 403, not as what is
// not there. A turn is told all of its own session: AgentBus told it as it was asked.
func (r *eventReader) hidesWork(session, turn, in string) bool {
	if r.all || session == "" && turn == "" || in != "" && r.c.Turn != "" && in == r.c.Session {
		return false
	}
	if session == "" {
		session = r.sessionOf(turn)
	}
	return session == "" || !r.c.sees(r.c.session(session))
}

// hidesRun says the caller does not see run. To see its automation is not enough: a run is
// of who started it (sight.run).
func (r *eventReader) hidesRun(run string) bool {
	if r.all || run == "" {
		return false
	}
	of := r.start(run)
	return of == nil || !r.c.sees(r.c.run(of))
}

// originTold is o as the caller is told it in session in, o itself when it may be told all.
func (r *eventReader) originTold(o *event.Origin, in string) *event.Origin {
	if o == nil || r.all {
		return o
	}
	t := *o
	if r.hidesWork(o.Session, o.Turn, in) {
		t.Session, t.Turn, t.ReplyTo = "", "", ""
		if o.Agent != "" && !r.agent(ids.AgentID(o.Agent)) {
			t.Agent = ""
		}
	}
	if o.MadeIn != "" && r.hidesWork(o.MadeIn, "", in) {
		t.MadeIn = ""
	}
	if r.hidesRun(o.Run) {
		t.Automation, t.Run, t.Step, t.Title = "", "", "", ""
	}
	if t == *o {
		return o
	}
	return &t
}

// callerTold is who sent a turn's message, alike. Its key is asked by hideKeys.
func (r *eventReader) callerTold(c *event.Caller, in string) *event.Caller {
	if c == nil || c.Kind != event.CallerAgent || !r.hidesWork("", string(c.Turn), in) {
		return c
	}
	t := *c
	t.Turn = ""
	if c.ID != "" && !r.agent(ids.AgentID(c.ID)) {
		t.ID = ""
	}
	return &t
}

// hideOrigin is originTold and callerTold of field in of an event or a view, in place;
// r.sent says what changed. false for a field of another type.
func (r *eventReader) hideOrigin(f reflect.StructField, v reflect.Value, at string) bool {
	switch f.Type {
	case originType:
		if o := v.Interface().(*event.Origin); o != nil {
			if t := r.originTold(o, r.in); t != o {
				v.Set(reflect.ValueOf(t))
				r.sent[at+jsonName(f)] = t
			}
		}
	case callerType:
		if c := v.Interface().(*event.Caller); c != nil {
			if t := r.callerTold(c, r.in); t != c {
				v.Set(reflect.ValueOf(t))
				r.sent[at+jsonName(f)] = t
			}
		}
	default:
		return false
	}
	return true
}

// originRow is where a row of session holds where its work came from.
type originRow struct {
	session  string
	origin   **event.Origin
	key      *string // the idempotency key of a turn, which AgentBus makes of the ids in origin
	openedBy *string // of a session
}

func originsOf(turns []Turn) (out []originRow) {
	for i := range turns {
		t := &turns[i]
		out = append(out, originRow{session: t.Session, origin: &t.Origin, key: &t.IdempotencyKey})
	}
	return out
}

func originsOfSessions(rows []*Session) (out []originRow) {
	for _, s := range rows {
		out = append(out, originRow{session: s.ID, origin: &s.Origin, openedBy: &s.OpenedBy})
	}
	return out
}

// withOrigins tells c where the work of each row came from, and the title of the
// automation each origin names, by its run, in one read. Each is copied first: what was
// read may be kept.
func (a *API) withOrigins(c *caller, rows []originRow) error {
	var runs []string
	for _, w := range rows {
		if o := *w.origin; o != nil && o.Run != "" {
			runs = append(runs, o.Run)
		}
	}
	titles, err := a.cfg.Store.RunTitles(runs)
	if err != nil {
		return err
	}
	see := a.seenBy(c)
	for _, w := range rows {
		if w.openedBy != nil && *w.openedBy != "" && see.hidesWork(*w.openedBy, "", w.session) {
			*w.openedBy = ""
		}
		o := *w.origin
		if o == nil {
			continue
		}
		if o.Run != "" {
			titled := *o
			titled.Title, see.ranOf[o.Run] = titles[o.Run].Title, titles[o.Run].Automation
			o = &titled
			see.shows(o, "getTurn")
		}
		told := see.originTold(o, w.session)
		if told != o && w.key != nil {
			*w.key = ""
		}
		*w.origin = told
	}
	return c.failed()
}
