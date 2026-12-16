package queue

// The budget of a request tree. A turn belongs to one request tree, recorded
// on its job when the job is made (treeOf, jobs.tree) and never changed. The
// cap on work agents ask for, [limits] max_cost_usd_per_tree in the settings,
// is counted by turn per tree from that record, never by session: a session
// may hold turns of several trees (a person's own, and a turn an agent of
// another tree asked for there), and only a tree's own turns count against
// it. It is checked in one place, create (checkBudget), which every job goes
// through: work a turn asks for, a reply delivered to it, a reply an on it
// registered delivers, a turn continuing another session. So no path can make
// a job and skip it. Asked work is held to it again when it is taken (capTx)
// and when it is retried (retry.go), with the policy's cap as it is then: a
// job waits, and what its tree spent while it waited counts.
//
// A check reads what was spent, which is known only after a call returns, so
// asks accepted together all see the same remainder (#392: three asks in
// three lanes, $0.90 of $1.00 spent, all three start). [limits]
// hold_usd_per_turn closes that: a turn the cap binds holds that much against
// its tree from when its job is made (holdOf, jobs.held_usd) until the job
// ends. While it has not ended it counts the larger of what it spent and its
// hold; once ended, what it spent. A new job is refused when the tree has
// spent the cap, or when what it counts with holds, plus the new hold, passes
// it. The hold is a job column, counted by the job's state, so every path
// that ends a job releases it and a crash leaves none behind. Hold 0 is the
// rule without holds. The queue has one writer (_txlock=immediate), so two
// jobs of one tree are never both checked against the same count. The hold
// is a flat amount, not a price: it binds models with no price too.
//
// A call whose events reach control after its turn's job ended (jobs/record.go,
// late) is not held for: the hold is released when the job ends, and the
// call's cost counts once it is recorded.
//
// Prior art: Kubernetes ResourceQuota counts the requests of every pod "in a
// non-terminal state", not what pods use; a pod past the quota is refused when
// it is made. Here a job not ended is a pod not terminal, and its hold is its
// request.
//
// The three count caps (depth, turns per turn, turns per tree) retired in
// 0.6.11 (his call, 2026-12-03): from 11-23 to 12-01 every refusal they gave
// blocked real work and none stopped a loop.
//
// Prior art, for the shape: LiteLLM records each request's spend against the
// entities it belongs to and checks every budget in one door (common_checks,
// proxy/auth/auth_checks.py). Here the entity is the tree, the record of spend
// is the model.responded events of its turns, and the door is create.
//
// (2026-11-25, replacing three rounds of case fixes: a delivery to an empty
// session started a fresh tree; a session watching itself was held to the job
// caps but never the cost cap; and the cost was summed per session, so
// continuing another session counted that session's whole earlier cost.)

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Limits are the caps on asked work: [limits] as the asking turn's rules say,
// the rules it took at its start, read by the API, which passes them here. An
// on's limits column written before 0.6.11 also holds max_depth, max_per_turn
// and max_per_tree: they are read past, so they bind nothing.
type Limits struct {
	// MaxCostUSD: what the turns of one request tree may cost in all before
	// it gets no more turns. 0 is off.
	MaxCostUSD float64 `json:"max_cost_usd,omitempty"`
	// HoldUSD: what each turn the cap binds holds against its tree's cap
	// until it ends. 0 holds nothing. It binds only while MaxCostUSD is on.
	HoldUSD float64 `json:"hold_usd,omitempty"`
}

// holdOf is what a new job of kind holds against its tree's cost cap under
// budget: a turn's hold, while the cap is on. A command holds nothing: it
// calls no model.
func holdOf(kind string, budget *Limits) float64 {
	if kind != KindTurn || budget == nil || budget.MaxCostUSD <= 0 || budget.HoldUSD <= 0 {
		return 0
	}
	return budget.HoldUSD
}

// LimitError is a cap on asked work that was reached. Its text says which,
// in fixed wording.
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return e.Msg }

// CostReader sums what the turns named cost, from the record (the cost_usd of
// their model.responded events).
type CostReader func(turns []string) (float64, error)

// ReadCostWith sets how the queue reads what turns cost, for the cost cap.
// Set it before the queue is used. A queue without one refuses any job a cost
// cap binds, rather than read it as free.
func (q *Queue) ReadCostWith(r CostReader) { q.cost = r }

// treeOf is the request tree a new job of kind belongs to: for a turn, the
// root its chain names, or, for a turn of no tree yet (the person's own, or a
// reply to the person's own session from its own turn), its session, which it
// roots. Other jobs (applies, folders) belong to none.
func treeOf(kind string, links Links, session string) string {
	if kind == KindExec && links.Chain != nil {
		return links.Chain.Root // a command is in the tree of the turn that asked for it
	}
	if kind != KindTurn {
		return ""
	}
	if links.Chain != nil && links.Chain.Root != "" {
		return links.Chain.Root
	}
	return session
}

// checkBudget refuses a new job of tree that would pass a cap of budget. nil
// budget is work no cap binds. Every job a cap binds, asked or delivered, is
// held to the cost cap. hold is what the job holds (holdOf), and skip a job
// left out of the count: the job itself when it is taken, or the turn a new
// one continues. It runs in the job's own transaction.
func (q *Queue) checkBudget(tx *sql.Tx, team, tree string, links Links, budget *Limits, hold float64, skip string) error {
	if budget == nil {
		return nil
	}
	if tree == "" {
		return ErrBadState // a cap binds only a turn, and every turn has a tree
	}
	if c := links.Chain; c != nil && c.By != "" && c.Depth < 1 {
		return ErrBadState // asked work is at least one level below the person's turn
	}
	return q.checkCost(tx, team, tree, budget.MaxCostUSD, hold, skip)
}

