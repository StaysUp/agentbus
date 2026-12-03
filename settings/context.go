package settings

// The compaction points: per harness, the share of a model's context window
// at which that harness compacts its context. The context view shows it as
// "compacts at ~Y%". They are facts about each harness, not settings: from
// 0.6.11 a person no longer sets them (they changed no behaviour), and the
// compaction document that held them is gone (upgradeSteps). Nothing here
// runs a harness's compaction.
//
// AgentBus's own history budget is a policy key (context.history_budget,
// Policy.HistoryBudget): the share of the model's window that own replay
// keeps each turn's carried history within, well below every point here
// (replay/budget.go).

// The built-in points. opencode's is read from its own open source
// (SourceVendor); claude and codex are a stated choice, since neither vendor
// publishes a number (SourceDefault). research/2026-11-18-context-
// compaction-points.md holds the provenance of each.
const (
	defaultClaudePoint = 0.80
	defaultCodexPoint  = 0.80 // codex caps at min(setting, 0.9 of window); 0.8 a stated default under that cap
	// opencode compacts on a token reserve, not a share (opencode v1.19.6,
	// packages/opencode/src/session/overflow.ts, isOverflow and usable): at
	// limit.input - min(20000, maxOutputTokens) when the model declares an
	// input limit, else at limit.context - maxOutputTokens, where
	// maxOutputTokens = min(limit.output, 32000) (provider/transform.ts). For
	// a 200k window and a 32k reply that is 0.84, which 0.85 stands for; a
	// larger window compacts later (about 0.97 of 1M).
	defaultOpencodePoint = 0.85
)

// Where a compaction point's number comes from, so the view never shows a
// stated default as if the vendor published it.
const (
	// SourceVendor: the vendor's own open source gives the number.
	SourceVendor = "vendor"
	// SourceDefault: the vendor publishes none, so this is our stated default.
	SourceDefault = "default"
)

// CompactionPoint is harness's compaction point and where its number comes
// from. ok is false for a harness with no known point, which the view shows
// with no mark.
//
// It names harnesses, which belongs in each harness's registry entry
// (plans/PLAN_0_6_11_settings.md 1.5); it stays here, read-only, until that
// move. The old gemini point named no harness and is gone (A4).
func CompactionPoint(harness string) (point float64, source string, ok bool) {
	switch harness {
	case "claude":
		return defaultClaudePoint, SourceDefault, true
	case "codex":
		return defaultCodexPoint, SourceDefault, true
	case "opencode":
		return defaultOpencodePoint, SourceVendor, true
	default:
		return 0, "", false
	}
}

// Budgeter is a store that sends the history budget on its own: a runner's
// view of its server's (Remote), which reads it from a server older than its
// own too.
type Budgeter interface {
	Budget() (float64, error)
}

// BudgetOf is a reader of st's history budget, read each time it is called:
// the policy's context.history_budget, or a Budgeter's own. A read that
// fails gives the default, since the budget only sizes a history and no rule
// hangs on it.
func BudgetOf(st Store) func() float64 {
	return func() float64 {
		var v float64
		var err error
		if b, ok := st.(Budgeter); ok {
			v, err = b.Budget()
		} else if st != nil {
			var p Policy
			p, _, err = st.Policy()
			v = p.HistoryBudget()
		} else {
			return DefaultHistoryBudget
		}
		if err != nil || v <= 0 || v > 1 {
			return DefaultHistoryBudget
		}
		return v
	}
}
