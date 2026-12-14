package api

// POST /api/v0/turns: a program starts a turn, an agent with a prompt. Every
// turn runs as a job: this makes a turn job in the queue and answers once a
// runner has started its turn (package runner, which starts it through
// package run). The reply keeps its shape: the session, the turn and its base
// URL. With session in the body, the same endpoint starts that session's next
// turn.

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/agents"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// MaxRunBody bounds a turn's request body. A 256 KiB prompt can take six
// bytes per byte once JSON-escaped.
const MaxRunBody = 2 << 20

// MaxPrompt bounds a turn's prompt, in bytes.
const MaxPrompt = run.MaxPrompt

// DefaultTurnWait bounds how long a workspace's changes preview (changes.go)
// waits on its preview job, when Config.TurnWait is zero. POST /api/v0/turns
// and the workspace actions (apply, discard, update, close) never wait.
const DefaultTurnWait = 30 * time.Second

var runModel = run.ModelShape

const badRun = "the body must be one JSON object with session, agent and prompt or attachments, and optionally model and idempotency_key, at most 2 MiB"

// TurnRequest is the body of POST /api/v0/turns. A turn names the session it
// runs in and its agent, and nothing about where it runs: the folder and the
// mode are the session's workspace's, set when the workspace was created. The
// three calls are POST /api/v0/workspaces, POST /api/v0/sessions, then this.
type TurnRequest struct {
	Session     string      `json:"session" doc:"The session the turn runs in, from POST /api/v0/sessions. Its workspace is where the turn runs (the folder and the mode), and its earlier turns are the conversation this turn continues. Required."`
	Agent       ids.AgentID `json:"agent,omitempty" doc:"A saved agent's id, from GET /api/v0/agents. A session has one agent, which answers every turn in it: the session's first turn on an agent names it (400 without it), and that agent becomes the session's (event session.agent). A later turn may leave agent out, or name the session's agent; naming another is refused with 409, which names the session's agent. Each turn runs on the session's agent as it is when the turn is asked for: its harness, access and model, so editing the agent changes every one of its sessions from the next turn. A command session (made with agent shell, as run_command makes it, or from before 0.6.15) has agent shell: a turn in it must name shell (400 without agent), and naming another agent is refused with 409. A removed agent, or a default one the person removed (claude, codex, agy), is refused with 400. A turn is held to its agent's mode: a copy or sandbox agent in a workspace that works in the folder as it is, or a sandbox agent in a copy one, is refused with 409, and a direct agent runs in any workspace, in that workspace's mode. shell, which is no saved agent, runs the prompt as a shell command line in the session's workspace (below) in any session, and gives the session no agent: a line the person typed after ! in a chat, with an API key, or run_command's with an agent's turn token. On the same harness as the latest turn the conversation continues by own replay, on a new model too; on another harness the turn gets the earlier turns as plain text (continuity transcript)."`
	Prompt      string      `json:"prompt,omitempty" doc:"From 1 byte to 256 KiB, no NUL byte. Required unless attachments is non-empty."`
	Attachments []string    `json:"attachments,omitempty" doc:"Optional unique image attachment ids (up to 8), from POST /api/v0/attachments. Required unless prompt is non-empty. Refused (400) for a harness whose images is false (such as shell), or when an image or total exceeds the agent's per-image or per-turn size limit."`
	Model       string      `json:"model,omitempty" doc:"Passed only as the value of --model, for this turn only. Absent: the session's agent's model, as it is when the turn is asked for; an agent with none runs on its harness's own default."`
	// IdempotencyKey makes a retry safe: a client whose request timed out
	// sends it again with the same key and gets the same turn.
	TimeoutMinutes int    `json:"timeout_minutes,omitempty" doc:"The most minutes the turn may run, from 1 to 240. Past it the turn is stopped (SIGTERM, then SIGKILL after 5 seconds) and ends failed with reason timeout. Absent: no limit, or 30 for an agent with no model (shell)."`
	IdempotencyKey string `json:"idempotency_key,omitempty" doc:"Optional, 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -. A retry with the same key and the same fields answers 202 with the turn the key first started, existing true, and starts nothing. The same key with other fields gets 409. A request refused with 400 used no key."`
	// delivery was a field here until 0.6.8; a body that sends it is 410
	// (deliveryGone): an on over the session (POST /api/v0/ons) replaces it.
}

