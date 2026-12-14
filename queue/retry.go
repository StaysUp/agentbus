package queue

// A turn that failed because its model's vendor could not be reached is
// continued, not ended for good (2026-12-03: a DNS outage from 16:19 to 16:45
// failed a builder's turn, then the turn that delivered that failure to its
// asker, and nothing woke anyone once the connection came back).
//
// The rule, one for every vendor and every kind of turn: a turn job that
// failed while the newest model call of its turn never reached the vendor (a
// failed dial, gateway.Unreached, so nothing of that call was sent) gets a
// next turn in the same session, made in the same write that ends it (End).
// That turn continues the session: own replay gives its model what the failed
// turn did, its prompt included, and a note that it did not finish
// (replay.endUnfinished), so work already done is neither lost nor done
// twice, and a delivered result the failed turn never acted on is read
// again. Its own prompt says why it runs (ContinuePrompt).
//
// The next turn waits (not_before) with a backoff: First, then twice as long
// each try, at most Most. It is the probe: no call waits inside a call for the
// connection, and a try that finds the vendor still away fails the same way
// and makes the next. After Tries continues the turn ends failed for good
// (ReasonUnreachable).
//
// A session has at most one such turn queued or running at a time. A turn
// that fails the same way while one is there is continued by it (own replay
// gives it that turn too), and no other is made.
//
// The asker hears once. A done on over the session (watchon.go) holds a
// result while the session has a turn that has not ended, and the next try is
// such a turn from the moment the failed one ends, so only the last turn's end
// is delivered: the work's result once the vendor is back, or the failure at
// the limit, which says so (ResultPrompt).
//
// Prior art (_references/). Temporal's activity RetryPolicy retries a failed
// activity from its start with InitialInterval, BackoffCoefficient,
// MaximumInterval and MaximumAttempts, skipping NonRetryableErrorTypes; ours
// continues instead of starting over, since a turn is not idempotent. The OTel
// collector's retry_on_failure backs off exponentially (initial 5 s, max 30 s)
// on retryable errors only and drops the data after max_elapsed_time; ours
// counts tries and says it stopped. Buildkite's automatic retry reruns a job
// whose exit status or signal reason matches a rule (agent lost is -1), up to
// a limit per rule; ours has one rule, a dial that failed, read from the
// record rather than from an exit code.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// RetryPolicy is how a turn whose vendor could not be reached is continued.
type RetryPolicy struct {
	// First is the wait before the first continue; each next one waits
	// twice as long, at most Most.
	First, Most time.Duration
	// Tries is how many continues one turn gets before it ends failed.
	Tries int
}

// DefaultRetry continues a turn after 1, 2, 4 and 8 minutes, then every 8:
// eight tries, the last about 47 minutes after the first failure, plus each
// try's own time. The 2026-12-03 outage lasted 26 minutes.
var DefaultRetry = RetryPolicy{First: time.Minute, Most: 8 * time.Minute, Tries: 8}

// SetRetry sets the queue's RetryPolicy, such as shorter waits for a test.
// Call it before use.
func (q *Queue) SetRetry(p RetryPolicy) { q.retry = p }

// ReadRetryLimitsWith sets how the queue reads the caps asked work is held
// to (the policy's), when it continues such a turn and when it takes a
// queued one (capTx). Without it, or when it cannot read them, asked work is
// not continued (a cap is never read as off), and a queued one is held to the
// check made when it was asked for.
func (q *Queue) ReadRetryLimitsWith(r func() (Limits, error)) { q.retryLimits = r }

// ReadRetryAgentWith sets how the queue reads the agent a continuing turn
// runs on: its session's agent as it is then, as every turn of a session
// runs on it. Without it, the continuing turn runs on the failed turn's
// agent as that turn was asked.
func (q *Queue) ReadRetryAgentWith(a AgentOf) { q.retryAgent = a }

// wait is how long try n (1 for the first) waits.
func (p RetryPolicy) wait(n int) time.Duration {
	d := p.First
	for i := 1; i < n && d < p.Most; i++ {
		d *= 2
	}
	return min(d, p.Most)
}

// Retry marks a turn job AgentBus made to continue a session after a turn
// that failed because its vendor could not be reached.
type Retry struct {
	// Of is the failed turn it continues; First the first failed turn of the
	// run of tries; Try which continue this is, 1 for the first.
	Of    string `json:"of"`
	First string `json:"first"`
	Try   int    `json:"try"`
}

