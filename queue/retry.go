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
// to (the policy's), when it continues such a turn. Without it, asked work
// is not continued: a cap is never read as off.
func (q *Queue) ReadRetryLimitsWith(r func() (Limits, error)) { q.retryLimits = r }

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
	// ReasonSuperseded: a continue that never ran, because a turn made
	// later in its session continues the session instead.
	ReasonSuperseded = "superseded"
)

// A continue runs only while the turn it continues is its session's newest.
// A turn made later in the session (the person sends the work again, or
// something else) continues the session itself: own replay gives it what the
// failed turn did and the note that it did not finish. So a session that has
// a turn waiting when a turn fails gets no continue (continueTurn), and a turn
// made in a session ends every continue still queued there (createAt), which
// would otherwise run after it, tell its model that its last turn could not
// reach the vendor, and do the work again.

// supersedeContinues ends the continues of session still queued, other than
// keep, in the transaction that makes keep: they never ran.
func supersedeContinues(tx *sql.Tx, team, session, keep string, now int64) error {
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, updated = ?, ended = ?
		WHERE team = ? AND session = ? AND kind = ? AND state = ? AND id != ? AND json_extract(links, '$.retry') IS NOT NULL`,
		Cancelled, ReasonSuperseded, now, now, team, session, KindTurn, Queued, keep); err != nil {
		return fmt.Errorf("queue: end continues: %w", err)
	}
	return nil
}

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
	// A turn already waiting in the session continues it.
	var later int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND session = ? AND kind = ? AND id != ? AND state IN ('queued','taken','running')`,
		j.Team, session, KindTurn, j.ID).Scan(&later); err != nil {
		return "", fmt.Errorf("queue: read session: %w", err)
	}
	if later > 0 {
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
	if c := j.Links.Chain; c != nil && c.By != "" {
		if q.retryLimits == nil {
			return ReasonUnreachable, nil
		}
		lim, err := q.retryLimits()
		if err != nil {
			return ReasonUnreachable, nil
		}
		var le *LimitError
		switch err := q.checkBudget(tx, j.Team, j.Tree, j.Links, &lim); {
		case errors.As(err, &le), errors.Is(err, ErrBadState):
			return ReasonUnreachable, nil
		case err != nil:
			return "", err
		}
	}
	spec := j.Spec
	spec.Session, spec.Prompt = ids.SessionID(session), ContinuePrompt
	spec.AllowOnce = nil // allowed for that turn only
	// The same tree and the same asker as the turn it continues, so lanes and
	// caps read it as they read that turn; not the result it delivered, so it
	// is never counted as a second delivery of it.
	links := Links{Chain: j.Links.Chain, Retry: &Retry{Of: j.Turn, First: first, Try: try}}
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
	at := nanos(now)
	if _, err := tx.Exec(`INSERT INTO jobs(id, team, kind, state, request_hash, spec, links, turn, session, created, updated, tree, not_before)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, NewID("job_"), j.Team, KindTurn, Queued, hash, string(sb), string(lb), NewID("t_"),
		session, at, at, tree, nanos(now.Add(p.wait(try)))); err != nil {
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
