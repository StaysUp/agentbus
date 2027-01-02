package replay

// What instructs the agent belongs to its turn, never to the history: the
// rules and the role, its instruction files (CLAUDE.md, AGENTS.md), the memory
// index, its skills. Each request carries its own turn's copy and no earlier
// turn's. One rule for the three formats, and one function that applies it,
// for a request and for a forecast of one (prepare):
//
//   - a copy in the history that is what this turn would be given stays where
//     it is, so an unchanged session's requests keep their bytes, and the
//     vendor its cache;
//   - any other copy is taken out, wherever it stands;
//   - what the history then lacks goes with the turn's prompt, where a fresh
//     process puts it. It stands there until it changes again, so a change
//     costs the cache what came after the last one, not the whole session.
//     OpenCode's stands in its system message, which must come first, so a
//     change there costs the whole.
//
// The record says where an instruction can stand, never how a text reads. Each
// turn's prompt is recorded whole, with how much of it AgentBus told at its
// head (turn.started's context). So openings finds where each turn opens, and
// only what stands there in front of the person's words can instruct: what
// AgentBus told, and the tool's own blocks. A person's words, and a message
// that opens no recorded turn, are never touched, whatever they look like.
//
// A fact of the moment is no instruction: where the agent runs, what it may
// do, the date. The newest goes before the prompt and the older ones stay, as
// said then, so a new day costs no cache. Each format says in one place which
// is which: openai's facts, claudeFacts and chatDate.
//
// (2027-01-02, the live check of 0.8.3: a removed rule was still followed in
// codex, and a changed CLAUDE.md never reached a session's later turns.)

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/notice"
	"github.com/staysup/agentbus/settings"
)

// instructions is what instructs one turn: items, what its tool gives it (format.given),
// and told, what AgentBus told it at the head of its prompt.
type instructions struct {
	items []json.RawMessage
	told  string
}

// told is what AgentBus told the turn at the head of its prompt: the rules
// and the role, where the tool has no other place for them. Earlier turns
// given as text come after it and are no part of it.
func (ti turnInfo) told() string {
	return notice.ToldIn(ti.prompt[:len(ti.prompt)-len(ti.words)])
}

// opening is where a turn of the record opens in a conversation.
type opening struct {
	at   int    // the message with its prompt
	text string // the prompt as that message holds it, "" when the record does not say
	told string // what the turn was told at the head of text, by the record
	// bare says the record finds the prompt without told too (Start.Keys). A
	// control from before 2027-01-02 does not, and a prompt sent without it
	// would be lost in the history's summary.
	bare bool
}

// openings finds where each turn up to from opens in msgs, oldest first, as
// segments does, but by the keys of its prompt alone (promptKey), so it reads
// no prompt.
func openings(f format, starts []Start, from string, msgs []json.RawMessage) []opening {
	first := slices.IndexFunc(starts, func(s Start) bool { return s.Turn == from })
	if first < 0 {
		return nil
	}
	texts := map[string][]opening{}
	for i, m := range msgs {
		for _, t := range f.promptTexts(m) {
			if strings.TrimSpace(t) != "" {
				k := promptKey(t)
				texts[k] = append(texts[k], opening{at: i, text: t})
			}
		}
	}
	var out []opening
	end := len(msgs)
	for _, s := range starts[first:] {
		o := opening{at: -1}
		for _, k := range s.Keys {
			l := texts[k]
			for len(l) > 0 && l[len(l)-1].at >= end {
				l = l[:len(l)-1]
			}
			if texts[k] = l; len(l) > 0 && l[len(l)-1].at > o.at {
				o = l[len(l)-1]
			}
		}
		if o.at >= 0 {
			end = o.at
			o.told = notice.ToldIn(o.text[:min(max(s.Context, 0), len(o.text))])
			o.bare = slices.Contains(s.Keys, promptKey(o.text[len(o.told):]))
			out = append(out, o)
		}
		if s.Transcript {
			break // nothing of an earlier turn stands behind it
		}
	}
	slices.Reverse(out)
	return out
}

