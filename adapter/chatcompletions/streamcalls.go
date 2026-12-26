package chatcompletions

import (
	"encoding/json"
	"maps"
	"slices"
)

// callDelta is one piece of a tool call in a stream chunk.
type callDelta struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// streamedCalls joins a stream's tool call deltas into whole calls. The zero
// value is ready to use.
//
// OpenAI gives each call its own index and repeats it on every delta. Some
// servers do not, and their parallel calls must not run into one:
//   - Ollama 0.20.4 sends every call at index 0, each with its own id
//     (github.com/ollama/ollama/issues/15457, 2026-04-09; seen live with
//     functiongemma:270m, 2026-12-26).
//   - Gemini's OpenAI endpoint sends no index (discuss.ai.google.dev/t/59886,
//     2025-01-10).
//
// OpenCode's parser keeps such calls apart too (anomalyco/opencode ea60307,
// packages/ai/src/protocols/openai-chat.ts, 2026-12-21).
type streamedCalls struct {
	calls   map[int]*toolCall // by place in the reply
	at      map[int]int       // the place an index now stands for
	indexed map[int]bool      // the places whose call came with an index
	ids     map[string]int    // the place of the call with an id
	last    int               // the place of the last delta's call
	next    int               // the place after every call so far
}

func (s *streamedCalls) add(d callDelta) {
	if s.calls == nil {
		s.calls, s.at, s.ids = map[int]*toolCall{}, map[int]int{}, map[string]int{}
		s.indexed = map[int]bool{}
	}
	p := s.place(d)
	s.last, s.next = p, max(s.next, p+1)
	if d.Index != nil {
		s.at[*d.Index], s.indexed[p] = p, true
	}
	c := s.calls[p]
	if c == nil {
		c = &toolCall{}
		s.calls[p] = c
	}
	if d.ID != "" {
		c.ID = d.ID
		s.ids[d.ID] = p
	}
	if d.Type != "" {
		c.Type = d.Type
	}
	if d.Function.Name != "" {
		c.Function.Name = d.Function.Name
	}
	c.Function.Arguments += d.Function.Arguments
}

// place is where d's call stands. A delta goes on with the call at its index,
// or with the last call when it has no index. It begins another call when it
// has a name and a new id; without an index, a name is enough, unless the
// delta brings the missing id of a last call that is not complete yet. An
// index seen for the first time begins a call too, also when a call of another
// index has its place, unless the delta's id is that of a call with no index.
func (s *streamedCalls) place(d callDelta) int {
	p, taken := s.last, false
	if d.Index != nil {
		q, seen := s.at[*d.Index]
		if p = *d.Index; seen {
			p = q
		}
		taken = !seen && s.indexed[p]
	}
	c := s.calls[p]
	if c == nil {
		return p
	}
	q, known := s.ids[d.ID]
	if taken {
		if known && !s.indexed[q] {
			return q
		}
		return s.next
	}
	if d.ID != "" && d.ID == c.ID {
		return p
	}
	if d.Index != nil && (d.ID == "" || c.ID == "") {
		return p // no second id: the index holds
	}
	if known {
		return q
	}
	late := d.ID != "" && c.ID == "" && d.Function.Name == c.Function.Name &&
		!json.Valid([]byte(c.Function.Arguments))
	if d.Function.Name != "" && !late {
		return s.next
	}
	return p
}

// whole returns the calls in the reply's order.
func (s *streamedCalls) whole() []toolCall {
	var out []toolCall
	for _, p := range slices.Sorted(maps.Keys(s.calls)) {
		out = append(out, *s.calls[p])
	}
	return out
}