// checkCost refuses a new job of tree once the turns of tree have cost max or
// more, or when what they count with their holds, plus hold, passes max. A
// job not ended counts the larger of what its turn spent and its hold; skip
// is not counted. 0 is off.
func (q *Queue) checkCost(tx *sql.Tx, team, tree string, max, hold float64, skip string) error {
	if max <= 0 {
		return nil
	}
	if q.cost == nil {
		return fmt.Errorf("queue: no cost reader for the cost cap")
	}
	rows, err := tx.Query(`SELECT turn FROM jobs WHERE team = ? AND tree = ? AND turn IS NOT NULL`, team, tree)
	if err != nil {
		return fmt.Errorf("queue: list tree turns: %w", err)
	}
	var turns []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return fmt.Errorf("queue: list tree turns: %w", err)
		}
		turns = append(turns, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: list tree turns: %w", err)
	}
	cost, err := q.cost(turns)
	if err != nil {
		return err
	}
	if cost >= max {
		return &LimitError{fmt.Sprintf("work started from one session may cost at most $%.2f in all, and it has cost $%.2f (Cost per request tree in Settings, Limits)", max, cost)}
	}
	if hold <= 0 {
		return nil
	}
	held, err := q.heldOver(tx, team, tree, skip)
	if err != nil {
		return err
	}
	// Dollars are summed as floats: a sum that reaches the cap exactly
	// (0.2 + 0.4 + 0.4) may read a little above it, which is not past it.
	if cost+held+hold > max+1e-9 {
		return &LimitError{fmt.Sprintf("work started from one session may cost at most $%.2f in all; it has cost $%.2f, its turns that have not ended hold $%.2f more, and this turn would hold $%.2f (Cost per request tree and Hold per turn in Settings, Limits)", max, cost, held, hold)}
	}
	return nil
}

// heldOver is what the jobs of tree that have not ended hold beyond what
// their turns have spent so far: for each, its hold less its turn's cost,
// when that is more than 0. skip is not counted. Only jobs with a hold are
// read, and they are few: those queued or running now.
func (q *Queue) heldOver(tx *sql.Tx, team, tree, skip string) (float64, error) {
	rows, err := tx.Query(`SELECT COALESCE(turn, ''), held_usd FROM jobs WHERE team = ? AND tree = ? AND held_usd > 0
		AND state IN ('queued','taken','running') AND id != ?`, team, tree, skip)
	if err != nil {
		return 0, fmt.Errorf("queue: list tree holds: %w", err)
	}
	type hold struct {
		turn string
		usd  float64
	}
	var holds []hold
	for rows.Next() {
		var h hold
		if err := rows.Scan(&h.turn, &h.usd); err != nil {
			rows.Close()
			return 0, fmt.Errorf("queue: list tree holds: %w", err)
		}
		holds = append(holds, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("queue: list tree holds: %w", err)
	}
	var over float64
	for _, h := range holds {
		spent := 0.0
		if h.turn != "" {
			if spent, err = q.cost([]string{h.turn}); err != nil {
				return 0, err
			}
		}
		over += max(0, h.usd-spent)
	}
	return over, nil
}

// capTx ends job id, queued, failed with the cost cap's message when it is
// work an agent asked for and its tree has spent the cap the policy sets now:
// true when it ended it. create checked the cap when the job was made, but a
// job waits behind its session's turns, and asks accepted one after another
// all pass before any of them has spent anything (#392). So the cap is read
// again here, as a retry reads it (retry.go), before the job takes a place.
// The job's own hold, made when it was asked for, is counted once: the cap is
// passed when the tree's other holds and its own pass it. A queue that cannot
// read the policy's caps (no ReadRetryLimitsWith, or a policy that cannot be
// read now) leaves it to create's check, which held the job to the asking
// turn's caps: an error here would stop every take of the runner, not only
// this job's.
func (q *Queue) capTx(tx *sql.Tx, id string, now time.Time) (bool, error) {
	if q.retryLimits == nil {
		return false, nil
	}
	j, err := scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if err != nil {
		return false, fmt.Errorf("queue: read job: %w", err)
	}
	if c := j.Links.Chain; c == nil || c.By == "" || (j.Kind != KindTurn && j.Kind != KindExec) {
		return false, nil
	}
	lim, err := q.retryLimits()
	if err != nil {
		return false, nil
	}
	var le *LimitError
	switch err := q.checkBudget(tx, j.Team, j.Tree, j.Links, &lim, j.HeldUSD, j.ID); {
	case errors.As(err, &le):
	case errors.Is(err, ErrBadState):
		return false, nil
	default:
		return false, err
	}
	res, _ := json.Marshal(Result{Refused: le.Msg, Status: 403}) // 403 Forbidden, as the API answers a new ask past the cap
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ? WHERE id = ? AND state = 'queued'`,
		Failed, ReasonSetup, string(res), nanos(now), nanos(now), id); err != nil {
		return false, fmt.Errorf("queue: write job: %w", err)
	}
	return true, nil
}

// limitsColumn is budget as an on keeps it: NULL for none.
func limitsColumn(budget *Limits) any {
	if budget == nil {
		return nil
	}
	b, _ := json.Marshal(budget)
	return string(b)
}

// limitsOf reads an on's limits column back.
func limitsOf(col sql.NullString) (*Limits, error) {
	if !col.Valid || col.String == "" {
		return nil, nil
	}
	var l Limits
	if err := json.Unmarshal([]byte(col.String), &l); err != nil {
		return nil, fmt.Errorf("queue: read on limits: %w", err)
	}
	return &l, nil
}