// prepare makes h, the history of from, the one a turn told now carries on
// model, within share of its window: full is h with what instructs the turn
// and no earlier one (see above), and fitted is that within the budget (fit),
// with the step it took. h is never changed.
//
// When full and what goes with the prompt are over the budget, what instructs
// is put at the head, where the step keeps it, and what the prompt was told
// goes with the prompt: the step changes the head anyway.
func (r *Replayer) prepare(session, from string, h *history, now instructions, model string, share float64) (full, fitted *history, step *event.HistoryStep, err error) {
	starts, err := r.starts(session)
	if err != nil {
		return nil, nil, nil, err
	}
	opens := openings(r.f, starts, from, h.messages)
	lay := func(front bool) *history {
		out := *h
		msgs := slices.Clone(h.messages)
		var head []json.RawMessage
		head, out.lacks = r.f.standing(msgs, opens, now.items, front)
		out.told = false
		for _, o := range opens {
			if o.told == "" {
				continue
			}
			if o.told == now.told && o.bare && !front && !out.told {
				out.told = true
				continue
			}
			msgs[o.at] = mapPrompt(msgs[o.at], func(s string) (string, bool) { return strings.CutPrefix(s, o.told) })
		}
		src := append(slices.Clone(h.src[:min(len(h.src), len(msgs))]), make([]source, max(0, len(msgs)-len(h.src)))...)
		out.messages, out.src = slices.Clip(head), make([]source, len(head))
		for i, m := range msgs {
			if m != nil {
				out.messages, out.src = append(out.messages, m), append(out.src, src[i])
			}
		}
		if out.cut = changedFrom(h.messages, out.messages); out.cut == len(h.messages) {
			out.messages, out.src, out.cut = h.messages, h.src, 0
		} else {
			out.messages = staleThinking(r.f, h.messages, out.messages)
		}
		out.beside = tokensOf(out.lacks)
		if !out.told {
			out.beside += int(float64(len(now.told)) / tokenBytes)
		}
		return &out
	}
	full = lay(false)
	if b := int(share * float64(settings.ModelWindow(cmp.Or(model, h.model)))); b > 0 && tokensOf(full.messages)+full.beside > b {
		full = lay(true)
	}
	fitted, step, err = r.fit(session, from, full, model, share)
	return full, fitted, step, err
}

// tokensOf is the budget's count of msgs.
func tokensOf(msgs []json.RawMessage) int {
	n := 0
	for _, m := range msgs {
		n += approxTokens(m)
	}
	return n
}

// mapPrompt is m, a message with a turn's prompt, with the last of its texts
// that to changes as to has it.
func mapPrompt(m json.RawMessage, to func(string) (string, bool)) json.RawMessage {
	c := field(m, "content")
	if body.IsString(c) {
		if s, ok := to(textOf(c)); ok {
			m, _ = setField(m, "content", jsonString(s))
		}
		return m
	}
	blocks, _ := body.Elements(c)
	for i := len(blocks) - 1; i >= 0; i-- {
		if t := field(blocks[i], "text"); body.IsString(t) {
			if s, ok := to(textOf(t)); ok {
				blocks[i], _ = setField(blocks[i], "text", jsonString(s))
				m, _ = setField(m, "content", joinArray(blocks))
				return m
			}
		}
	}
	return m
}

// untold is a fresh request whose prompt goes without told, which the history
// holds.
func (q request) untold(told string) request {
	cut := func(s string) (string, bool) { return strings.CutPrefix(s, told) }
	q.msgs = slices.Clone(q.msgs)
	q.msgs[q.at.at] = mapPrompt(q.msgs[q.at.at], cut)
	if s, ok := cut(textOf(q.at.text)); ok {
		q.at.text = jsonString(s)
	}
	return q
}

// Claude Code.

// claudeFacts open the reminders in front of a person's words that do not
// instruct: the environment, and the read of a file an "@path" in the prompt
// names, which belongs to what was said. Every other reminder there does:
// CLAUDE.md with the memory index, the account's facts, the commit
// attribution (2.1.358), and the "Instruction files were re-read" one of a
// turn the tool resumed itself.
var claudeFacts = []string{envHeader, "Called the ", "Result of calling the "}

// claudeBlock is a block that instructs: block n of message at.
type claudeBlock struct {
	at, n int
	raw   json.RawMessage
}

// claudeOpens is opens, and the conversation's own opening in front when the
// record finds no turn there, such as one begun with a built-in command, which
// Claude Code sends in words of its own. Its last block is then what was said.
func claudeOpens(msgs []json.RawMessage, opens []opening) []opening {
	at := leadingUser(msgs) - 1
	if at < 0 || len(opens) > 0 && opens[0].at <= at {
		return opens
	}
	for at > 0 && isClaudeNote(msgs[at]) {
		at--
	}
	return append([]opening{{at: at}}, opens...)
}