// Started is the answer to a turn's start, and to a review's.
type Started struct {
	Session string `json:"session" doc:"The turn's session: a new one, or the session sent. A review's is a session of its own."`
	Turn    string `json:"turn" doc:"The turn's id. Every event of the turn carries it in turn; GET /api/v0/turns/{id} follows it from now on. For a message offered as a note: the id its turn takes if it has to run. Until it runs, and for good once it is delivered, no turn of that id shows: GET /api/v0/turns/{id} answers 404, and the turn list leaves it out."`
	State   string `json:"state" doc:"working: a runner started it. submitted: it waits for jobs ahead in its workspace's lane (ahead says how many), or for a runner, or, for delegated work, for a place. A retry of a turn that has ended says how it ended: completed, failed or canceled. For a message offered as a note (steer offered), the message's state instead, as GET /api/v0/sessions/{id}/messages/{message} says it: pending, or delivered (delivered_to names the turn given it); once it runs as a turn of its own, that turn's state."`
	BaseURL string `json:"base_url,omitempty" doc:"The address the agent uses, <service>/s/<session>/t/<turn>. Present only when this service runs the turn itself. Absent while submitted, and since 0.6.7 on agentbus up too: every turn runs on a runner, and that runner serves its gateway (up's built-in runner is a process of its own)."`
	// Existing marks the answer to a retry: the idempotency key had already
	// made this turn.
	Existing bool `json:"existing,omitempty" doc:"True when idempotency_key had already made this turn, so nothing new was made."`
	Ahead    int  `json:"ahead,omitempty" doc:"With state submitted or pending: how many jobs are ahead in the workspace's lane, as POST /api/v0/turns describes (for pending, before the turn it runs as if the note is not taken). Absent when nothing in the lane is ahead."`
	// Message is the id control gave the turn's message.
	Message ids.MessageID `json:"message,omitempty" doc:"The id of the turn's message (m_ and 16 hex digits), made by control when the turn was asked for. Every event of the turn carries it in message, and the answer AgentBus delivers to the asker names it in origin.reply_to. A retry with the same idempotency_key answers the same id."`
	// Steer is what became of the message's note (queue.Links.Steer).
	Steer string `json:"steer,omitempty" doc:"Set when the session had a turn not yet ended as the message came: what became of the note AgentBus makes of it. offered: the session's working turn, when it runs on the same agent as the message, is given the message at its next main-thread model call, as a note that says who sent it. The agent decides what to do with it. The message then stays a message: no turn of its own runs or shows, and GET /api/v0/sessions/{id}/messages/{message} says delivered, with delivered_to. If that turn ends first, the message runs as the session's next turn, as without a note. too_long: no note, the message is over 2,048 bytes. not_supported: no note, the agent's harness takes none: agy (not covered yet), or shell. notes_full: no note, 20 notes wait in the session. With any of the last three the message is a queued turn, as without a note. Absent when the session was idle."`
	// DeliveredTo, for a retry of a message given as a note.
	DeliveredTo string `json:"delivered_to,omitempty" doc:"With state delivered: the turn that was given the message as a note."`
}

