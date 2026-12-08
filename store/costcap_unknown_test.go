package store

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
)

// Seen live on 2026-12-05 (agentbus at 852dc63, Claude Code 2.1.261): an
// agent saved with model "haiku" runs on claude-haiku-4-5-20251001, which the
// built-in price table does not have. Each call is recorded with cost_usd
// absent and cost_complete false. With [limits] max_cost_usd_per_tree = 0.01
// and a tree that had already made ~245k tokens of such calls, an asked turn
// still ran: the cap reads the tree's cost through CostOfTurns, which sums
// the cost_usd it finds and so reads every unpriced call as $0.
//
// queue.TestCostCapWithoutReaderRefuses holds that a cap which cannot read
// cost refuses "rather than read the tree as free". An unpriced call is the
// same case one level down, so CostOfTurns must not answer a known $0 for it.
func TestCostOfTurnsDoesNotReadAnUnpricedCallAsFree(t *testing.T) {
	s := newStore(t)
	f := false
	call := respondedIn("s1", "t_unpriced", event.Usage{InputTokens: 10, OutputTokens: 60, CacheReadTokens: 22240, CacheWriteTokens: 10582})
	call.CostComplete = &f // what the gateway records for a model with no price
	mustAppend(t, s, call)

	cost, err := s.CostOfTurns([]string{"t_unpriced"})
	if err == nil && cost == 0 {
		t.Fatalf("CostOfTurns of a turn whose only call has no price = $0, no error: a cost cap reads the turn as free")
	}
}

// A priced call still sums as before, and the known sum comes back with
// ErrCostUnknown when another call of the turns has no complete cost, so the
// cap can still tell a tree that is past it.
func TestCostOfTurnsKeepsTheKnownSumWhenACallIsUnpriced(t *testing.T) {
	s := newStore(t)
	priced := respondedIn("s1", "t_priced", event.Usage{InputTokens: 10})
	cost, done := 0.25, true
	priced.CostUSD, priced.CostComplete = &cost, &done
	mustAppend(t, s, priced)
	if got, err := s.CostOfTurns([]string{"t_priced"}); err != nil || got != 0.25 {
		t.Fatalf("CostOfTurns of a priced turn = %v, %v; want 0.25, nil", got, err)
	}
	unpriced := respondedIn("s1", "t_unpriced", event.Usage{InputTokens: 10})
	none := false
	unpriced.CostComplete = &none
	mustAppend(t, s, unpriced)
	if got, err := s.CostOfTurns([]string{"t_priced", "t_unpriced"}); !errors.Is(err, ErrCostUnknown) || got != 0.25 {
		t.Fatalf("CostOfTurns of a priced and an unpriced turn = %v, %v; want 0.25, ErrCostUnknown", got, err)
	}
	if got, err := s.CostOfTurns(nil); err != nil || got != 0 {
		t.Fatalf("CostOfTurns of no turns = %v, %v; want 0, nil", got, err)
	}
}

// Review of #315: a failed dial (the vendor was never reached, so nothing was
// sent) is recorded as a model.responded with cost_complete false and no
// usage, the shape of an unpriced call without its usage. It cost nothing, so
// it does not make the tree's cost unknown; an unpriced call that carries
// usage still does.
func TestCostOfTurnsReadsAFailedDialAsCostingNothing(t *testing.T) {
	s := newStore(t)
	priced := respondedIn("s1", "t_priced", event.Usage{InputTokens: 10})
	cost, done := 0.001, true
	priced.CostUSD, priced.CostComplete = &cost, &done
	mustAppend(t, s, priced)
	none := false
	dial := ev(event.ModelResponded, "s1")
	dial.Turn, dial.Status, dial.Error, dial.CostComplete = "t_dial", 502, gateway.Unreached, &none
	mustAppend(t, s, dial)
	if got, err := s.CostOfTurns([]string{"t_priced", "t_dial"}); err != nil || got != 0.001 {
		t.Fatalf("CostOfTurns of a priced call and a failed dial = %v, %v; want 0.001, nil", got, err)
	}
	unpriced := respondedIn("s1", "t_unpriced", event.Usage{InputTokens: 10, OutputTokens: 60})
	unpriced.CostComplete = &none
	mustAppend(t, s, unpriced)
	if got, err := s.CostOfTurns([]string{"t_priced", "t_dial", "t_unpriced"}); !errors.Is(err, ErrCostUnknown) {
		t.Fatalf("CostOfTurns with an unpriced call that carries usage = %v, %v; want ErrCostUnknown", got, err)
	}
}

// CodeRabbit on #315 (f3be142): a completed vendor response can lack usage
// too (adapter/anthropic keeps Usage nil when the vendor sent none), and
// cost.Sink records it with cost_complete false. It was sent, so its cost is
// unknown and it must make the tree's cost unknown, unlike a call confirmed
// unsent (a failed dial, a request not sent, a relayed request cut).
func TestCostOfTurnsReadsASentResponseWithoutUsageAsUnknown(t *testing.T) {
	none := false
	for _, tc := range []struct {
		name   string
		status int
		err    string
	}{
		{"completed, no usage", 200, ""},
		{"vendor error reply", 529, "overloaded_error"},
		{"agent closed before the reply", 0, gateway.AgentClosed},
		{"reply could not be read", 502, "the vendor's reply could not be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			e := ev(event.ModelResponded, "s1")
			e.Turn, e.Status, e.Error, e.CostComplete = "t_sent", tc.status, tc.err, &none
			mustAppend(t, s, e)
			if got, err := s.CostOfTurns([]string{"t_sent"}); !errors.Is(err, ErrCostUnknown) {
				t.Fatalf("CostOfTurns of a sent response without usage = %v, %v; want ErrCostUnknown", got, err)
			}
		})
	}
	for _, tc := range []struct {
		name string
		err  string
	}{
		{"failed dial", gateway.Unreached},
		{"request not sent", "gateway: the request body could not be read, so it was not sent"},
		{"relayed request cut", gateway.RequestCut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			e := ev(event.ModelResponded, "s1")
			e.Turn, e.Error, e.CostComplete = "t_unsent", tc.err, &none
			mustAppend(t, s, e)
			if got, err := s.CostOfTurns([]string{"t_unsent"}); err != nil || got != 0 {
				t.Fatalf("CostOfTurns of a call confirmed unsent = %v, %v; want 0, nil", got, err)
			}
		})
	}
}

// store repeats the gateway's wording for calls confirmed unsent; it must be
// the gateway's.
func TestUnsentErrorsAreTheGateways(t *testing.T) {
	if unsentErrors[0] != gateway.Unreached || unsentErrors[2] != gateway.RequestCut {
		t.Fatalf("unsentErrors = %q, want the gateway's %q and %q", unsentErrors, gateway.Unreached, gateway.RequestCut)
	}
}
