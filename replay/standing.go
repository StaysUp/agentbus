package replay

// What instructs the agent belongs to its turn, never to the history: the
// rules and the role, its instruction files (CLAUDE.md, AGENTS.md), the memory
// index, its skills. Each request carries its own turn's copy and no earlier
// turn's. One rule for the three formats (format.standing, then build):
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
// A fact of the moment is no instruction: where the agent runs, what it may
// do, the date. The newest goes before the prompt and the older ones stay, as
// said then, so a new day costs no cache. Each format says in one place which
// is which: openai's facts, claudeFacts and chatDate.
//
// (2027-01-02, the live check of 0.8.3: a removed rule was still followed in
// codex, and a changed CLAUDE.md never reached a session's later turns.)

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/body"
)

// without is h with msgs for its messages, and src for where they are.
func (h *history) without(f format, msgs []json.RawMessage, src []source) *history {
	out := *h
	out.cut = changedFrom(h.messages, msgs)
	out.messages, out.src = staleThinking(f, h.messages, msgs), src
	return &out
}

// sources is h.src, one for each message.
func (h *history) sources() []source {
	return append(slices.Clone(h.src[:min(len(h.src), len(h.messages))]), make([]source, max(0, len(h.messages)-len(h.src)))...)
}

// Claude Code.

// claudeFacts open the reminders in front of a person's words that do not
// instruct: the environment, and the read of a file an "@path" in the prompt
// names, which belongs to what was said. Every other reminder there does:
// CLAUDE.md with the memory index, the account's facts, the commit
// attribution (2.1.358), and the "Instruction files were re-read" one of a
// turn the tool resumed itself.
var claudeFacts = []string{envHeader, "Called the ", "Result of calling the "}

// claudeInstructs is m's blocks, m a person's message, and which of them
// instruct; nil when none does. They are among the reminders in front of the
// person's words. The image or document of an "@path" stands between those
// (2.1.358, 2027-01-02: [Called the Read tool] [image] [CLAUDE.md] [the
// prompt]), so context, which ends at it, does not find them all.
func claudeInstructs(m json.RawMessage) (blocks []json.RawMessage, instructs []bool) {
	if role(m) != "user" || !bytes.Contains(m, []byte("system-reminder")) {
		return nil, nil
	}
	blocks, _ = body.Elements(field(m, "content"))
	found, n := false, 0
	instructs = make([]bool, len(blocks))
	for ; n < len(blocks); n++ {
		b := blocks[n]
		if t := body.Label(b, "type"); t == "image" || t == "document" {
			continue
		} else if !isReminder(b) {
			break
		}
		t := strings.TrimLeft(strings.TrimPrefix(textOf(field(b, "text")), reminderMark), "\n")
		instructs[n] = !slices.ContainsFunc(claudeFacts, func(f string) bool { return strings.HasPrefix(t, f) })
		found = found || instructs[n]
	}
	// Reminders with no words after them are no person's message.
	if !found || n == len(blocks) {
		return nil, nil
	}
	return blocks, instructs
}

// claudeStands says msgs hold a block that instructs.
func claudeStands(msgs []json.RawMessage) bool {
	return slices.ContainsFunc(msgs, func(m json.RawMessage) bool { _, is := claudeInstructs(m); return is != nil })
}

// claudeStanding is what instructs in msgs, the person's message of a fresh
// request, without cache_control: the Read call of an "@path" has one, and a
// request may hold four.
func claudeStanding(msgs []json.RawMessage) ([]json.RawMessage, error) {
	var out []json.RawMessage
	for _, m := range msgs {
		blocks, is := claudeInstructs(m)
		for i, yes := range is {
			if yes {
				b, err := stripBlock(blocks[i])
				if err != nil {
					return nil, err
				}
				out = append(out, b)
			}
		}
	}
	return out, nil
}

// sameTexts says the blocks of a and b read the same; Claude Code ends the
// last reminder with a line break or not.
func sameTexts(a, b []json.RawMessage) bool {
	return slices.EqualFunc(a, b, func(x, y json.RawMessage) bool {
		return strings.TrimSpace(textOf(field(x, "text"))) == strings.TrimSpace(textOf(field(y, "text")))
	})
}