// idempotencyKey is the shape of any idempotency_key a request sends. It
// excludes '/', which is how the internal key namespaces (delivery/, result/,
// apply/) stay unreachable by a caller — so every route that accepts a key must
// check it with checkIdempotencyKey, not just this one (his call, 2026-11-19:
// one rule, one function, after a key that could hold '/' at POST /ons let a
// caller's on collide with a turn's delivery on).
var idempotencyKey = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// checkIdempotencyKey is the one validator every route with an idempotency_key
// shares. It returns "" for a valid key (including an empty one, which means no
// key) or the message to refuse with. It reads only the incoming value; keys
// already stored are never re-checked, so this changes no existing row.
func checkIdempotencyKey(key string) string {
	if key != "" && !idempotencyKey.MatchString(key) {
		return "idempotency_key must match " + idempotencyKey.String()
	}
	return ""
}

// treeRevokedRefused: the work traces back to a revoked key (queue.ErrTreeRevoked).
const treeRevokedRefused = "the key this work traces back to is revoked: its turns are stopped and start no more work"

func (a *API) run(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, badRun)
		return
	}
	if sentField(data, "delivery") {
		writeError(w, http.StatusGone, deliveryGone)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	var body TurnRequest
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, badRun)
		return
	}
	if msg := checkIdempotencyKey(body.IdempotencyKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// A turn token asks: its checks (tokens.go) verify the session is in its
	// reach and its tree is within its cost cap, and name the asking turn.
	who := callerOf(r)
	links, ok := who.limits.ask(a, w, who.rules, &body)
	if !ok {
		return
	}
	// The person through an API key: control binds it to the turn's events,
	// from its own table, so the turn's from names it.
	links.KeyID, links.KeyName = who.KeyID, who.KeyName
	if !sessionID.MatchString(body.Session) {
		writeError(w, http.StatusBadRequest, "session is required and must match "+sessionID.String())
		return
	}
	if len(body.Attachments) > MaxTurnAttachments {
		writeError(w, http.StatusBadRequest, "at most 8 attachments per turn")
		return
	}
	seenAtt := make(map[string]bool, len(body.Attachments))
	for _, id := range body.Attachments {
		if !strings.HasPrefix(id, "att_") || !sessionID.MatchString(id) {
			writeError(w, http.StatusBadRequest, "each attachment must be an attachment id from POST /api/v0/attachments")
			return
		}
		if seenAtt[id] {
			writeError(w, http.StatusBadRequest, "each attachment id may be listed at most once")
			return
		}
		seenAtt[id] = true
	}
	if msg := run.CheckTurnInput(body.Prompt, body.Model, len(body.Attachments) > 0); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var specAttachments []queue.Attachment
	if len(body.Attachments) > 0 {
		if a.cfg.Blobs == nil {
			writeError(w, http.StatusBadRequest, "this service keeps no attachments")
			return
		}
		atts, err := a.cfg.Store.Attachments(body.Attachments)
		if errors.Is(err, store.ErrAttachmentNotFound) {
			writeError(w, http.StatusBadRequest, "no attachment of that id")
			return
		}
		if err != nil {
			a.internal(w)
			return
		}
		if !who.everywhere(run.ActRead) {
			for _, att := range atts {
				ok, err := a.attachmentReadable(who, att.ID)
				if err != nil {
					a.internal(w)
					return
				}
				if !ok {
					writeError(w, http.StatusBadRequest, "no attachment of that id")
					return
				}
			}
		}
		specAttachments = make([]queue.Attachment, len(atts))
		for i, att := range atts {
			specAttachments[i] = queue.Attachment{
				ID:        att.ID,
				SHA256:    att.SHA256,
				MediaType: att.MediaType,
				Name:      att.Name,
				Size:      att.Size,
			}
		}
	}
	// The agent a turn names is read here, once, as it is now (his rule,
	// 2026-11-12), and the turn's tool and credential both come from it.
	var named agents.Agent
	if body.Agent != "" {
		var ok bool
		if named, ok = a.turnAgent(w, body.Agent, body.IdempotencyKey); !ok {
			return
		}
	}
	if m := body.TimeoutMinutes; m != 0 && (m < 1 || m > MaxCommandMinutes) {
		writeError(w, http.StatusBadRequest, commandBadTimeout)
		return
	}
	timeLimit := int64(body.TimeoutMinutes) * 60
	shell := false
	if h, ok := harness.Get(named.Harness); ok && h.Info().NoModel {
		if len(specAttachments) > 0 {
			writeError(w, http.StatusBadRequest, "this agent does not accept image attachments")
			return
		}
		shell = true
		if timeLimit, ok = a.shellTurn(w, who, &body); !ok {
			return
		}
	}
	// The turn runs in its session's workspace: the folder, the machine and the
	// sandbox mode are the workspace's, the one source (his API rules,
	// 2026-11-21). The session must already exist (POST /api/v0/sessions).
	ws, found, err := a.cfg.Store.WorkspaceOf(ids.SessionID(body.Session))
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	// A workspace still being made (its folder is being checked): the turn
	// is queued to wait for it, and runs once it is made, or ends failed
	// with the check's reason (pendingWorkspace, queue/awaits.go).
	wsp, awaits, _, wok, err := a.workspaceOrPending(ws)
	if err != nil {
		a.internal(w)
		return
	}
	if !wok {
		// A session the record knows but places in no workspace (no
		// workspace.created): every session is created in a workspace (POST
		// /api/v0/sessions, or the gateway/hook at the session's birth), so this
		// is a session recorded without one. It cannot run a turn until it has a
		// workspace, and nothing here guesses one (his rule: nothing implicit).
		writeError(w, http.StatusInternalServerError, "this session has no workspace to run in")
		return
	}
	spec := queue.Spec{Prompt: body.Prompt, Attachments: specAttachments, Model: body.Model, Session: ids.SessionID(body.Session),
		Workspace: ids.WorkspaceID(wsp.ID), FolderRef: wsp.FolderRef, Folders: Places(wsp), Machine: wsp.Machine, Isolate: wsp.Sandbox, Mode: ModeOf(wsp), Fork: ForkOf(wsp), Asked: wsp.Asked, Awaits: awaits}
	// Check attachment capability and per-harness size limits before
	// sessionTurnAgent binds an agent to a fresh session, so a refused first
	// turn never leaves the session bound to an agent that could not run it.
	if !shell && body.Agent != "" && len(specAttachments) > 0 {
		if !a.checkTurnAttachments(w, named.Harness, specAttachments, body.IdempotencyKey) {
			return
		}
	}
	// A command line is no agent's: it runs in any session as named. Every
	// other turn runs on the session's agent (DESIGN_roles, 2026-12-06), held
	// to its mode in this session's workspace (spec).
	ag := named
	if !shell {
		var ok bool
		if ag, ok = a.sessionTurnAgent(w, ids.SessionID(body.Session), body.Agent, named, body.IdempotencyKey, spec); !ok {
			return
		}
		// A command session's agent is shell. A turn that leaves agent out
		// there would run its prompt as a command line past the command's
		// own checks (shellTurn), so it must name shell.
		if h, ok := harness.Get(ag.Harness); ok && h.Info().NoModel {
			writeError(w, http.StatusBadRequest, commandSessionAgent)
			return
		}
	}
	spec.Harness, spec.AgentID, spec.Access, spec.KeyEnv, spec.AgentMode = ag.Harness, ag.ID, ag.Access, ag.KeyEnv, ag.Mode
	if len(specAttachments) > 0 && body.Agent == "" {
		if !a.checkTurnAttachments(w, spec.Harness, specAttachments, body.IdempotencyKey) {
			return
		}
	}
	spec.TimeLimit = timeLimit
	if spec.Model == "" {
		spec.AgentModel = ag.Model
	}
	// A session whose turn runs takes the next one too: its job waits in the
	// queue behind the turns before it. A session the record shows open with no
	// job of this queue behind it (a turn this service did not start) cannot be
	// waited for, so it is refused, before the key is used; a retry of a known
	// key goes on to the queue, which returns its job.
	c, err := a.cfg.Store.Continuation(body.Session)
	if err != nil {
		a.internal(w)
		return
	}
	if c.Open {
		busy, err := a.cfg.Queue.SessionHasWork(queue.DefaultTeam, body.Session)
		if err != nil {
			a.internal(w)
			return
		}
		known, err := a.cfg.Queue.HasKey(queue.DefaultTeam, body.IdempotencyKey)
		if err != nil {
			a.internal(w)
			return
		}
		if !busy && !known {
			writeError(w, http.StatusConflict, run.TurnRunning)
			return
		}
	}
	// Never refused for a busy session: the job waits behind the session's turns
	// that have not ended, as a delivered result does.
	job, created, err := a.cfg.Queue.CreateTurnLinked(queue.DefaultTeam, body.IdempotencyKey, spec, links, queueLimits(who.rules), nil)
	var limit *queue.LimitError
	var removed *queue.RunnerRemovedError
	var refused *queue.ModeRefused
	switch {
	case errors.As(err, &limit):
		writeError(w, http.StatusForbidden, limit.Msg)
		return
	case errors.As(err, &removed):
		writeError(w, http.StatusConflict, removed.Error())
		return
	case errors.As(err, &refused):
		writeError(w, http.StatusConflict, refused.Why)
		return
	case errors.Is(err, queue.ErrKeyConflict):
		writeError(w, http.StatusConflict, "idempotency_key already started a turn with other fields; send a new key for a new turn")
		return
	case errors.Is(err, queue.ErrSessionClosed):
		writeError(w, http.StatusConflict, "this session is closed; it takes no more turns")
		return
	case errors.Is(err, queue.ErrSessionEnded):
		writeError(w, http.StatusConflict, queue.SessionEnded)
		return
	case errors.Is(err, queue.ErrTreeRevoked):
		writeError(w, http.StatusForbidden, treeRevokedRefused)
		return
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many turns are waiting; wait for some to end and retry")
		return
	case err != nil:
		a.internal(w)
		return
	}
	if created {
		a.answerCreated(w, job)
		return
	}
	a.answerStarted(w, job.ID, true)
}

