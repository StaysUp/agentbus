package replay

// WhatIf measures the history budget on a session already recorded, offline
// and with no model call: for each turn, the history own replay would have put
// in front of it with the budget off and with it on, built by the same fit the
// gateway runs. tools/budgetcheck prices the two against what the session
// really paid.
//
// How a turn's history is rebuilt in each arm. Own replay gives turn t the
// history of the turn it continues (from), fitted: fit(full(from)), where
// full(from) is what from carried, then from's own part (its person's message,
// its tool loop, its last reply, AgentBus's note when it did not finish). The
// own part does not depend on what the turn carried, so it is read from the
// record once (history, from the person's message on), and each arm chains
// it onto its own carried history:
//
//	full_arm(t) = carried_arm(t) + own(t)
//	carried_arm(t) = prepare_arm(full_arm(from))
//
// What instructs turn t is no part of its own part: each arm's history holds it
// or lacks it, and what it lacks goes with the person's message (format.beside),
// as in the turn's request. It is read from that request.
//
// The off arm never fits; the on arm fits with the share given. A turn that
// carries no history (the session's first, one whose turn.started names no
// replay_from, one that got the earlier turns as text) starts both arms over.
// A turn whose history cannot be rebuilt from the record (missing calls, a
// layout the gateway does not know) is named in Problem, and the turns after
// it go on from what the record holds.
//
// Prefix is what the prompt cache can still read at the turn's first request:
// the history's leading messages that are, byte for byte, the leading
// messages of the previous turn's last main request. Without a step it is the
// whole history but the previous turn's last reply; a step breaks it at the
// first message it changed.

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// WhatIfTurn is one turn of a session, as WhatIf rebuilt it.
type WhatIfTurn struct {
	Turn string
	// From is the turn it continues (its replay_from), "" for a turn that
	// carries no history.
	From string
	// Model is the model its first main request asked for.
	Model string
	// Calls are the turn's model calls, oldest request first.
	Calls []WhatIfCall
	// Real is the history the turn's main requests carried, read from the
	// record; Off and On are the two arms. All three are counted by the
	// budget's own count (approxTokens) on the history's layout.
	Real, Off, On WhatIfHistory
	// Problem says why the arms could not be rebuilt for this turn. They
	// then carry what the record carried, and the next turns go on from it.
	Problem string
	// ContextTokens is the size of the standing context of the turn that
	// started the chain (its harness's head, Claude Code's context blocks in
	// its first message), which each history's ContextKept is checked for;
	// 0 when that turn had none.
	ContextTokens int
}

// WhatIfHistory is the history one turn carried in one arm.
type WhatIfHistory struct {
	Messages int
	Tokens   int
	// Prefix is how much of Tokens opens the previous turn's last main
	// request byte for byte: what a warm prompt cache reads.
	Prefix int
	// Step is the shortening fit made at this turn, nil when none.
	Step *event.HistoryStep
	// ContextKept says every piece of the chain's standing context
	// (WhatIfTurn.ContextTokens) is in this history byte for byte.
	ContextKept bool
}

// WhatIfCall is one model call of a turn.
type WhatIfCall struct {
	Exchange string
	Time     time.Time
	// Carrier says the call is the turn's main thread and carried the
	// history: the turn's person's message is in it, behind the history.
	Carrier bool
	// RequestTokens counts the whole request; HistoryTokens the part of it
	// in front of the person's message (0 in a turn that carries none).
	RequestTokens int
	HistoryTokens int
}