// claudeGiven are the blocks that instruct in front of the prompt of each of
// opens: Claude Code's reminders, but for the facts (claudeFacts), in the
// prompt's message, and in those before it back to the turn before when they
// hold reminders and files alone. The image of an "@path" may stand between
// them (2.1.358, 2027-01-02: [Called the Read tool] [image] [CLAUDE.md] [the
// prompt]).
func claudeGiven(msgs []json.RawMessage, opens []opening) [][]claudeBlock {
	out := make([][]claudeBlock, len(opens))
	before := -1 // the turn before's message
	for i, o := range opens {
		for at := o.at; at > before && role(msgs[at]) == "user"; at-- {
			blocks, _ := body.Elements(field(msgs[at], "content"))
			end := len(blocks)
			if at == o.at {
				for end--; end > 0 && o.text != "" && textOf(field(blocks[end], "text")) != o.text; end-- {
				}
			} else if end == 0 || isClaudeNote(msgs[at]) || slices.ContainsFunc(blocks, func(b json.RawMessage) bool {
				t := body.Label(b, "type")
				return !isReminder(b) && t != "image" && t != "document"
			}) {
				break
			}
			var here []claudeBlock
			for n, b := range blocks[:max(end, 0)] {
				t := strings.TrimLeft(strings.TrimPrefix(textOf(field(b, "text")), reminderMark), "\n")
				if isReminder(b) && !slices.ContainsFunc(claudeFacts, func(f string) bool { return strings.HasPrefix(t, f) }) {
					here = append(here, claudeBlock{at, n, b})
				}
			}
			out[i] = append(here, out[i]...)
		}
		before = o.at
	}
	return out
}

