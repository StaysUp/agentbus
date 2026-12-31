package jobs

// A machine signs in (agentbus login), the person decides, and only then does
// the machine hold a working runner token. The flow is a device login:
//
//   - POST /api/v0/runner/login, with no token: the machine asks. The reply
//     holds a short code for the machine to show and the runner token it
//     will use, which works for nothing yet.
//   - The person types that code on the Machines page to approve the machine
//     (Server.ApproveLogin), or refuses it. The pending list never holds the
//     code, so approving needs the machine's own screen.
//   - GET /api/v0/runner/login, with that token: the machine asks how it
//     stands, until approved, refused or expired.
//   - DELETE /api/v0/runner/login, with that token: the machine stops
//     waiting (agentbus join on Ctrl-C), so the Machines page lists it no
//     more.
//
// A machine may bring a code someone who may approve a machine made ahead
// (NewJoinCode, POST /api/v0/runners/codes): its sign-in is approved as it is
// asked, and nobody types a code. The code is no way to act as its maker: only
// loginStart takes it, and gives a runner's token for it.
//
// Nothing of a waiting sign-in is a runner: it is not listed with the
// runners, takes no job, and reports no folder. The enrollment token
// (POST /api/v0/runner/register) adds one runner at once, and only once.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/tokenshape"
)

// LoginPoll is how often a machine asks how its sign-in stands.
const LoginPoll = 2 * time.Second

// LoginStarted is the answer to POST /api/v0/runner/login.
type LoginStarted struct {
	Login string `json:"login" doc:"The sign-in's id, as the Machines page lists it."`
	// Code is shown on the machine, as XXXX-XXXX; the person types it.
	Code string `json:"code" doc:"The code the machine shows, such as BCDF-GHJK. The person types it to approve the machine. Empty for a machine that came with a join code: it is approved already."`
	// Token is the runner token the machine uses once approved. Shown once.
	Token   string    `json:"token" doc:"The machine's runner token, this once. It works only for GET /api/v0/runner/login until the person approves the machine."`
	Expires time.Time `json:"expires" doc:"When the sign-in stops waiting for the person."`
	PollMS  int64     `json:"poll_ms" doc:"How often to ask GET /api/v0/runner/login."`
}

// LoginRequest is POST /api/v0/runner/login's body.
type LoginRequest struct {
	EnrollRequest
	JoinCode string `json:"join_code,omitempty" doc:"A join code (POST /api/v0/runners/codes): the machine is approved at once, and needs capabilities.machine. Absent, the request waits for the person."`
}

// NewJoinCode makes a one-time code by made that lets one machine join: the
// machine named, or, with "", one control does not know. It is an enrollment
// token by its shape, which every record hides (redact).
func (s *Server) NewJoinCode(by *queue.By, machine string) string {
	code := tokenshape.EnrollTokenPrefix + queue.NewID("") + queue.NewID("") + queue.NewID("") + queue.NewID("")
	s.JoinCodes.Keep(code, Code{By: by, Machine: machine}, s.cfg.Queue.Now())
	return code
}

// LoginState is the answer to GET /api/v0/runner/login.
type LoginState struct {
	State string `json:"state" doc:"pending, approved, refused, withdrawn (the machine stopped waiting), expired, or removed (approved, and the runner removed since)."`
	// Runner, Heartbeat and Lease: once approved, as Enrolled has them.
	Runner    *queue.Runner `json:"runner,omitempty" doc:"The runner, once approved."`
	Heartbeat int64         `json:"heartbeat_ms,omitempty"`
	Lease     int64         `json:"lease_ms,omitempty"`
}

// codeLetters are the code's letters: consonants only, so no code spells a
// word, and none that reads like a digit.
const codeLetters = "BCDFGHJKLMNPQRSTVWXZ"

// newCode is 8 of codeLetters, each as likely, about 34 bits.
func newCode() string {
	out := make([]byte, 0, 8)
	b := make([]byte, 16)
	for len(out) < 8 {
		_, _ = rand.Read(b)
		for _, c := range b {
			// 240 is the largest multiple of 20 under 256.
			if c < 240 && len(out) < 8 {
				out = append(out, codeLetters[int(c)%len(codeLetters)])
			}
		}
	}
	return string(out)
}