// WhatIf rebuilds every turn of session, oldest first, with the budget off
// and with it at share of each model's window. It reads the record only and
// changes nothing in r.
func (r *Replayer) WhatIf(session string, share float64) ([]WhatIfTurn, error) {
	newest, err := r.src.SessionTurns(session)
	if err != nil {
		return nil, err
	}
	starts, err := r.starts(session)
	if err != nil {
		return nil, err
	}
	read := readStarts{r.src, starts, map[string]string{}}
	off := newReplayer(read, r.f)
	off.SetBudget(func() float64 { return 0 })
	on := newReplayer(read, r.f)
	on.SetBudget(func() float64 { return share })

	// What each arm holds after a turn: the history the next turn fits, and
	// the previous request's messages, for the cache prefix.
	type arm struct {
		full *history
		req  []json.RawMessage
	}
	offAfter, onAfter := map[string]arm{}, map[string]arm{}
	realReq := map[string][]json.RawMessage{}
	// whole is the newest first system message of a turn the record holds
	// whole (relayer).
	var whole json.RawMessage
	// standing is the standing context of the turn that started the chain, or
	// what instructs the newest turn where that changed; now is what does.
	var standing []json.RawMessage
	var now instructions

	var out []WhatIfTurn
	for i := len(newest) - 1; i >= 0; i-- {
		t := newest[i]
		ti, err := r.turn(session, t)
		if err != nil {
			return nil, err
		}
		if !ti.found {
			continue
		}
		read.prompts[t] = ti.prompt
		now.told = ti.told()
		changed := false
		// A turn that ran no model makes no call, so it has no row. Its
		// history is the turn before it and what it ran (ranHistory), and the
		// next turn goes on from that in each arm.
		ran, err := r.src.TurnRan(session, t)
		if err != nil {
			return nil, err
		}
		if ran.NoModel {
			prev := ""
			if i+1 < len(newest) {
				prev = newest[i+1]
			}
			var entry []json.RawMessage
			if text := store.RanText(t, ran); text != "" {
				entry = r.f.ran(text)
			}
			for _, after := range []map[string]arm{offAfter, onAfter} {
				p, have := after[prev]
				switch {
				case prev == "":
					after[t] = arm{full: &history{messages: entry}}
				case have && p.full != nil:
					h := *p.full
					h.messages = append(append([]json.RawMessage{}, p.full.messages...), entry...)
					h.src = append(append([]source{}, p.full.src...), make([]source, len(entry))...)
					after[t] = arm{full: &h, req: p.req}
				default:
					after[t] = arm{}
				}
			}
			realReq[t] = realReq[prev]
			continue
		}
		fresh := ti.from == "" || ti.transcript
		w := WhatIfTurn{Turn: t}
		if !fresh {
			w.From = ti.from
		}

		// The calls, oldest first, and where the person's message is in each.
		calls, err := r.src.TurnCalls(session, t)
		if err != nil {
			return nil, err
		}
		at := map[string]int{} // exchange: index of the person's message
		var last, realHist []json.RawMessage
		lastAt := -1
		for j := len(calls) - 1; j >= 0; j-- {
			c, ok, err := r.src.CallContext(calls[j].Exchange, true)
			if err != nil {
				return nil, err
			}
			wc := WhatIfCall{Exchange: calls[j].Exchange}
			if !ok {
				w.Calls = append(w.Calls, wc)
				continue
			}
			wc.Time = c.Time
			for _, p := range c.Pieces {
				if p.Kind == body.Message || p.Kind == body.InputItem {
					wc.RequestTokens += approxTokens(p.JSON)
				} else {
					wc.RequestTokens += int(float64(p.Size) / tokenBytes)
				}
			}
			msgs := r.readCall(c, "").msgs
			k := personAt(r.f, msgs, ti.forms()...)
			if k >= 0 {
				wc.Carrier = true
				hm := r.laidOut(msgs)
				at[calls[j].Exchange] = k
				if fresh {
					at[calls[j].Exchange] = 0 // the call carried no history
				}
				if !fresh {
					for _, m := range hm[:k] {
						wc.HistoryTokens += approxTokens(m)
					}
				}
				if w.Model == "" {
					items := r.f.given(msgs, openings(r.f, starts, t, msgs))
					changed = !fresh && !bytes.Equal(joinArray(items), joinArray(now.items))
					now.items = items
					w.Model = body.Label(c.Request, "model")
					if !fresh {
						w.Real = WhatIfHistory{Messages: k, Tokens: wc.HistoryTokens,
							Prefix: prefixTokens(hm[:k], realReq[ti.from])}
					}
				}
				last, lastAt = hm, k
			}
			w.Calls = append(w.Calls, wc)
		}
		if last != nil {
			realReq[t] = last
			// With the person's message: a summary that took every turn
			// rides in it, after the context (build).
			realHist = last[:lastAt+1]
		}

		// The turn's own part, from the record.
		full, err := r.history(session, t)
		var own []json.RawMessage
		var ownSrc []source
		var opens []opening // where the turn opens in own, when it carries a history
		ownAt := 0
		if err == nil {
			if !fresh {
				ownAt = personAt(r.f, full.messages, ti.forms()...)
			}
			if ownAt < 0 {
				w.Problem = "the turn's message is not in its history"
			} else {
				own = full.messages[ownAt:]
				ownSrc = make([]source, len(own))
				copy(ownSrc, full.src[min(ownAt, len(full.src)):])
				if !fresh {
					opens = openings(r.f, starts, t, own)
				}
			}
		} else {
			w.Problem = "its history cannot be rebuilt: " + err.Error()
		}
		if fresh && own != nil {
			standing = standingParts(r.f, own, ti.prompt)
		}
		if changed {
			standing = nil
			for _, it := range now.items {
				if parts, ok := body.Elements(field(it, "content")); ok {
					standing = append(standing, parts...)
				} else {
					standing = append(standing, it)
				}
			}
		}
		if !fresh {
			for _, p := range standing {
				w.ContextTokens += approxTokens(p)
			}
			w.Real.ContextKept = holds(realHist, standing)
		}
		// How many of own were the last main request's own messages, so the
		// rest (the reply, AgentBus's note) is not in the cache's prefix.
		nReq := 0
		if last != nil {
			base := lastAt
			if fresh {
				base = 0
			}
			nReq = min(len(last)-base, len(own))
		}

		for _, a := range []struct {
			r     *Replayer
			after map[string]arm
			got   *WhatIfHistory
		}{{off, offAfter, &w.Off}, {on, onAfter, &w.On}} {
			var carried *history
			prev, have := a.after[ti.from]
			switch {
			case fresh:
				carried = &history{}
			case have && prev.full != nil:
				var ferr error
				if _, carried, a.got.Step, ferr = a.r.prepare(session, ti.from, prev.full, now, w.Model, a.r.budgetShare()); ferr != nil {
					return nil, ferr
				}
			default:
				// The arm cannot go on: it carries what the record carried.
				if w.Problem == "" {
					w.Problem = "the turn it continues could not be rebuilt"
				}
				if err == nil && ownAt > 0 {
					carried = &history{messages: full.messages[:ownAt], model: full.model}
				} else {
					carried = &history{}
				}
			}
			a.got.Messages = len(carried.messages)
			for _, m := range carried.messages {
				a.got.Tokens += approxTokens(m)
			}
			if !fresh {
				a.got.Prefix = prefixTokens(carried.messages, prev.req)
				a.got.ContextKept = holds(append(slices.Clone(carried.messages), carried.lacks...), standing)
			}
			if own == nil {
				a.after[t] = arm{}
				continue
			}
			sent, mine := carried.messages, slices.Clone(own)
			for _, o := range opens {
				words := o.text[len(o.told):]
				if !carried.told {
					words = now.told + words
				}
				mine[o.at] = setText(mine[o.at], o.n, o.text, words)
			}
			if !fresh {
				r.f.standing(mine, opens, nil, false)
			}
			if rl, ok := r.f.(relayer); ok {
				sent, mine = rl.relay(carried.messages, mine, whole)
			}
			if !fresh {
				sent, mine[0] = r.f.beside(sent, mine[0], carried.lacks)
			}
			next := &history{model: full.model, prior: full.prior, thread: full.thread, tools: full.tools, header: full.header}
			next.messages = append(append([]json.RawMessage{}, sent...), mine...)
			next.src = rebased(t, len(sent), ownSrc, at)
			req := append(append([]json.RawMessage{}, sent...), mine[:nReq]...)
			a.after[t] = arm{full: next, req: req}
		}
		if rl, ok := r.f.(relayer); ok && own != nil {
			if m, ok := rl.whole(own); ok {
				whole = m
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// readStarts is a Source whose turns' starts are read already, with the prompts
// of those WhatIf came to.
type readStarts struct {
	Source
	starts  []Start
	prompts map[string]string
}

func (s readStarts) TurnStarts(string) ([]Start, error) { return s.starts, nil }

func (s readStarts) TurnPrompts(string, []string) (map[string]string, error) { return s.prompts, nil }

// standingParts is the standing context of a turn that carries no history,
// own being its messages: each message in front of its person's message, and
// the harness's context blocks inside that message.
func standingParts(f format, own []json.RawMessage, prompt string) []json.RawMessage {
	var out []json.RawMessage
	for _, m := range own {
		if f.isPrompt(m, prompt) {
			ctx, _ := f.context(m)
			return append(out, ctx...)
		}
		out = append(out, m)
	}
	return nil
}

// holds says each of parts is in msgs byte for byte.
func holds(msgs, parts []json.RawMessage) bool {
	all := joinArray(msgs)
	for _, p := range parts {
		if !bytes.Contains(all, p) {
			return false
		}
	}
	return true
}

// personAt is the index of the person's message of the turn whose prompt is one
// of prompts in msgs, searched from the end, or -1.
func personAt(f format, msgs []json.RawMessage, prompts ...string) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if slices.ContainsFunc(prompts, func(p string) bool { return f.isPrompt(msgs[i], p) }) {
			return i
		}
	}
	return -1
}

// laidOut is a stored request's messages in the history's layout (asHistory:
// no cache breakpoints), so a request and a history compare byte for byte. A
// message that cannot be laid out stays as stored.
func (r *Replayer) laidOut(msgs []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, len(msgs))
	for i, m := range msgs {
		if h, err := r.f.asHistory(m); err == nil {
			out[i] = h
		} else {
			out[i] = m
		}
	}
	return out
}

// prefixTokens counts the leading messages of a that are byte for byte the
// leading messages of b.
func prefixTokens(a, b []json.RawMessage) int {
	n := 0
	for i := 0; i < len(a) && i < len(b) && bytes.Equal(a[i], b[i]); i++ {
		n += approxTokens(a[i])
	}
	return n
}

// rebased is where each message of carried + own would be in the record had
// turn t's requests carried carried: the history's messages in front of the
// turn's own, in the same call, so a later stub points where the gateway's
// would; carried is how many history messages the arm's request carries.
// A piece index moves by how much longer the arm's history is than
// the one the call really carried (at: per call, how many history messages
// it carried in front of the person's message).
func rebased(t string, carried int, ownSrc []source, at map[string]int) []source {
	out := make([]source, 0, carried+len(ownSrc))
	call, first := "", 0
	for j, s := range ownSrc {
		if s.call != "" && s.piece >= 0 {
			if k, ok := at[s.call]; ok {
				call, first = s.call, s.piece-(k+j)
				break
			}
		}
	}
	for i := 0; i < carried; i++ {
		if call == "" {
			out = append(out, source{})
			continue
		}
		out = append(out, source{turn: t, call: call, piece: first + i})
	}
	for _, s := range ownSrc {
		if k, ok := at[s.call]; ok && s.piece >= 0 && s.turn == t {
			s.piece += carried - k
		}
		out = append(out, s)
	}
	return out
}

// relayer is a format whose turn's own messages depend on the history in
// front of them, as build lays them out. WhatIf lays a turn's own part out
// again for each arm's history.
type relayer interface {
	// relay is carried and own as build would send them together.
	relay(carried, own []json.RawMessage, whole json.RawMessage) (sent, mine []json.RawMessage)
	// whole is own's first system message when the record holds it whole.
	whole(own []json.RawMessage) (json.RawMessage, bool)
}

// relay, for Claude Code, does what build does with the history in front:
//   - the fresh process's first system message is cut to its hook texts when
//     the history holds an environment (cutMessage), and goes whole when it
//     holds none (the turn that had it went into the summary). The record
//     holds whichever the real history called for; the other is made here,
//     the whole one from the newest the record holds (whole), which may be
//     from an earlier turn, so its hook texts are that turn's;
//   - a history that is AgentBus's summary alone goes into the person's
//     message, in front of its words.
func (claude) relay(carried, own []json.RawMessage, whole json.RawMessage) ([]json.RawMessage, []json.RawMessage) {
	sent := carried
	mine := append([]json.RawMessage{}, own...)
	if len(mine) > 0 {
		if _, rest, ok := (claude{}).summaryIn(mine[0]); ok && rest != nil {
			mine[0] = rest
		}
	}
	if len(mine) > 1 && role(mine[1]) == "system" {
		prior := systemText(carried)
		hasEnv := strings.Contains(prior, envHeader)
		isWhole := strings.Contains(systemText(mine[1:2]), envHeader)
		switch {
		case hasEnv && isWhole:
			if m, err := cutMessage(mine[1], prior); err == nil {
				mine[1] = m
			}
		case !hasEnv && !isWhole && whole != nil:
			mine[1] = whole
		}
	}
	if n := len(carried); n > 0 && len(mine) > 0 {
		if text, rest, ok := (claude{}).summaryIn(carried[n-1]); ok && rest == nil {
			ctx, _ := claude{}.context(carried[n-1])
			sent = carried[:n-1]
			mine[0] = claude{}.withSummary(ctx, mine[0], text)[0]
		}
	}
	return sent, mine
}

func (claude) whole(own []json.RawMessage) (json.RawMessage, bool) {
	if len(own) > 1 && role(own[1]) == "system" && strings.Contains(systemText(own[1:2]), envHeader) {
		return own[1], true
	}
	return nil, false
}