// given: the newest turn's that has any, without cache_control: the Read call
// of an "@path" has one, and a request may hold four.
func (claude) given(msgs []json.RawMessage, opens []opening) []json.RawMessage {
	all := claudeGiven(msgs, claudeOpens(msgs, opens))
	for i := len(all) - 1; i >= 0; i-- {
		var out []json.RawMessage
		for _, b := range all[i] {
			if c, err := stripBlock(b.raw); err == nil {
				out = append(out, c)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func (claude) standing(msgs []json.RawMessage, opens []opening, want []json.RawMessage, front bool) (head, add []json.RawMessage) {
	opens = claudeOpens(msgs, opens)
	kept := false
	for i, have := range claudeGiven(msgs, opens) {
		if len(have) == 0 {
			continue
		}
		// The step keeps those of the first opening alone, and none behind an
		// image (context).
		ctx, _ := claude{}.context(msgs[opens[i].at])
		led := i == 0 && !slices.ContainsFunc(have, func(b claudeBlock) bool { return b.at == opens[i].at && b.n >= len(ctx) })
		// Claude Code ends the last reminder with a line break or not.
		if !kept && (!front || led) && slices.EqualFunc(have, want, func(h claudeBlock, w json.RawMessage) bool {
			return strings.TrimSpace(textOf(field(h.raw, "text"))) == strings.TrimSpace(textOf(field(w, "text")))
		}) {
			kept = true
			continue
		}
		for k := len(have) - 1; k >= 0; k-- {
			b := have[k]
			blocks, _ := body.Elements(field(msgs[b.at], "content"))
			if blocks = slices.Delete(blocks, b.n, b.n+1); len(blocks) == 0 {
				msgs[b.at] = nil
			} else {
				msgs[b.at], _ = setField(msgs[b.at], "content", joinArray(blocks))
			}
		}
	}
	if kept || len(want) == 0 {
		return nil, nil
	}
	if i := slices.IndexFunc(msgs, func(m json.RawMessage) bool { return m != nil }); front && i >= 0 && role(msgs[i]) == "user" {
		msgs[i] = withContext(msgs[i], want)
		return nil, nil
	}
	return nil, want
}

func (claude) beside(hist []json.RawMessage, prompt json.RawMessage, lacks []json.RawMessage) ([]json.RawMessage, json.RawMessage) {
	return hist, withContext(prompt, lacks)
}

// codex.

// codexStanding are the items of a history that hold codex's context for a
// turn: those at its head, and those right before a person's prompt. One
// codex puts elsewhere, such as the text of a skill the prompt named
// (skills.selected_skill_instructions), belongs to what was said.
func codexStanding(items []json.RawMessage) []int {
	isContext := func(i int) bool { _, _, ok := openai.ContextKey(items[i]); return ok }
	var out []int
	head := 0
	for head < len(items) && isContext(head) {
		out = append(out, head)
		head++
	}
	for i := head; i < len(items); i++ {
		if openai.Kinds(items[i]) == nil || (codex{}).promptTexts(items[i]) == nil {
			continue
		}
		from := i
		for from > head && isContext(from-1) {
			from--
		}
		for ; from < i; from++ {
			out = append(out, from)
		}
	}
	return out
}

// byKind is what an item's parts of each kind say, joined.
func byKind(parts []openai.ContextPart) map[string]string {
	out := map[string]string{}
	for _, p := range parts {
		out[p.Kind] += string(p.Content) + "\n"
	}
	return out
}

// given: of each kind what the newest turn that was given any holds.
func (codex) given(msgs []json.RawMessage, _ []opening) []json.RawMessage {
	var out []json.RawMessage
	newer := map[string]bool{}
	at := codexStanding(msgs)
	for end := len(at); end > 0; {
		from := end - 1
		for from > 0 && at[from-1] == at[from]-1 {
			from--
		}
		run := codexGiven(msgs, at[from:end], func(p openai.ContextPart) bool { return !newer[p.Kind] })
		for _, it := range run {
			parts, _ := openai.ContextParts(it)
			for _, p := range parts {
				newer[p.Kind] = true
			}
		}
		out = append(run, out...)
		end = from
	}
	return out
}

// codexGiven is the items at at of msgs with only the parts that instruct and
// that keep says.
func codexGiven(msgs []json.RawMessage, at []int, keep func(openai.ContextPart) bool) []json.RawMessage {
	var out []json.RawMessage
	for _, i := range at {
		parts, _ := openai.ContextParts(msgs[i])
		ks := make([]bool, len(parts))
		for k, p := range parts {
			ks[k] = p.Instructs() && keep(p)
		}
		if it := openai.KeepParts(msgs[i], ks); it != nil {
			out = append(out, it)
		}
	}
	return out
}

func (codex) standing(msgs []json.RawMessage, _ []opening, items []json.RawMessage, front bool) (head, add []json.RawMessage) {
	want := map[string][]string{}
	all := make([]int, len(items))
	for i, it := range items {
		all[i] = i
		parts, _ := openai.ContextParts(it)
		for _, p := range parts {
			want[p.Kind] = append(want[p.Kind], string(p.Content))
		}
	}
	at := codexStanding(msgs)
	if len(at) == 0 {
		return nil, items // no context at all: build puts the fresh one first
	}
	// Each kind's copy stays when the history holds it as it is now, the
	// first one that does; one the history holds in part goes.
	stays := make([][]bool, len(at))
	have, led := map[string]int{}, true // led: all that stays is at the head
	for n, i := range at {
		parts, _ := openai.ContextParts(msgs[i])
		stays[n] = make([]bool, len(parts))
		for k, p := range parts {
			if seen := have[p.Kind]; p.Instructs() && seen < len(want[p.Kind]) && want[p.Kind][seen] == string(p.Content) {
				stays[n][k] = true
				have[p.Kind]++
				led = led && i == n
			}
		}
	}
	lacks := func(p openai.ContextPart) bool { return have[p.Kind] != len(want[p.Kind]) }
	add = codexGiven(items, all, lacks)
	if front && (len(add) > 0 || !led) {
		head, add = items, nil
		clear(have)
	}
	for n, i := range at {
		parts, _ := openai.ContextParts(msgs[i])
		for k, p := range parts {
			stays[n][k] = !p.Instructs() || stays[n][k] && !lacks(p)
		}
		msgs[i] = openai.KeepParts(msgs[i], stays[n])
	}
	return head, add
}

func (codex) beside(hist []json.RawMessage, prompt json.RawMessage, lacks []json.RawMessage) ([]json.RawMessage, json.RawMessage) {
	return append(slices.Clone(hist), lacks...), prompt
}

// OpenCode.

// chatDate is the date in OpenCode's system message, the one fact that changes
// by itself there ("Today's date: Sat Jan 02 2027", 1.19.6 and 2.1.1). A
// system message that differs in nothing else stays as it is.
var chatDate = regexp.MustCompile(`Today's date: [A-Za-z0-9 ,/:-]*`)

// chatHead is how many of msgs are the system and developer messages at their
// head, all that instructs in OpenCode's conversation.
func chatHead(msgs []json.RawMessage) int {
	n := 0
	for n < len(msgs) && (role(msgs[n]) == "system" || role(msgs[n]) == "developer") {
		n++
	}
	return n
}

func (chatCompletions) given(msgs []json.RawMessage, _ []opening) []json.RawMessage {
	return msgs[:chatHead(msgs)]
}

func (chatCompletions) standing(msgs []json.RawMessage, _ []opening, want []json.RawMessage, _ bool) (head, add []json.RawMessage) {
	n := chatHead(msgs)
	undated := func(m json.RawMessage) string { return chatDate.ReplaceAllString(string(m), "") }
	switch {
	case n == 0:
		return nil, want // none there: build puts the fresh one first
	case len(want) == 0 || slices.EqualFunc(msgs[:n], want, func(a, b json.RawMessage) bool {
		if c, err := (chatCompletions{}).asHistory(b); err == nil {
			b = c
		}
		return undated(a) == undated(b)
	}):
		return nil, nil
	}
	clear(msgs[:n])
	return want, nil
}

func (chatCompletions) beside(hist []json.RawMessage, prompt json.RawMessage, lacks []json.RawMessage) ([]json.RawMessage, json.RawMessage) {
	return append(slices.Clone(lacks), hist...), prompt
}
