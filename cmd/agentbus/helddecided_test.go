package main

// The finder the held-call tests of helddecided_xprocess_integration_test.go
// read an approval's decision with, and its own unit test. It reads the whole
// record, not one session's, so a decision recorded on another session or turn
// fails the test at once instead of leaving it waiting for an event that never
// comes to the request's session.

import (
	"fmt"
	"testing"

	"github.com/staysup/agentbus/event"
)

// approvalRow is one approval event of the record, where it was recorded.
type approvalRow struct {
	Kind     string
	Session  string
	Turn     string
	Approval string
	Text     string
}

// approvalRowsOf are the approval.requested and approval.decided events among
// evs, in their order.
func approvalRowsOf(evs []event.Event) []approvalRow {
	var out []approvalRow
	for _, e := range evs {
		if e.Kind == event.ApprovalRequested || e.Kind == event.ApprovalDecided {
			out = append(out, approvalRow{Kind: string(e.Kind), Session: e.Session, Turn: e.Turn,
				Approval: e.Approval, Text: e.Text})
		}
	}
	return out
}

// requestOf is turn's first approval.requested among rows, found by turn
// wherever it was recorded. An error says it names another session or has no
// approval id.
func requestOf(rows []approvalRow, session, turn string) (req approvalRow, found bool, err error) {
	for _, r := range rows {
		if r.Kind != "approval.requested" || r.Turn != turn {
			continue
		}
		if r.Session != session || r.Approval == "" {
			return approvalRow{}, true, fmt.Errorf("approval.requested %+v, want one of session %s, turn %s, with an approval id", r, session, turn)
		}
		return r, true, nil
	}
	return approvalRow{}, false, nil
}

// decisionOf is req's approval.decided among rows, found by its approval id
// wherever it was recorded. found is false while no decision of it is in the
// record; an error says the decision is on another session or turn than its
// request's, or that there is more than one.
func decisionOf(rows []approvalRow, req approvalRow) (dec approvalRow, found bool, err error) {
	var decs []approvalRow
	for _, r := range rows {
		if r.Kind == "approval.decided" && r.Approval == req.Approval {
			decs = append(decs, r)
		}
	}
	if len(decs) == 0 {
		return approvalRow{}, false, nil
	}
	if len(decs) != 1 {
		return approvalRow{}, true, fmt.Errorf("approval.decided of %s: %+v, want one", req.Approval, decs)
	}
	if d := decs[0]; d.Session != req.Session || d.Turn != req.Turn {
		return approvalRow{}, true, fmt.Errorf("approval.decided of %s recorded on session %q turn %q, want its request's, %q %q",
			req.Approval, d.Session, d.Turn, req.Session, req.Turn)
	}
	return decs[0], true, nil
}

func TestDecisionOfReadsTheWholeRecord(t *testing.T) {
	req := approvalRow{Kind: "approval.requested", Session: "s1", Turn: "t1", Approval: "ap1"}
	ev := func(kind event.Kind, session, turn, approval string) event.Event {
		return event.Event{Kind: kind, Session: session, Turn: turn, Approval: approval, Text: "refused"}
	}
	asked := ev(event.ApprovalRequested, "s1", "t1", "ap1")
	other := ev(event.TurnStarted, "s1", "t1", "")
	for _, c := range []struct {
		name      string
		evs       []event.Event
		found, ok bool
	}{
		{"none yet", []event.Event{asked, other}, false, true},
		{"another approval's", []event.Event{asked, ev(event.ApprovalDecided, "s1", "t1", "ap2")}, false, true},
		{"on its request", []event.Event{asked, ev(event.ApprovalDecided, "s1", "t1", "ap1")}, true, true},
		{"on another session", []event.Event{asked, ev(event.ApprovalDecided, "s2", "t1", "ap1")}, true, false},
		{"on another turn", []event.Event{asked, ev(event.ApprovalDecided, "s1", "t1-other", "ap1")}, true, false},
		{"a duplicate on another session", []event.Event{asked, ev(event.ApprovalDecided, "s1", "t1", "ap1"),
			ev(event.ApprovalDecided, "s2", "t2", "ap1")}, true, false},
	} {
		dec, found, err := decisionOf(approvalRowsOf(c.evs), req)
		if found != c.found || (err == nil) != c.ok {
			t.Errorf("%s: found %v, err %v; want found %v, ok %v", c.name, found, err, c.found, c.ok)
		}
		if c.found && c.ok && (dec.Approval != "ap1" || dec.Text != "refused") {
			t.Errorf("%s: decision %+v", c.name, dec)
		}
	}
}

func TestRequestOfReadsTheWholeRecord(t *testing.T) {
	ev := func(session, turn, approval string) event.Event {
		return event.Event{Kind: event.ApprovalRequested, Session: session, Turn: turn, Approval: approval}
	}
	for _, c := range []struct {
		name      string
		evs       []event.Event
		found, ok bool
	}{
		{"none yet", nil, false, true},
		{"another turn's", []event.Event{ev("s1", "t2", "ap2")}, false, true},
		{"its own", []event.Event{ev("s1", "t1", "ap1")}, true, true},
		{"on another session", []event.Event{ev("s2", "t1", "ap1")}, true, false},
		{"no approval id", []event.Event{ev("s1", "t1", "")}, true, false},
	} {
		_, found, err := requestOf(approvalRowsOf(c.evs), "s1", "t1")
		if found != c.found || (err == nil) != c.ok {
			t.Errorf("%s: found %v, err %v; want found %v, ok %v", c.name, found, err, c.found, c.ok)
		}
	}
}