// ShowCode is a code as a machine shows it: XXXX-XXXX.
func ShowCode(code string) string {
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// normalCode is a code as a person typed it: upper case, without a dash
// or spaces.
func normalCode(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
}

// MaxRunnerName is the longest machine name control takes, in bytes, on an
// enroll or a sign-in (checkEnroll).
const MaxRunnerName = 128

// RunnerNameOK says name passes control's checks of a machine's name: an
// enroll's 1 to MaxRunnerName bytes (checkEnroll), and a sign-in's no ASCII
// control character (checkName). It must be UTF-8 too: the runner sends it
// in JSON, which writes each invalid byte as U+FFFD, three bytes, so control
// would read another name, or a longer one (found in review on #813: 43
// bytes of 0xff arrived as 129). up and join check a -name with it before
// they send it.
func RunnerNameOK(name string) bool {
	return name != "" && len(name) <= MaxRunnerName && utf8.ValidString(name) && checkName(name)
}

// checkName refuses a name with a control character: a sign-in's name comes
// from anyone who reaches control, and the Machines page shows it.
func checkName(name string) bool {
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *Server) loginStart(w http.ResponseWriter, r *http.Request) {
	// No token is read: a machine signing in has none yet.
	var b LoginRequest
	if _, ok := decodeRunner(r, &b); !ok {
		fail(w, http.StatusBadRequest, "the body must be one JSON object with name, protocol and optionally labels")
		return
	}
	if msg := s.checkEnroll(b.EnrollRequest); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	if !checkName(b.Name) {
		fail(w, http.StatusBadRequest, "name must have no control characters")
		return
	}
	if b.JoinCode != "" {
		s.loginWithCode(w, b)
		return
	}
	rt := newRunnerToken()
	code := newCode()
	l, err := s.cfg.Queue.StartLogin(queue.DefaultTeam, b.Name, b.Labels, queue.HashToken(rt), code, b.Capabilities)
	if errors.Is(err, queue.ErrTooManyLogins) {
		fail(w, http.StatusTooManyRequests, "too many machines are waiting for approval: approve or refuse them on the Machines page, or wait 15 minutes")
		return
	}
	if err != nil {
		s.internal(w)
		return
	}
	// A known value of control's from now on (redact.Known). Not pinned: a
	// sign-in needs no token, and one never approved expires. Once it is
	// approved, its runner's token is pinned (knownToken).
	redact.Known.Remember(rt)
	if s.Logf != nil {
		s.Logf("runner.login id=%s name=%q", l.ID, l.Name)
	}
	writeJSON(w, http.StatusCreated, LoginStarted{Login: l.ID, Code: ShowCode(code), Token: rt, Expires: l.Expires, PollMS: LoginPoll.Milliseconds()})
}

// loginWithCode lets in a machine that came with a join code. The code is used
// up first, whatever comes of it, so of two machines with one code one joins.
// Its maker is asked again, in the transaction that lets the machine in
// (queue.JoinLogin). A code that is wrong, used or expired, and one whose maker
// may approve no machine now, get one answer.
func (s *Server) loginWithCode(w http.ResponseWriter, b LoginRequest) {
	if b.Capabilities == nil || b.Capabilities.Machine == "" {
		fail(w, http.StatusBadRequest, "a machine that joins with a code must name itself (capabilities.machine)")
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
	l, rn, err := s.cfg.Queue.JoinLogin(queue.DefaultTeam, b.Name, b.Labels, queue.HashToken(rt), *b.Capabilities, code.By, code.Machine, actor)
	switch {
	case errors.Is(err, queue.ErrMayNotApprove), errors.Is(err, queue.ErrMakerRevoked), errors.Is(err, queue.ErrTreeRevoked), errors.Is(err, queue.ErrRunEnded):
		fail(w, http.StatusUnauthorized, noCode)
	case errors.Is(err, queue.ErrOtherMachine):
		fail(w, http.StatusForbidden, "the join code was made for another machine")
	case errors.Is(err, queue.ErrMachineKnown):
		fail(w, http.StatusConflict, "control knows this machine already, and a plain join code adds a new one only: make a code for this machine")
	case err != nil:
		s.internal(w)
	default:
		redact.Known.Remember(rt)
		s.enrolled(rn, false)
		s.recordDue()
		writeJSON(w, http.StatusCreated, LoginStarted{Login: l.ID, Token: rt, Expires: l.Expires, PollMS: LoginPoll.Milliseconds()})
	}
}

func (s *Server) loginState(w http.ResponseWriter, r *http.Request) {
	tok, ok := bearer(r)
	if !ok || tok == "" {
		fail(w, http.StatusUnauthorized, "the token of a sign-in is required")
		return
	}
	l, err := s.cfg.Queue.LoginByToken(queue.HashToken(tok))
	if errors.Is(err, queue.ErrNotFound) {
		fail(w, http.StatusUnauthorized, "the token of a sign-in is required")
		return
	}
	if err != nil {
		s.internal(w)
		return
	}
	// A sign-in control accepts is a known value again after a restart:
	// remembered, not pinned, as when it started (startLogin).
	redact.Known.Remember(tok)
	out := LoginState{State: l.State}
	if l.State == queue.LoginApproved {
		rn, err := s.runnerByToken(tok)
		switch {
		case errors.Is(err, queue.ErrNotFound):
			out.State = "removed"
		case err != nil:
			s.internal(w)
			return
		default:
			out.Runner, out.Heartbeat, out.Lease = &rn, s.cfg.Heartbeat.Milliseconds(), s.cfg.Lease.Milliseconds()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// loginWithdraw ends the waiting sign-in of the token: the machine stopped
// waiting. The token works for nothing from then on.
func (s *Server) loginWithdraw(w http.ResponseWriter, r *http.Request) {
	tok, ok := bearer(r)
	if !ok || tok == "" {
		fail(w, http.StatusUnauthorized, "the token of a sign-in is required")
		return
	}
	err := s.cfg.Queue.WithdrawLogin(queue.HashToken(tok))
	switch {
	case errors.Is(err, queue.ErrNotFound):
		fail(w, http.StatusUnauthorized, "the token of a sign-in is required")
	case errors.Is(err, queue.ErrBadState):
		fail(w, http.StatusConflict, "the request to join waits no more: it was approved, refused, withdrawn or expired")
	case err != nil:
		s.internal(w)
	default:
		if s.Logf != nil {
			s.Logf("runner.login_withdrawn")
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// ApproveLogin approves a waiting sign-in, when code is the one its machine
// shows (typed with or without its dash): its token becomes a runner's.
// Errors are the queue's: ErrNotFound, ErrBadState (decided or expired),
// ErrWrongCode.
func (s *Server) ApproveLogin(id, code string) (queue.Runner, error) {
	return s.ApproveLoginBy(id, code, nil)
}

// ApproveLoginBy is ApproveLogin asked by by, checked in the same
// transaction (queue.ApproveLoginBy).
func (s *Server) ApproveLoginBy(id, code string, by *queue.By) (queue.Runner, error) {
	rn, err := s.cfg.Queue.ApproveLoginBy(queue.DefaultTeam, id, normalCode(code), by)
	if err != nil {
		return rn, err
	}
	// Its runner.enrolled is told from the queue, after its runner.asked:
	// written here at once, before the approval answers, as it was.
	s.enrolled(rn, false)
	s.recordDue()
	return rn, nil
}

// RefuseLogin refuses a waiting sign-in.
func (s *Server) RefuseLogin(id string) error {
	return s.RefuseLoginBy(id, nil)
}

// RefuseLoginBy is RefuseLogin asked by by, checked in the same
// transaction (queue.RefuseLoginBy).
func (s *Server) RefuseLoginBy(id string, by *queue.By) error {
	err := s.cfg.Queue.RefuseLoginBy(queue.DefaultTeam, id, by)
	if err == nil && s.Logf != nil {
		s.Logf("runner.login_refused id=%s", id)
	}
	return err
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
		if _, err := s.cfg.Record.AppendOnce(event.Event{ID: queue.NewID("evt_"), Kind: event.RunnerRemoved, Time: time.Now().UTC(), Runner: id}); err != nil && s.Logf != nil {
			s.Logf("store.error what=%s", event.RunnerRemoved)
		}
	}
	return nil
}
