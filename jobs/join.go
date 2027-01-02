package jobs

// A machine joins (agentbus join), by POST /api/v0/runner/join, with a join
// code someone who may approve a machine made ahead (NewJoinCode, POST
// /api/v0/runners/codes). The code is the approval: the reply holds the
// runner's token, and nothing ever waits. It is the only way a machine joins.
// The code is no way to act as its maker: only join takes it, and gives a
// runner's token for it.
//
// The one other runner is agentbus up's own, which the enrollment token
// (POST /api/v0/runner/register) adds, once.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/tokenshape"
)

// JoinRequest is POST /api/v0/runner/join's body.
type JoinRequest struct {
	EnrollRequest
	JoinCode string `json:"join_code" doc:"A join code (POST /api/v0/runners/codes). It is used up by this request, whatever comes of it, once the request itself is well formed."`
	// Server is checked by queue.ServerOK.
	Server string `json:"server,omitempty" doc:"The address the machine reaches control at, such as https://agentbus.example: control shows it in the command that starts the machine's runner. http or https, at most 200 bytes, with no sign-in, query or fragment."`
}

// NewJoinCode makes a one-time code by made that lets one machine join: the
// machine named, or, with "", a new one or a removed one that is by's to change. It is an enrollment
// token by its shape, which every record hides (redact).
func (s *Server) NewJoinCode(by *queue.By, machine string) string {
	code := tokenshape.EnrollTokenPrefix + queue.NewID("") + queue.NewID("") + queue.NewID("") + queue.NewID("")
	s.JoinCodes.Keep(code, Code{By: by, Machine: machine}, s.cfg.Queue.Now())
	return code
}

// MaxRunnerName is the longest machine name control takes, in bytes, on an
// enroll or a sign-in (checkEnroll).
const MaxRunnerName = 128

// RunnerNameOK says name passes control's checks of a machine's name:
// 1 to MaxRunnerName bytes of non-blank valid UTF-8 with no control,
// line-break, direction, or zero-width characters (checkEnroll, checkName).
// up and join check a -name with it before they send it, and control checks it
// on both enroll and join.
func RunnerNameOK(name string) bool {
	return name != "" && len(name) <= MaxRunnerName && utf8.ValidString(name) && checkName(name)
}

// checkName refuses invalid UTF-8, blank names, control characters (C0, DEL,
// C1), line/paragraph separators, bidirectional formatting controls, and
// zero-width characters: the Machines page shows it.
func checkName(name string) bool {
	if !utf8.ValidString(name) || strings.TrimSpace(name) == "" {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) ||
			(r >= 0x2028 && r <= 0x202E) ||
			(r >= 0x2066 && r <= 0x2069) ||
			r == 0x061C || r == 0x200B || r == 0x200E || r == 0x200F || r == 0x2060 || r == 0xFEFF ||
			r == utf8.RuneError // what JSON decoding makes of an invalid byte
	})
}

// join lets in the machine that brings a join code. The code is used up first,
// whatever comes of it, so of two machines with one code one joins. Its maker is
// asked again, in the transaction that lets the machine in (queue.Join): may it
// still approve a machine, and is this one its to change. A code that is wrong,
// used or expired, and one whose maker may not now, get one answer.
func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	// No token is read: a machine that joins has none yet.
	var b JoinRequest
	if _, ok := decodeRunner(r, &b); !ok {
		fail(w, http.StatusBadRequest, "the body must be one JSON object with name, protocol, join_code, capabilities and optionally labels")
		return
	}
	if msg := s.checkEnroll(b.EnrollRequest); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	switch {
	case b.Capabilities == nil || b.Capabilities.Machine == "":
		fail(w, http.StatusBadRequest, "a machine that joins must name itself (capabilities.machine)")
		return
	case b.Server != "" && !queue.ServerOK(b.Server):
		fail(w, http.StatusBadRequest, "server must be the http or https address of control, at most 200 bytes, with no sign-in, query or fragment")
		return
	case b.JoinCode == "":
		fail(w, http.StatusBadRequest, "a machine joins with a join code (join_code): make one in the cockpit, on the Machines page, with Add machine, or with POST /api/v0/runners/codes")
		return
	}
	const noCode = "the join code is wrong, used or expired, or its maker may no longer approve a machine: make a new one"
	code, ok := s.JoinCodes.Take(b.JoinCode, s.cfg.Queue.Now())
	if !ok {
		fail(w, http.StatusUnauthorized, noCode)
		return
	}
	rt := newRunnerToken()
	actor, _ := json.Marshal(EventBy(code.By))
	rn, err := s.cfg.Queue.Join(queue.DefaultTeam, queue.Join{Name: b.Name, Labels: b.Labels, TokenHash: queue.HashToken(rt),
		Caps: *b.Capabilities, By: code.By, Actor: actor, Only: code.Machine, Server: b.Server})
	switch {
	case errors.Is(err, queue.ErrMayNotApprove), errors.Is(err, queue.ErrMakerRevoked), errors.Is(err, queue.ErrTreeRevoked), errors.Is(err, queue.ErrRunEnded):
		fail(w, http.StatusUnauthorized, noCode)
	case errors.Is(err, queue.ErrOtherMachine):
		fail(w, http.StatusForbidden, "the join code was made for another machine")
	case errors.Is(err, queue.ErrMachineTaken):
		fail(w, http.StatusConflict, "this join code does not add a machine by this id: a machine that was on this control needs a code made for it, by the key it joined with or one above it")
	case err != nil:
		s.internal(w)
	default:
		knownToken(rt)
		s.enrolled(rn, false)
		s.recordDue()
		writeJSON(w, http.StatusCreated, s.enrolledAnswer(rn, rt))
	}
}

// enrolledAnswer is what a runner just added is told, its token this once.
func (s *Server) enrolledAnswer(rn queue.Runner, token string) Enrolled {
	return Enrolled{Runner: rn, Token: token, Heartbeat: s.cfg.Heartbeat.Milliseconds(),
		Lease: s.cfg.Lease.Milliseconds(), ProbeMS: s.cfg.ProbeEvery.Milliseconds(), ControlVersion: s.cfg.Version, Control: s.cfg.Control, Protocol: ProtocolVersion}
}

// RemoveRunner removes an offline runner: its token stops working and it is
// no longer listed; its sessions, jobs and their events stay. Errors are the
// queue's: ErrNotFound, ErrRunnerOnline.
func (s *Server) RemoveRunner(id string) error {
	return s.RemoveRunnerBy(id, nil)
}

// RemoveRunnerBy is RemoveRunner asked by by, checked in the same
// transaction (queue.RemoveRunnerBy).
func (s *Server) RemoveRunnerBy(id string, by *queue.By) error {
	if err := s.cfg.Queue.RemoveRunnerBy(queue.DefaultTeam, id, by); err != nil {
		return err
	}
	if s.Logf != nil {
		s.Logf("runner.removed id=%s", id)
	}
	if s.cfg.Record != nil {
		if _, err := s.cfg.Record.AppendOnce(event.Event{ID: queue.NewID("evt_"), Kind: event.RunnerRemoved, Time: clock.Now().UTC(), Runner: id}); err != nil && s.Logf != nil {
			s.Logf("store.error what=%s", event.RunnerRemoved)
		}
	}
	return nil
}
