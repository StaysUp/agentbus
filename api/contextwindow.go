package api

// The practical number of the context view: how full a turn's context is
// against the model's window, and where that vendor's harness compacts. The
// window is a per-model fact AgentBus pins (a documented default when the
// model is unknown); the compaction point is a per-harness fact
// (settings.CompactionPoint). Neither invents a number: an unknown window is
// flagged, and a compaction point the vendor does not publish is labelled a
// stated default. Compaction itself is not built or decided here (that is 0.7).

import "github.com/staysup/agentbus/settings"

// defaultWindow is the window used for a model AgentBus does not recognise.
// Flagged with WindowKnown false so the view says it is assumed, not read.
const defaultWindow = settings.DefaultWindow

// ContextWindow is how full a prompt is against the model's window, and where
// the vendor's harness compacts. Null on a turn or session with no model call.
type ContextWindow struct {
	Model        string `json:"model" doc:"The model the window is for, from the prompt's own request, or from its reply when the request is not kept (as for Gemini). Empty when no call named one."`
	Harness      string `json:"harness" doc:"The harness that ran the turn, such as claude, codex or opencode. The compaction point is per harness. Empty when no run started the turn."`
	WindowTokens int    `json:"window_tokens" doc:"The model's context window in tokens, the whole prompt it can hold: an assumed default, not a confirmed figure. Current Claude models and Gemini are 1M; the 4.5 generation and older Claude, and anything unrecognised, take the 200k fallback (Claude API model table, cached 2026-11-03)."`
	WindowKnown  bool   `json:"window_known" doc:"Whether window_tokens is confirmed from the harness's own report rather than an assumed default. Always false until 0.7, when a harness reports its own window; until then every window here is an assumed default and the view says so. Never claims certainty AgentBus does not have."`
	UsedTokens   int    `json:"used_tokens" doc:"How much of the window the prompt used: input + cache_read + cache_write, the vendor's own count. Same as context_tokens."`
	PercentFull  int    `json:"percent_full" doc:"used_tokens as a percent of window_tokens, rounded. The number a person watches: how full the context is."`
	// Compaction, when the harness has a point.
	CompactionPoint     float64 `json:"compaction_point,omitempty" doc:"The share of the window (0 to 1) at which this harness compacts. Absent when the harness has no known point."`
	CompactionPct       int     `json:"compaction_pct,omitempty" doc:"compaction_point as a rounded percent, where the view draws the 'compacts at ~Y%' mark. Absent with compaction_point."`
	CompactionSource    string  `json:"compaction_source,omitempty" doc:"Where the compaction point comes from: vendor (the vendor's own open source, for opencode) or default (a stated choice, for claude and codex, which publish none). Absent when the harness has no point."`
	CompactionIsDefault bool    `json:"compaction_is_default" doc:"True when the point is the built-in one. Always true with a point since 0.6.11, when the points stopped being settings; false when there is no point."`
	// AgentBus's own history budget, as the turn recorded it at its start.
	HistoryBudget    float64 `json:"history_budget,omitempty" doc:"AgentBus's own history budget the turn ran under: the share of the window (0 to 1) that own replay keeps the history it puts in front of the turn within, by shortening older turns. Read from the turn's turn.started, so a later change of the setting (the policy's context.history_budget) never changes it. Absent when the turn recorded none: a turn from before 0.6.14, or one whose history own replay does not build (a harness that continues by the vendor's resume). Never today's setting in its place."`
	HistoryBudgetPct int     `json:"history_budget_pct,omitempty" doc:"history_budget as a rounded percent, where the view draws the 'history kept within ~Z%' mark beside the compaction mark. Absent with history_budget."`
}

// windowFor is a model's assumed context window in tokens (settings.ModelWindow,
// which own replay's history budget reads too).
func windowFor(model string) int { return settings.ModelWindow(model) }

// contextWindow builds the ContextWindow for a prompt of used tokens on model,
// run by harness. Nil when used is 0 (no model call reported usage): there is
// no context to measure.
//
// budget is the history budget the turn recorded at its start, 0 for none.
func (a *API) contextWindow(model, harness string, used int, budget float64) *ContextWindow {
	if used <= 0 {
		return nil
	}
	// Every window is an assumed default until a harness reports its own (0.7),
	// so window_known is false: AgentBus does not yet confirm any model's window
	// and will not claim it does. The magnitude is the research note's default.
	window := windowFor(model)
	out := &ContextWindow{Model: model, Harness: harness, WindowTokens: window, WindowKnown: false, UsedTokens: used}
	if window > 0 {
		out.PercentFull = int((float64(used)/float64(window))*100 + 0.5)
	}
	// A harness with no point gets no mark, rather than a zero.
	if point, source, ok := settings.CompactionPoint(harness); ok {
		out.CompactionPoint = point
		out.CompactionPct = int(point*100 + 0.5)
		out.CompactionSource = source
		out.CompactionIsDefault = true
	}
	// A turn that recorded no budget gets no mark, never the setting as it is
	// now: the setting may have changed since the turn ran.
	if budget > 0 {
		out.HistoryBudget = budget
		out.HistoryBudgetPct = int(budget*100 + 0.5)
	}
	return out
}