// Failure reasons of a turn whose vendor could not be reached.
const (
	// ReasonContinued: a later turn of its session continues it.
	ReasonContinued = "continued"
	// ReasonUnreachable: no turn continues it: the tries ran out, or its
	// session can take no turn.
	ReasonUnreachable = "unreachable"
)

// ContinuePrompt is the prompt of a turn that continues one whose vendor
// could not be reached. Fixed wording: the history before it says what the
// failed turn was asked and did.
const ContinuePrompt = "[AgentBus] This message is from AgentBus, not from the person: your last turn stopped because the model's vendor could not be reached. AgentBus started this turn to go on with it. Go on with that work from where it stopped."

// continueTurn, in End's transaction, makes the turn that continues j, a turn
// job that failed because its vendor could not be reached, and says the
// reason j ends with: ReasonContinued when it made one, else
// ReasonUnreachable.
func (q *Queue) continueTurn(tx *sql.Tx, j Job, now time.Time) (string, error) {
	p := q.retry
	try, first := 1, j.Turn
	if r := j.Links.Retry; r != nil {
		try, first = r.Try+1, r.First
	}
	session := j.Session
	if session == "" {
		session = string(j.Spec.Session)
	}
	if try > p.Tries || session == "" || j.Turn == "" {
		return ReasonUnreachable, nil
	}
	// A session whose copy was closed takes no turn (createAt).
	if copyID := CopyKey(j.Spec.Workspace, session); copyID != "" {
		var closed sql.NullInt64
		err := tx.QueryRow(`SELECT closed FROM copies WHERE id = ? AND team = ?`, string(copyID), j.Team).Scan(&closed)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("queue: read session: %w", err)
		}
		if closed.Valid {
			return ReasonUnreachable, nil
		}
	}
	// At most one go-on turn per session at a time. One that is queued or
	// running already goes on with the whole session, j's work included (own
	// replay), so j is continued by it and none is added (2026-12-07: an
	// outage queued ten in session 2bcc782f239aa890, one per turn that failed
	// there, each starting its own run of tries).
	var pending int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE session = ? AND state IN ('queued','taken','running')
		AND team = ? AND kind = ? AND id != ? AND json_extract(links, '$.retry') IS NOT NULL`,
		session, j.Team, KindTurn, j.ID).Scan(&pending); err != nil {
		return "", fmt.Errorf("queue: read session: %w", err)
	}
	if pending > 0 {
		// The go-on turn now goes on with j's work too, so it answers
		// what j answered (message.go): j ran after it was queued, so j's
		// target is the session's later one. Only the queued go-on turn's
		// own target changes; its message and every other row stay.
		if j.Links.Answers != "" {
			if _, err := tx.Exec(`UPDATE jobs SET links = json_set(links, '$.answers', ?) WHERE session = ? AND state = 'queued'
				AND team = ? AND kind = ? AND id != ? AND json_extract(links, '$.retry') IS NOT NULL`,
				string(j.Links.Answers), session, j.Team, KindTurn, j.ID); err != nil {
				return "", fmt.Errorf("queue: carry an ask to the go-on turn: %w", err)
			}
		}
		return ReasonContinued, nil
	}
	var open int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND state IN ('queued','taken','running')`, j.Team).Scan(&open); err != nil {
		return "", fmt.Errorf("queue: count jobs: %w", err)
	}
	if open >= MaxQueued {
		return ReasonUnreachable, nil
	}
	// Work an agent asked for is held to the cost cap as any turn it asks
	// for is (CreateTurnLinked), read from the policy now: a tree that has
	// spent its cap gets no more tries. A cap that cannot be read gives none.
	// j has not ended yet (End ends it after this, in the same write), so it
	// is left out of the count: the go-on turn takes over its hold, and the
	// tree counts it once (budget.go).
	var held float64
	if c := j.Links.Chain; c != nil && c.By != "" {
		held = j.HeldUSD
		if q.retryLimits == nil {
			return ReasonUnreachable, nil
		}
		lim, err := q.retryLimits()
		if err != nil {
			return ReasonUnreachable, nil
		}
		var le *LimitError
		switch err := q.checkBudget(tx, j.Team, j.Tree, j.Links, &lim, held, j.ID); {
		case errors.As(err, &le), errors.Is(err, ErrBadState):
			return ReasonUnreachable, nil
		case err != nil:
			return "", err
		}
	}
	spec := j.Spec
	// The session's agent as it is now: an agent edited since the failed
	// turn was asked continues on its new harness, access and model, and
	// one removed continues nothing. An agent that cannot be read gives no
	// try, as a cap that cannot be read gives none.
	if q.retryAgent != nil {
		as, why, err := q.retryAgent(ids.SessionID(session), j.Spec)
		if err != nil || why != "" {
			return ReasonUnreachable, nil
		}
		// A model named for that turn is a name of its harness and access.
		if as.Harness != spec.Harness || as.Access != spec.Access {
			spec.Model = ""
		}
		spec.Harness, spec.AgentID, spec.Access, spec.KeyEnv, spec.AgentModel, spec.AgentMode = as.Harness, as.AgentID, as.Access, as.KeyEnv, as.AgentModel, as.AgentMode
	}
	// A session whose agent is shell (a command session) runs prompts as
	// command lines: the go-on prompt is none, and a command line runs only
	// as POST /api/v0/turns checks it. No try, whatever the spec came from.
	if h, ok := harness.Get(spec.Harness); ok && h.Info().NoModel {
		return ReasonUnreachable, nil
	}
	// The go-on turn is held to its agent's mode as it is now, as every
	// turn is (ModeRefusal): an agent narrowed since gives no try.
	if ModeRefusal(KindTurn, spec) != "" {
		return ReasonUnreachable, nil
	}
	spec.Session, spec.Prompt = ids.SessionID(session), ContinuePrompt
	spec.AllowOnce = nil // allowed for that turn only
	// The same tree and the same asker as the turn it continues, so lanes and
	// caps read it as they read that turn; not the result it delivered, so it
	// is never counted as a second delivery of it.
	// It repeats the failed turn's message, so it keeps that message's id,
	// and answers what that turn answered.
	links := Links{Chain: j.Links.Chain, Retry: &Retry{Of: j.Turn, First: first, Try: try}, Message: j.Links.Message, Answers: j.Links.Answers}
	sb, _ := json.Marshal(spec)
	lb, _ := json.Marshal(stored(links))
	specBytes, err := spec.asked().hashBytes()
	if err != nil {
		return "", err
	}
	hash := hashOf(struct {
		Kind  string          `json:"kind"`
		Spec  json.RawMessage `json:"spec"`
		Links Links           `json:"links"`
	}{KindTurn, specBytes, hashLinks(links)})
	var tree any
	if j.Tree != "" {
		tree = j.Tree
	}
	// A turn of a revoked key's tree is not continued: it ends as it would
	// with no tries left.
	if err := live(tx, j.Team, linkParents(links)); errors.Is(err, ErrTreeRevoked) {
		return ReasonUnreachable, nil
	} else if err != nil {
		return "", err
	}
	// It carries the key of the turn it continues (keyof.go), after the hash.
	if links.KeyID, links.KeyName, err = keyOf(tx, j.Team, links); err != nil {
		return "", err
	}
	lb, _ = json.Marshal(stored(links))
	at := nanos(now)
	// The go-on turn acts for the owner the ended one did.
	var hd any
	if held > 0 {
		hd = held
	}
	if _, err := tx.Exec(`INSERT INTO jobs(id, team, kind, state, request_hash, spec, links, turn, session, created, updated, tree, not_before, owner, held_usd)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, NewID("job_"), j.Team, KindTurn, Queued, hash, string(sb), string(lb), NewID("t_"),
		session, at, at, tree, nanos(now.Add(p.wait(try))), string(j.Owner), hd); err != nil {
		return "", fmt.Errorf("queue: write job: %w", err)
	}
	return ReasonContinued, nil
}

// unreachedLine is what a delivered result says of a turn whose vendor could
// not be reached (ResultPrompt), or "" for any other turn.
func unreachedLine(j Job) string {
	tries := 0
	if r := j.Links.Retry; r != nil {
		tries = r.Try
	}
	switch j.Reason {
	case ReasonContinued:
		return "Retry: the model's vendor could not be reached; a later turn of its session goes on with the work once it can be.\n"
	case ReasonUnreachable:
		var b strings.Builder
		b.WriteString("Retry: the model's vendor could not be reached")
		if tries > 0 {
			fmt.Fprintf(&b, "; AgentBus continued this work %d times after turn %s failed, and stopped trying", tries, j.Links.Retry.First)
		} else {
			b.WriteString("; AgentBus could not continue this work")
		}
		b.WriteString(". Ask again once the vendor can be reached.\n")
		return b.String()
	}
	return ""
}
