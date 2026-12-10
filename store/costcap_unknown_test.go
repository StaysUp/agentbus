package store

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/event"
)

// Seen live on 2026-12-05 (agentbus at 852dc63, Claude Code 2.1.261): an
// agent saved with model "haiku" runs on claude-haiku-4-5-20251001, which the
// built-in price table does not have. Each call is recorded with cost_usd
// absent and cost_complete false. A cost cap read the tree as $0 and let the
// asked turn through; CostOfTurns must say the cost is not fully known.
func TestCostOfTurnsDoesNotReadAnUnpricedCallAsFree(t *testing.T) {
	s := newStore(t)
	f := false
	call := respondedIn("s1", "t_unpriced", event.Usage{InputTokens: 10, OutputTokens: 60, CacheReadTokens: 22240, CacheWriteTokens: 10582})
	call.CostComplete = &f
	mustAppend(t, s, call)

	cost, err := s.CostOfTurns([]string{"t_unpriced"})
	if !errors.Is(err, ErrCostUnknown) {
		t.Fatalf("CostOfTurns of a turn whose only call has no price = $%v, err %v; want ErrCostUnknown", cost, err)
	}
}

// A cost_usd that is a lower bound (cost_complete false) is not the cost
// either: the cap must know it cannot be checked.
func TestCostOfTurnsReadsAPartialCostAsUnknown(t *testing.T) {
	s := newStore(t)
	partial := 0.05
	f := false
	call := respondedIn("s1", "t_partial", event.Usage{InputTokens: 10, OutputTokens: 60})
	call.CostUSD = &partial
	call.CostComplete = &f
	mustAppend(t, s, call)

	if cost, err := s.CostOfTurns([]string{"t_partial"}); !errors.Is(err, ErrCostUnknown) {
		t.Fatalf("CostOfTurns of a partial cost = $%v, err %v; want ErrCostUnknown", cost, err)
	}
}

// A fully known cost still sums, so a cap keeps working where it can.
func TestCostOfTurnsSumsAKnownCost(t *testing.T) {
	s := newStore(t)
	usd := 0.25
	complete := true
	call := respondedIn("s1", "t_priced", event.Usage{InputTokens: 10, OutputTokens: 60})
	call.CostUSD = &usd
	call.CostComplete = &complete
	mustAppend(t, s, call)

	cost, err := s.CostOfTurns([]string{"t_priced"})
	if err != nil || cost != usd {
		t.Fatalf("CostOfTurns of a priced call = $%v, err %v; want $%v, nil", cost, err, usd)
	}
}