// checkTurnAttachments verifies that harnessName supports images and that each
// attachment and the turn total fit within the harness's declared limits. A
// retry with a known idempotency key bypasses current agent capability and size
// checks so the queue can return the original job (or 409 on conflict), even if
// the saved agent was removed or edited to a stricter harness.
func (a *API) checkTurnAttachments(w http.ResponseWriter, harnessName string, atts []queue.Attachment, idempotencyKey string) bool {
	why := ""
	h, ok := harness.Get(harnessName)
	if !ok || !h.Info().Images {
		why = "this agent does not accept image attachments"
	} else {
		info := h.Info()
		maxOne := info.MaxImageBytes
		if maxOne <= 0 {
			maxOne = MaxAttachmentBytes
		}
		maxTotal := info.MaxTurnImageBytes
		if maxTotal <= 0 {
			maxTotal = MaxTurnAttachmentBytes
		}
		var total int64
		for _, att := range atts {
			if att.Size > maxOne {
				why = "an attached image exceeds this agent's per-image size limit"
				break
			}
			total += att.Size
		}
		if why == "" && total > maxTotal {
			why = "attached images exceed this agent's per-turn size limit"
		}
	}
	if why == "" {
		return true
	}
	if idempotencyKey != "" {
		known, err := a.cfg.Queue.HasKey(queue.DefaultTeam, idempotencyKey)
		if err != nil {
			a.internal(w)
			return false
		}
		if known {
			return true
		}
	}
	writeError(w, http.StatusBadRequest, why)
	return false
}

