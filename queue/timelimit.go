package queue

import "fmt"

// The time limit of a turn no person started (#487, 2026-12-16). A turn an
// agent asked for, or one AgentBus started to deliver a result, may have
// nobody watching it: stuck, it would hold its workspace's lane and a
// turns-at-once place until a person pressed Stop. So every such turn job is
// made with a time limit ([limits] max_minutes_per_agent_turn), in one place,
// create, which every turn job but a retry's goes through; a retry keeps the
// limit of the turn it continues (retry.go copies its spec). The runner
// already ends a turn at Spec.TimeLimit. A person's own turns (the cockpit,
// the command line, an API key) get none, and a limit the caller set
// (timeout_minutes) is kept as it is.

// TurnLimitReader reads the most seconds a turn an agent or AgentBus started
// may run, as the policy says now; 0 is no limit.
type TurnLimitReader func() (int64, error)

// ReadTurnLimitWith sets how the queue reads the time limit of a turn no
// person started. Set it before the queue is used. A queue without one gives
// such turns no limit.
func (q *Queue) ReadTurnLimitWith(r TurnLimitReader) { q.turnLimit = r }

// startedByAgent says a new turn job of links was started by an agent or by
// AgentBus, not by a person: an agent's token asked for it (Chain.By), it
// carries a result an on delivers (ResultOf), or an on queued it (Because).
func startedByAgent(links Links) bool {
	return (links.Chain != nil && links.Chain.By != "") || links.ResultOf != nil || links.Because != nil
}

// timeLimitOf is the TimeLimit a new job of kind is made with: the caller's
// when it set one, else the policy's for a turn no person started, else none.
func (q *Queue) timeLimitOf(kind string, spec Spec, links Links) (int64, error) {
	if kind != KindTurn || spec.TimeLimit > 0 || q.turnLimit == nil || !startedByAgent(links) {
		return spec.TimeLimit, nil
	}
	s, err := q.turnLimit()
	if err != nil {
		return 0, fmt.Errorf("queue: read the turn time limit: %w", err)
	}
	return max(s, 0), nil
}

// TimedOutWhy is how a turn ended by its time limit of limit seconds ended,
// in fixed wording: what a turn's error and a delivered result say.
func TimedOutWhy(limit int64) string {
	switch {
	case limit <= 0:
		return "it ran past its time limit and was stopped"
	case limit == 60:
		return "it ran past its time limit of 1 minute and was stopped"
	case limit%60 == 0:
		return fmt.Sprintf("it ran past its time limit of %d minutes and was stopped", limit/60)
	default:
		return fmt.Sprintf("it ran past its time limit of %d seconds and was stopped", limit)
	}
}
