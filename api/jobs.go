package api

// The runner protocol's routes. Package jobs serves them (Config.Jobs); they
// are listed here so they share the route table, the Host check and CORS,
// and are described from it.

import (
	"net/http"
	"strconv"

	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// jobsRoute hands a request to Config.Jobs.
func jobsRoute(a *API, w http.ResponseWriter, r *http.Request, _ string) {
	if a.cfg.Jobs == nil {
		writeError(w, http.StatusNotFound, "this service keeps no job queue")
		return
	}
	a.cfg.Jobs.ServeHTTP(w, r)
}

var (
	staleReply    = ok(http.StatusConflict, jobs.JobError{}, "The attempt is no longer current (stale is true): stop its work. Or, for events, a gap: send from next.")
	noAttempt     = fail(http.StatusNotFound, "No such attempt for this runner token, or this service keeps no job queue.")
	cutOff        = fail(http.StatusRequestTimeout, "The call was cut off, or took over 6 minutes to arrive. Nothing was decided: send it again.")
	noRunnerToken = fail(http.StatusUnauthorized, "A runner's token is required.")
)

// runnerRoutes are the runner protocol: how runners, one per machine, talk to
// control. Package jobs serves them, with their own tokens. They are
// described on their own (/api/v0/runner/openapi.json), never with the
// client API: the protocol is our binaries' own and may change freely.
var runnerRoutes = []route{
	{method: "GET", path: "/api/v0/runner/openapi.json", op: "runnerOpenapi",
		tag:     "Runners",
		summary: "Get this description",
		doc:     "This description of the runner protocol. The client API's is at /api/v0/openapi.json.",
		replies: []reply{ok(200, map[string]any{}, "This document.")},
		public:  true, self: true},
	{method: "POST", path: "/api/v0/runner/register", op: "registerRunner",
		tag:     "Runners",
		summary: "Register a runner",
		doc: "Add the built-in runner of agentbus up, with the enrollment token that agentbus up makes at each start, keeps in memory and never writes. The token adds one runner: once a runner has enrolled with it, every enroll is refused (401) until agentbus up makes a new one, which it does at each start of its runner. Every other machine joins by agentbus join (POST /api/v0/runner/join). " +
			"An enroll whose machine id names a machine with a runner seen in the last minute is refused (409) and adds nothing; a machine moves to a new runner while its runner is there only by agentbus join, with a code made for it. " +
			"The body is the runner's name, labels, capacity, protocol (control takes " + strconv.Itoa(jobs.MinProtocol) + " to " + strconv.Itoa(jobs.ProtocolVersion) + "; a runner of another gets 400; one of 26 gets no turn of an agent made from 0.7.8 on, which ends failed saying to update AgentBus there) and capabilities: its machine's id (machine: con_ and 16 hex digits, kept in folders.json in the state folder of the runner's own folder) and its folders, by reference. " +
			"A capabilities.role is refused (400): agentbus connector was retired in 0.5. The machine's id has one key, machine, here and in a job's spec. " +
			"The reply holds the runner's own token, this once, control's release, so a runner newer than control refuses to start, and the runner protocol control speaks (protocol), so a runner of 15 knows whether control serves its sessions' history.",
		body: jobs.EnrollRequest{},
		replies: []reply{ok(201, jobs.Enrolled{}, "The runner and its token."), badRequest,
			fail(http.StatusUnauthorized, "No enrollment token, another one, or one a runner has already enrolled with."),
			fail(http.StatusConflict, "The machine named has a runner now."), storeFailed},
		self: true, serve: jobsRoute},
	{method: "GET", path: "/api/v0/runner/join", op: "whoIsControl",
		tag:     "Runners",
		summary: "Ask which control this is",
		doc: "Control's id, before a machine joins or its runner starts, with no token. A machine keeps one runner folder for each control it joins, and finds the right one by this id, whatever address it reaches control by. " +
			"A runner folder from before 0.8.1 does not say whose it is, so its machine asks with a proof that it holds the token of a runner this control let in. The proof is a hash made of this control's id and of the token's own hash: it is no credential, and another control can do nothing with it. Nobody is told whether control knows a machine by its id. " +
			"It is refused (403) from a web page and never carries Access-Control-Allow-Origin.",
		query:   []param{{name: "proof", doc: "The proof, 64 hex digits. Another shape is refused (400)."}},
		replies: []reply{ok(200, jobs.ControlAnswer{}, "Which control this is."), badRequest, storeFailed},
		public:  true, self: true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/join", op: "joinMachine",
		tag:     "Runners",
		summary: "Join a machine",
		doc: "agentbus join (agentbus login does the same): a machine becomes a runner, with no token but a join code made ahead (join_code, POST /api/v0/runners/codes). The reply holds its runner token, this once. Nothing waits and nobody approves it: whoever made the code did. " +
			"The body is register's, as application/json, with the code and the machine's id (capabilities.machine). " +
			"The code is used up by the request, whatever comes of it. A code that names no machine adds a new one only; a machine control knows needs a code made for it, and then keeps its row, its turns at once and its sessions, and its old runner token stops working. " +
			"It is taken only from a program: a request that carries Origin, or a Sec-Fetch-Site other than none, as a web page's does, is refused (403), and the reply never carries Access-Control-Allow-Origin.",
		body: jobs.JoinRequest{EnrollRequest: jobs.EnrollRequest{Protocol: jobs.ProtocolVersion}},
		replies: []reply{ok(201, jobs.Enrolled{}, "The machine has joined: its runner and its token."), badRequest,
			fail(401, "The join code is wrong, used or expired, or its maker may no longer approve a machine."),
			fail(403, "The join code was made for another machine, or a web page asked."),
			fail(409, "Control knows the machine, and the join code was not made for it."),
			fail(415, "The body is not application/json."), storeFailed},
		public: true, self: true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/take", op: "takeWork",
		tag:     "Runners",
		summary: "Take work",
		doc: "Long poll, up to 30 seconds, for a job, with its new attempt and lease. " +
			"A runner of another runner protocol gets 400 saying so; an older one has the refusal kept on its row. " +
			"A job of a session goes to the runner that holds its workspace, and a job that names a machine (spec.machine) to that machine's runner only. " +
			"The body's lane says which of the runner's places the take is for: folders, a folder job of the runner's own machine (a typed folder's check), in one of the folder places its report names (inventory.folder_jobs), places of their own, so a check never waits behind running turns; " +
			"delegated, a turn an agent started, within the settings' limit; interactive, the person's own turns and the workspace jobs. " +
			"A runner is asked for work about once a second; one not seen for a minute is offline, and a session's turns wait in the queue until it is back. " +
			"A job of a kind the runner does not run ends as a setup failure with a one-sentence refused. " +
			"A folder job (spec.folder) names a path a person typed for that machine: the runner checks it is a directory it can read, registers it, and answers its reference in result.folder_ref, or refused. " +
			"The server never stores the path: it hands it out with the job from memory, so a job taken after the server restarted has none and is refused. A folder job no runner took within 15 seconds ends. " +
			"Control never reads or writes a folder; it knows one by its reference. " +
			"A take that names agents, the mark of the last homes it got (0 for none), is also answered 200 with no job when the saved agents have changed since: agents is the new mark, and homes every agent that needs a login of its own on the machine. The runner makes each one's home where the tool is installed, and reports it in logins with the line that logs it in.",
		body:    jobs.TakeRequest{Protocol: jobs.ProtocolVersion},
		replies: []reply{ok(200, jobs.TakenWork{}, "A job, or the homes to make."), {status: 204, doc: "Nothing to do.", empty: true}, badRequest, noAttempt, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/heartbeat", op: "runnerHeartbeat",
		tag:     "Runners",
		summary: "Send an idle heartbeat",
		doc: "Mark the runner seen and set its capacity, and say which report generation it holds. A restarted runner sends it with generation 0 to check the identity it saved, and counts on from the generation in the reply. " +
			"The runner probes its CLIs every probe_ms (from register and from every reply) and beats after each probe. It sends capabilities, its whole report, when the report changed, when the reply asks (report), and at least every 5 probe intervals; each whole report is a new generation, 1 more than the last, and a report the reply asked for is the body of the generation its beat named. " +
			"A restarted runner sends its first report, with no wall and no CLIs yet, before it takes any work. " +
			"A report replaces the one control holds; control stamps it reported by its own clock, and moves each row's since only when its login changed. Only a beat marked probed, sent right after the runner probed its CLIs, stamps the report reported; a report another loop or a folder job sends replaces it and leaves its age, so a stuck probe goes stale. " +
			"A report not newer than control's, or a beat of an older generation, gets 409 with the generation control holds, and nothing of it is kept. " +
			"A row named neither from the harness registry nor CUSTOM_ gets 400, and so does a known login (yes or no) for a harness whose entry has no status command. " +
			"A runner of an older protocol is answered 200 and kept seen; its take and register are refused, and the take keeps the refusal on its row (GET /api/v0/runners older_protocol).",
		body: jobs.RunnerBeat{Protocol: jobs.ProtocolVersion},
		replies: []reply{ok(200, jobs.RunnerBeatReply{}, "The runner, and what control holds of its report."), badRequest,
			fail(409, "Control holds a newer report generation: send the report again as a newer one."), noAttempt, storeFailed},
		self: true, serve: jobsRoute},
	{method: "GET", path: "/api/v0/runner/settings", op: "runnerSettings",
		tag:     "Runners",
		summary: "Read a turn's settings",
		doc: "The values the settings keep (home_files, the history budget), read fresh. " +
			"A runner reads them before each turn it starts, so every runner follows the server's settings, never its own files. " +
			"When they cannot be had (a server that cannot be reached, stored settings that cannot be used, or a server too old to serve this route), the turn does not start: the job fails with reason setup and its result says why. " +
			"A runner never falls back to a policy it read before, since a forbid rule just added on the server must hold. The reply carries settings_version, which the turn records on its turn.started.",
		replies: []reply{ok(200, settings.RunnerSettings{}, "The settings."), noAttempt,
			fail(http.StatusServiceUnavailable, "The server's settings cannot be used: error says why."), storeFailed},
		self: true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/ended", op: "runnerEnded",
		tag:     "Runners",
		summary: "Ask which turns ended",
		doc: "The process sweep. A runner tags every turn and command it starts with AGENTBUS_TURN (the turn's id, or the command's c_ id) and AGENTBUS_WORKSPACE in its environment. A runner that itself runs inside a turn (a scratch agentbus up) also sets AGENTBUS_WITHIN: that outer turn, after any it was within. " +
			"At start and then every minute, it reads the tags of its machine's running processes and asks here about those turns, the turns in AGENTBUS_WITHIN too. " +
			"The reply names each one this runner ran and holds no live attempt of: every attempt it made of the job has ended. The runner then stops every process that still carries that turn's tag, in AGENTBUS_TURN or AGENTBUS_WITHIN, SIGTERM and then SIGKILL after its grace. " +
			"A turn this runner never ran, or one no job names, is never in the reply, so a runner stops only its own. This covers a runner restart and a runner that stopped answering: what its turns left running ends once the record says so.",
		body:    jobs.EndedAsk{Turns: []string{"t_0123456789abcdef"}},
		replies: []reply{ok(200, jobs.EndedReply{}, "The turns that ended on this runner."), badRequest, noAttempt, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/start", op: "startAttempt",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Start an attempt",
		doc: "Taken to running, with a 30-second lease. A start sent again for the same attempt answers the same and renews the lease, as a heartbeat does. cancel in the reply says the job was asked to stop. " +
			"token is the attempt's turn token, minted by control: its agent's API token and nothing else. " +
			"stand_in is the agent's model credential in place of its sign-in or key: a runner that holds no secret gives its agent this, and the relay swaps it for the real credential; it is good nowhere else, and not the turn token. Both work while the attempt is current, until the turn's child exits. " +
			"attempt.own_login true says the turn runs on its tool's own login on the runner's machine: control sends no stand_in, the runner's gateway sends the agent's calls to the vendor and records them, and the runner sends them with the turn's record. Such an attempt gets signin only when the runner's report says the tool is not logged in there, and the runner then refuses the turn with it. " +
			"Control decides it once, at the attempt's first start, and keeps it on the attempt: a start sent again answers the same. " +
			"signin, when set, is why the agent cannot reach its model now, in a sentence that says what to do: a key control does not hold, or, with own_login, this runner's report saying the tool is not logged in here, such as Codex isn't logged in on build-box. Run `codex login` there, or give this agent a key. The runner refuses the turn with it before the agent starts. " +
			"agent_names are the saved agents' names by id, which a runner uses where a turn names the earlier turns' agents.",
		body:    jobs.AttemptCall{},
		replies: []reply{ok(200, jobs.AttemptStarted{}, "Running."), badRequest, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/heartbeat", op: "attemptHeartbeat",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Renew a lease",
		doc:     "Renew the attempt's 30-second lease. Send it every 2 seconds. cancel in the reply says the job was asked to stop. local_calls names the turn's calls of a server on the runner's own machine that wait, each until it has ended (GET .../calls/{call}). When control restarts, a running attempt gets a fresh lease, and a taken attempt not yet started is queued again, so its heartbeat is answered stale. After a sleep of control's machine or a stall, a gap of more than half a lease does not count against the lease; a shorter one does.",
		body:    jobs.AttemptCall{},
		replies: []reply{ok(200, jobs.AttemptBeat{}, "Renewed."), badRequest, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/notes/claim", op: "claimAttemptNotes",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Claim notes",
		doc: "Claim, for the attempt's turn, the notes that carry a message (a note with message), before a model call carries them. The reply names the notes the turn holds: give only those, and drop the rest (their message was cancelled, or runs as a turn of its own). " +
			"The finish settles each claim: delivered when it names the note in notes (a call that carried it got a 2xx), else released, and the message runs next. A turn that ends with no finish counts its claims as delivered.",
		body:    jobs.NoteClaim{},
		replies: []reply{ok(200, jobs.NoteClaim{}, "The notes the turn holds."), badRequest, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "GET", path: "/api/v0/runner/attempts/{id}/calls/{call}", op: "readLocalCall",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Read a local call",
		doc: "Protocol 20: one call of a server on the runner's own machine that the attempt's turn made through an integration. Control decided and recorded it, and the heartbeat's answer named it in local_calls. " +
			"The runner makes it once, at endpoint alone, which it checks is http on loopback, dials its own loopback, and follows no redirect. 404: nobody waits for it any more.",
		query:   []param{{name: "number", required: true, integer: true, min: 1, doc: "The current attempt's number, from take."}},
		replies: []reply{ok(200, integration.LocalCall{}, "The call."), noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/calls/{call}", op: "answerLocalCall",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Answer a local call",
		doc: "Protocol 20: what came of a local call, which ends the turn's wait for it: the server's answer, or failed, one word control has the sentence for. The first answer stands. " +
			"404: nobody waits for it any more. The body is at most 25 MiB; the text in it, 4 MiB.",
		body:    jobs.LocalAnswered{},
		replies: []reply{{status: 204, doc: "Taken.", empty: true}, badRequest, cutOff, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/events", op: "addAttemptEvents",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Send events",
		doc: "A batch of the attempt's events, numbered from offset, at most 500. A batch sent again stores nothing new; a gap gets 409 with next, the number to send from. " +
			"The events are the attempt's own: attempt.started, workspace.ready, workspace.changes, workspace.removed, turn.created, turn.refused, turn.stop, turn.unended and turn.ended. They stay in the queue, apart from the record, and no client route reads them.",
		body:    jobs.EventBatch{},
		replies: []reply{ok(200, jobs.EventBatchAck{}, "Stored."), badRequest, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/record", op: "attemptRecord",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Send a turn's record",
		doc: "A runner of a server sends its own record of the attempt's turn, while it runs and at its end, so the server's record holds the turn: " +
			"its session, prompt, model calls and how it ended. Each event keeps its id, and one already held is not stored again. " +
			"An event's folder (its path on the runner) is dropped; folder_ref stays. " +
			"Only the kinds a runner writes for a turn are taken: turn.started, model.*, tool.requested, tool.completed, tool.refused, tool.outside, turn.completed, " +
			"run.started, run.ended, context.added, history.missing, network.refused, schema.unexpected, replay.failed, call.refused and vendor.called; " +
			"and plan.usage, only for an attempt on its tool's own login (attempt.own_login from start), with plan.account absent or 64 hex digits: control sets plan.runner to the sending runner and drops plan.connection. " +
			"A batch with any other kind (control's own, such as tools.listed or session.renamed, a plan.usage of any other attempt, or a program's x.*) is refused whole with 400; so are turn.changed and turn.applied, which control writes from a finish. " +
			"Each event names the job's turn as turn, or, only on a probe (the harness's own check, such as Claude Code's quota call), no turn and the job's turn as run. " +
			"At most 500 events a call. One rule decides who records a call: the gateway that sends it to the vendor. " +
			"For an attempt on its tool's own login, the runner's gateway sent every call, so the runner sends every event of them, plan readings and probes included. " +
			"For any other attempt, control's relay carried the calls and recorded them, so a runner that holds no secret leaves out every event of a model call (one with an exchange) except the few only its own gateway makes: tool.refused, tool.outside, replay.failed, history.shortened, history.compacted and call.refused. " +
			"A runner keeps sending the attempt's record until control holds it all, after the attempt ended too (a call that outlasted the turn's end, or a runner that stopped mid-turn and started again): control takes a batch from the runner that ran the attempt, current or ended; another runner's gets 404, a wrong number 409. " +
			"Once the attempt ended, control holds the turn's run and its end, so it stores only a call's events (those with an exchange) and leaves the rest of the batch out: a run.ended sent after the end is not stored. " +
			"Every event must be of the session control assigned the job: a turn job's session, or for a review the one control named when it made the job. " +
			"Control stores a turn's run.ended only after the relay has recorded the turn's calls; it waits at most 5 seconds, then stores it with unsettled true. " +
			"When a turn's job has ended and the runner's run.ended never arrived, control writes it, unsettled, from the job's result; the record keeps one run.ended per run, so the runner's own, sent first, wins. " +
			"A record batch answered 5xx three times is given up: the runner's finish goes, and control closes the run whose end it did not get.",
		body:    jobs.RecordBatch{},
		replies: []reply{ok(200, jobs.RecordAck{}, "Stored."), badRequest, cutOff, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/read", op: "readAttemptHistory",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Read the session's history",
		doc: "Protocol 15: one read of the history of the session of the runner's own current attempt, from control's record, the one source of truth. " +
			"A runner reads its sessions' earlier turns here: own replay's reads (turn_start, turn_budget, session_turns, turn_calls, turn_incomplete, turn_closed, turn_notes, turn_end, turn_ran, call_context, reply) " +
			"and a turn start's (continuation, used_replay, transcript). It reads the turn it runs now from its own store, which records it first. " +
			"A read of another session, or of a call (exchange) of another session, gets 403; an attempt that is no longer current gets 409. " +
			"Each answer holds the field of its op; a call's request and its pieces, and a reply's message, go base64, byte for byte as control keeps them. " +
			"Control's record keeps no folder of another machine: a continuation's folder is the runner's, from the job it placed the turn in.\n\n" +
			"Protocol 29: three reads answer with a stream, application/x-ndjson, one HistoryEntry a line, written as control walks its record once: " +
			"turn_record (a turn's values and calls, and the turns before it that the replay needs), turn_starts (every turn's start, newest first) and turn_prompts (at most 10,000 turns' prompts, each text once). " +
			"A piece reference (n) names a piece sent earlier in the same stream. The last line is {\"end\":true}; a stream without it is not whole, and the runner reads it again. " +
			"One line keeps a single read's size limit; the stream has none. Control holds no lock or transaction of its store while it writes. " +
			"An error before the first line is a status as for any read; after it, control cuts the stream.",
		body:    jobs.HistoryRead{},
		replies: []reply{{status: 200, doc: "The read, or the stream of a stream read, such as the end of a turn_record:\n\n" + historyStreamExample, body: jobs.HistoryAnswer{}, lines: jobs.HistoryEntry{}}, badRequest, fail(403, "Another session than the attempt's."), noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/file", op: "getAttemptFile",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Fetch an agent's file",
		doc: "Protocol 29: the bytes of one file of the turn's agent, by the hash the attempt's start named in agent.files. The runner checks them against the hash, writes them into the agent's home, and asks only for what the home does not hold as control has it. " +
			"Only the files this attempt's start named are given: any other hash gets 403 in the same words, held by control or not. " +
			"410: control's file store does not hold the file whole any more, and no try again gives it; the turn ends failed before its agent starts.",
		body:    jobs.FileAsk{},
		replies: []reply{{status: http.StatusOK, doc: "The file's bytes.", bytes: true}, badRequest, fail(403, "The attempt's start named no file of that hash."), noAttempt, staleReply, fail(410, "Control's file store does not hold the file whole any more."), storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/record/held", op: "heldOfTurn",
		tag:     "Attempts",
		summary: "Ask what control lacks of a turn",
		doc: "Protocol 15: what control does not hold of one turn the runner ran and that has ended there, of the events, calls and replies named, at most 2000 of each. " +
			"An event is held by its id, in the turn or as a probe naming it as its run; a model call's event the runner's gateway made is held too when control holds as many events of the same kind and call in the turn as the runner does, since control's relay recorded the call under ids of its own. " +
			"Each event of a call names that count for the whole turn (of), so a turn sent in several asks is checked against all of it. " +
			"A call or a reply is held when control keeps that exchange's request or reply. " +
			"The runner removes a turn from its own store only when control lacks nothing of it. A turn this runner did not run, or one it still runs, gets 403. " +
			"The reply names how many of the ask's names were checked (checked); the runner takes it as an answer only when that is every name it asked, so a reply that is empty, or not this one, never reads as nothing lacking. " +
			"The check stops when the runner closes the request, and answers 503.",
		body:    jobs.HeldAsk{},
		replies: []reply{ok(200, store.Lacking{}, "What control lacks; nothing when it holds all of it."), badRequest, fail(403, "Not an ended turn of this runner."), noRunnerToken, fail(http.StatusServiceUnavailable, "The runner closed the request: the check stopped."), storeFailed},
		self:    true, serve: jobsRoute},
	{method: "POST", path: "/api/v0/runner/attempts/{id}/finish", op: "finishAttempt",
		idDoc:   "The attempt id, from take. Another shape gets 404.",
		tag:     "Attempts",
		summary: "Finish an attempt",
		doc: "End the attempt and its job: finished, failed or cancelled, with status, reason, result and last_seq. The same finish again gets the same answer. " +
			"Control saves the finish in its queue first, then its one finisher stores what the job did as an event and ends the job with that event's id in place of the outcome: " +
			"a removal's result.removed becomes files.removed (result.removed_event), and a folder check's references folder.registered. " +
			"A job is never finished before its outcome is in the record. Once saved, the finish is the attempt's only one: another with a different result gets 409, and the lease no longer counts. " +
			"The answer is 200 once the job has ended, however long that takes (control sets no limit; a caller that leaves first gets nothing), and 500 when the record could not be written; the finish is saved either way, so send the same finish again. If control stops in between, it ends the job when it starts again.",
		body:    jobs.FinishCall{},
		replies: []reply{ok(200, queue.Job{}, "The job, ended."), badRequest, cutOff, noAttempt, staleReply, storeFailed},
		self:    true, serve: jobsRoute},
}

// historyStreamExample is the end of a turn_record stream: a call's pieces,
// the call that names them, and the last line.
const historyStreamExample = "```\n" + `{"piece":{"hash":"4322c668…","json":"eyJ0eXBlIjoidGV4dCIsInRleHQiOiJzeXMifQ=="}}
{"piece":{"hash":"d9351668…","json":"eyJyb2xlIjoidXNlciIsImNvbnRlbnQiOiJjYWxsIDEifQ=="}}
{"turn":"t1","call":{"exchange":"x-0001","found":true,"session":"s","vendor":"anthropic","request":"eyJtb2RlbCI6Im0ifQ==","pieces":[{"k":"system","n":0},{"k":"message","l":"user","n":1}]},"reply":{"status":200,"stop":"tool_use","n":2}}
{"end":true}
` + "```"