// answerCreated answers the call that made the turn's job: queued, as it was
// recorded, as a new Apply, Discard and Close answer. The job is never read
// back for it: the queue wakes the runners when it records the job, so by the
// time it is read back one may have started it, or even ended it, and the
// answer would say running for a turn the call had only queued. A turn queued
// behind jobs in its workspace's lane says how many are ahead, including a
// job that is still finishing.
func (a *API) answerCreated(w http.ResponseWriter, j queue.Job) {
	st := Started{Session: j.Session, Turn: j.Turn, State: queue.TurnSubmitted, Message: j.Links.Message, Steer: j.Links.Steer}
	if j.Hidden() {
		st.State = queue.MessagePending
	}
	if j.Session != "" {
		var err error
		if st.Ahead, err = a.turnsAhead(j.ID); err != nil {
			a.internal(w)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, st)
}

// noSessionAgent is why a session's first turn on an agent that names none
// is refused.
const noSessionAgent = "agent is required on a session's first turn: name the saved agent that answers in this session (GET /api/v0/agents lists them)"

// commandSessionAgent is why a turn that leaves agent out in a command
// session (its agent is shell) is refused.
const commandSessionAgent = "this session's agent is shell, which runs command lines: send a command with agent shell; to ask an agent, start a new session"

// otherAgent is why a turn that names an agent other than its session's is
// refused. It names both agents' ids, never anything else.
func otherAgent(session, asked ids.AgentID) string {
	return "this session's agent is " + strconv.Quote(string(session)) + ", and every turn in it runs on that agent, not on " +
		strconv.Quote(string(asked)) + ": leave agent out, or name " + strconv.Quote(string(session)) +
		"; to ask another agent, start a new session"
}

// sessionTurnAgent is the agent a turn of session runs on: the session's
// agent, as it is now. A session with none yet takes the agent the turn
// names (asked, read as named), stored once (store.SetSessionAgent); of two
// first turns at once, the one stored first decides. A turn naming another
// agent than the session's is refused. An agent whose mode the session's
// workspace (where, the turn's spec) would give more room is refused before
// it becomes the session's, so no session is left with an agent that can
// never run in it (queue.ModeRefusal, the one rule). false once it has
// answered why.
func (a *API) sessionTurnAgent(w http.ResponseWriter, session ids.SessionID, asked ids.AgentID, named agents.Agent, key string, where queue.Spec) (agents.Agent, bool) {
	bound, found, err := a.cfg.Store.SessionAgent(session)
	if err != nil {
		a.internal(w)
		return agents.Agent{}, false
	}
	if !found {
		if asked == "" {
			writeError(w, http.StatusBadRequest, noSessionAgent)
			return agents.Agent{}, false
		}
		where.AgentID, where.AgentMode = named.ID, named.Mode
		if why := queue.ModeRefusal(queue.KindTurn, where); why != "" {
			writeError(w, http.StatusConflict, why)
			return agents.Agent{}, false
		}
		if bound, err = a.cfg.Store.SetSessionAgent(session, asked, named.Harness, a.cfg.Now()); err != nil {
			a.internal(w)
			return agents.Agent{}, false
		}
	}
	switch {
	case asked != "" && asked != bound:
		writeError(w, http.StatusConflict, otherAgent(bound, asked))
		return agents.Agent{}, false
	case asked != "":
		return named, true
	}
	return a.turnAgent(w, bound, key)
}

// turnAgent is the saved agent a turn names, or false once it has answered
// why the turn cannot start. A retry of a request whose agent was removed
// since gets a stand-in: the queue matches the key against the request as
// asked, the agent by its id, and answers with the first job.
func (a *API) turnAgent(w http.ResponseWriter, id ids.AgentID, key string) (agents.Agent, bool) {
	var retried func() (bool, error)
	if key != "" && sessionID.MatchString(string(id)) {
		retried = func() (bool, error) { return a.cfg.Queue.HasKey(queue.DefaultTeam, key) }
	}
	ag, why, err := agents.Lookup(id, a.resolveAgent, retried)
	switch {
	case err != nil:
		a.internal(w)
		return agents.Agent{}, false
	case why != nil:
		writeError(w, http.StatusBadRequest, why.Error())
		return agents.Agent{}, false
	}
	return ag, true
}

// resolveAgent is the saved agent a turn names, or why it cannot start, in
// fixed words fit for the caller. Without saved agents only claude and codex
// are known, each on its own subscription.
func (a *API) resolveAgent(id ids.AgentID) (agents.Agent, error) {
	if a.cfg.Agents == nil {
		if !run.KnownHarness(string(id)) {
			return agents.Agent{}, errors.New("agent must be " + harness.NameList())
		}
		return agents.Agent{Harness: string(id), Access: agents.Subscription}, nil
	}
	if !sessionID.MatchString(string(id)) {
		return agents.Agent{}, errors.New("agent must be a saved agent's id; GET /api/v0/agents lists them")
	}
	ag, err := a.cfg.Agents.Resolve(id)
	if errors.Is(err, agents.ErrRemoved) {
		return agents.Agent{}, errors.New("agent " + strconv.Quote(string(id)) + " was removed; pick another (GET /api/v0/agents lists them)")
	}
	if err != nil {
		return agents.Agent{}, errors.New("agent " + strconv.Quote(string(id)) + " is not a saved agent; GET /api/v0/agents lists them")
	}
	return ag, nil
}

const noTurns = "this service starts no turns: it keeps no queue"

// startedRunning is the Started for a turn a runner has started: its running
// state, and the gateway BaseURL when this service runs the turn itself
// (agentbus up). A retry of a turn already running answers through it.
func (a *API) startedRunning(j queue.Job, turn string, existing bool) Started {
	st := Started{Session: j.Session, Turn: turn, State: queue.TurnWorking, Existing: existing}
	// BaseURL is the turn's gateway, which only this service serves, and only
	// when it runs turns itself. Control runs no turns of its own, up included
	// since 0.6.7: the gateway is on the runner that ran it, which this service
	// does not serve, so BaseURL is left out rather than pointing at control.
	if a.cfg.Engine != nil {
		st.BaseURL = a.cfg.BaseURL + "/s/" + j.Session + "/t/" + turn
	}
	return st
}

// answerStarted answers POST /api/v0/turns at once, never waiting for a
// runner (C1, 2026-11-25: the 30 s wait was old code; every client handles a
// queued turn). It reports the job's real state, not a hardcoded queued: a
// retry whose turn already runs says running, and one whose turn was stopped
// or ended before it started says why (found in review 2026-11-19). A turn
// queued behind jobs in its workspace's lane says how many are ahead, including
// a job that is still finishing.
func (a *API) answerStarted(w http.ResponseWriter, id string, existing bool) {
	j, err := a.cfg.Queue.Get(queue.DefaultTeam, id)
	if err != nil {
		a.internal(w)
		return
	}
	if turn := startedTurn(j); turn != "" {
		if j.Ended != nil {
			// As in GET /api/v0/turns/{id}, the job decides how the turn
			// ended. Saving the changes can fail after the agent exits.
			writeJSON(w, http.StatusAccepted, Started{Session: j.Session, Turn: turn, State: queue.TurnState(j.State), Existing: existing, Message: j.Links.Message})
			return
		}
		st := a.startedRunning(j, turn, existing)
		st.Message = j.Links.Message
		writeJSON(w, http.StatusAccepted, st)
		return
	}
	if j.Hidden() {
		// A message offered as a note: its state, never a turn's.
		state, to := queue.MessageState(j)
		st := Started{Session: j.Session, Turn: j.Turn, State: state, Existing: existing,
			Message: j.Links.Message, Steer: j.Links.Steer, DeliveredTo: to}
		if state == queue.MessagePending {
			if st.Ahead, err = a.turnsAhead(j.ID); err != nil {
				a.internal(w)
				return
			}
		}
		writeJSON(w, http.StatusAccepted, st)
		return
	}
	if j.Ended != nil {
		a.notStarted(w, j)
		return
	}
	st := Started{Session: j.Session, Turn: j.Turn, State: queue.TurnSubmitted, Existing: existing, Message: j.Links.Message, Steer: j.Links.Steer}
	if j.Session != "" {
		if st.Ahead, err = a.turnsAhead(j.ID); err != nil {
			a.internal(w)
			return
		}
	}
	writeJSON(w, http.StatusAccepted, st)
}

// turnsAhead is how many jobs are ahead of this one in its workspace lane
// (Queue.TurnsAhead). A job stays in that count until it ends on control,
// including after its process has exited: the record's run.ended does not
// drop it. Another session's turn and a workspace action count when the
// lane says they block. A runner still has to be free to take the turn, and
// delegated work still waits for a place; this count is the lane only.
func (a *API) turnsAhead(job string) (int, error) {
	jobs, err := a.cfg.Queue.TurnsAhead(queue.DefaultTeam, job)
	if err != nil {
		return 0, err
	}
	return len(jobs), nil
}

// startedTurn is the job's turn once an attempt has started it, else "".
func startedTurn(j queue.Job) string {
	for _, at := range j.Attempts {
		if at.TurnStarted {
			return j.Turn
		}
	}
	return ""
}

// notStarted answers for a job that ended before its turn started: the
// refusal the runner recorded, with its status.
func (a *API) notStarted(w http.ResponseWriter, j queue.Job) {
	res, _ := queue.ReadResult(j.Result)
	switch {
	case j.State == queue.Failed && j.Reason == queue.ReasonSetup && res.Refused != "":
		status := res.Status
		if status < 400 || status > 599 {
			status = http.StatusInternalServerError
		}
		writeError(w, status, res.Refused)
	case j.State == queue.Cancelled:
		writeError(w, http.StatusConflict, "the turn was stopped before it started")
	default:
		writeError(w, http.StatusInternalServerError, "the turn ended before it started: "+queue.TurnState(j.State)+" "+j.Reason)
	}
}

// turnEnded says the record shows the turn ended: its job may still be
// finishing. A turn this record does not hold, as on a server whose runner
// keeps its own, is not known to have ended.
func (a *API) turnEnded(id string) bool {
	list, err := a.cfg.Store.Turns(store.TurnQuery{Turn: id, Limit: 1})
	return err == nil && len(list.Turns) == 1 && list.Turns[0].State != store.TurnWorking
}

// Stopping is the answer to a stop.
type Stopping struct {
	Session string `json:"session" doc:"The turn's session."`
	Turn    string `json:"turn" doc:"The turn being stopped. It reads canceled once its process tree has ended; a submitted turn at once."`
}

const (
	turnNotRunning = "this turn has ended, or it is not a turn of this service"
	noTurn         = "no such turn"
)

// POST /api/v0/turns/<id>/stop: a stop cancels the turn's job. A queued one
// ends at once; a running one's runner hears it on its next heartbeat and
// stops the turn's whole process tree.
func (a *API) stopTurn(w http.ResponseWriter, _ *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, id)
	switch {
	case err == nil:
		if j.Ended != nil || (started(j) && a.turnEnded(id)) {
			writeError(w, http.StatusConflict, turnNotRunning)
			return
		}
		if _, err := a.cfg.Queue.Cancel(queue.DefaultTeam, j.ID); errors.Is(err, queue.ErrClaimed) {
			writeError(w, http.StatusConflict, noteHeld)
			return
		} else if err != nil {
			a.internal(w)
			return
		}
		writeJSON(w, http.StatusAccepted, Stopping{turnSession(j), id})
		return
	case !errors.Is(err, queue.ErrNotFound):
		a.internal(w)
		return
	}
	recs, err := a.cfg.Store.After(0, store.Filter{Turn: id}, 1)
	if err != nil {
		a.internal(w)
		return
	}
	if len(recs) == 0 {
		writeError(w, http.StatusNotFound, noTurn)
		return
	}
	writeError(w, http.StatusConflict, turnNotRunning)
}