func (claude) standing(h *history, req request, front bool) *history {
	want, err := claudeStanding(req.msgs[:req.person])
	if err != nil || len(h.messages) == 0 {
		return h
	}
	msgs, kept, lead := h.messages, false, leadingUser(h.messages)
	change := func(i int, m json.RawMessage) {
		if &msgs[0] == &h.messages[0] {
			msgs = slices.Clone(msgs)
		}
		msgs[i] = m
	}
	for i, m := range h.messages {
		blocks, is := claudeInstructs(m)
		if is == nil {
			continue
		}
		var have, rest []json.RawMessage
		ctx, _ := claude{}.context(m)
		led := !slices.Contains(is[len(ctx):], true) // none behind an image, where the budget's step would not keep it
		for k, b := range blocks {
			if is[k] {
				have = append(have, b)
			} else {
				rest = append(rest, b)
			}
		}
		if !kept && sameTexts(have, want) && (!front || i < lead && led) {
			kept = true
			continue
		}
		if out, ok := setField(m, "content", joinArray(rest)); ok {
			change(i, out)
		}
	}
	if front && !kept && len(want) > 0 {
		change(0, withContext(msgs[0], want))
	}
	if &msgs[0] == &h.messages[0] {
		return h
	}
	return h.without(claude{}, msgs, h.src)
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
		if (codex{}).promptTexts(items[i]) == nil {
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

func (codex) standing(h *history, req request, front bool) *history {
	want := map[string][]string{}
	var own []json.RawMessage // the fresh request's instructions, for the head
	for _, it := range req.msgs[:req.at.at] {
		parts, _ := openai.ContextParts(it)
		keep := make([]bool, len(parts))
		for i, p := range parts {
			if keep[i] = p.Instructs(); keep[i] {
				want[p.Kind] = append(want[p.Kind], string(p.Content))
			}
		}
		if it = openai.KeepParts(it, keep); it != nil {
			own = append(own, it)
		}
	}
	at := codexStanding(h.messages)
	if len(at) == 0 {
		return h // no context at all: build puts the fresh one first
	}
	// Each kind's copy stays when the history holds it as it is now, the
	// first one that does; one the history holds in part goes.
	parts, keep := map[int][]openai.ContextPart{}, map[int][]bool{}
	have, head := map[string]int{}, true // head: all that stays is at the head
	for n, i := range at {
		parts[i], _ = openai.ContextParts(h.messages[i])
		keep[i] = make([]bool, len(parts[i]))
		for k, p := range parts[i] {
			switch seen := have[p.Kind]; {
			case !p.Instructs():
				keep[i][k] = true
			case seen < len(want[p.Kind]) && want[p.Kind][seen] == string(p.Content):
				keep[i][k] = true
				have[p.Kind]++
				head = head && i == n
			}
		}
	}
	whole := true
	for k, w := range want {
		whole = whole && have[k] == len(w)
	}
	put := front && !(whole && head)
	var msgs []json.RawMessage
	var src []source
	if put {
		msgs, src = append(msgs, own...), make([]source, len(own))
	}
	was := h.sources()
	for i, it := range h.messages {
		for k, p := range parts[i] {
			keep[i][k] = keep[i][k] && (!p.Instructs() || !put && have[p.Kind] == len(want[p.Kind]))
		}
		if parts[i] != nil {
			it = openai.KeepParts(it, keep[i])
		}
		if it != nil {
			msgs, src = append(msgs, it), append(src, was[i])
		}
	}
	if len(msgs) == len(h.messages) && changedFrom(h.messages, msgs) == len(msgs) {
		return h
	}
	return h.without(codex{}, msgs, src)
}

// OpenCode.

// chatDate is the date in OpenCode's system message, the one fact that changes
// by itself there ("Today's date: Sat Jan 02 2027", 1.19.6 and 2.1.1). A
// system message that differs in nothing else stays as it is.
var chatDate = regexp.MustCompile(`Today's date: [A-Za-z0-9 ,/:-]*`)

func (chatCompletions) standing(h *history, req request, _ bool) *history {
	head := 0
	for head < len(h.messages) && (role(h.messages[head]) == "system" || role(h.messages[head]) == "developer") {
		head++
	}
	now := req.msgs[:max(req.at.at, 0)]
	undated := func(m json.RawMessage) string { return chatDate.ReplaceAllString(string(m), "") }
	if head == 0 || len(now) == 0 || slices.EqualFunc(h.messages[:head], now, func(a, b json.RawMessage) bool {
		if c, err := (chatCompletions{}).asHistory(b); err == nil {
			b = c
		}
		return undated(a) == undated(b)
	}) {
		return h // none there: build puts the fresh one first
	}
	return h.without(chatCompletions{}, append(slices.Clone(now), h.messages[head:]...),
		append(make([]source, len(now)), h.sources()[head:]...))
}
