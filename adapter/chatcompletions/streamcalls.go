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
	calls map[int]*toolCall // by place in the reply
	at    map[int]int       // the place an index now stands for
	index map[int]int       // the index of the call at a place, if it has one
	ids   map[string]int    // the place of the call with an id
	last  int               // the place of the last delta's call
	next  int               // the place after every call so far
}

func (s *streamedCalls) add(d callDelta) {
	if s.calls == nil {
		s.calls, s.at, s.ids = map[int]*toolCall{}, map[int]int{}, map[string]int{}
		s.index = map[int]int{}
	}
	p := s.place(d)
	s.last, s.next = p, max(s.next, p+1)
	if d.Index != nil {
		s.at[*d.Index], s.index[p] = p, *d.Index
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

// place is where d's call stands. A delta goes on with the call that has its
// id, unless the two have different indexes. If there is none, it goes on with
// the call at its index, or with the last call when it has no index. It begins
// another call when it has a name and a new id; without an index, a name is
// enough, unless the delta brings the missing id of a last call that is not
// complete yet. An index seen for the first time never goes on with a call of
// another index, also when that call has its place.
func (s *streamedCalls) place(d callDelta) int {
	if p, ok := s.ids[d.ID]; ok {
		if i, ok := s.index[p]; !ok || d.Index == nil || i == *d.Index {
			return p
		}
	}
	p := s.last
	if d.Index != nil {
		q, seen := s.at[*d.Index]
		if p = *d.Index; seen {
			p = q
		} else if _, taken := s.index[p]; taken {
			return s.next
		}
	}
	c := s.calls[p]
	if c == nil {
		return p
	}
	if d.Index != nil && (d.ID == "" || c.ID == "" || d.ID == c.ID) {
		return p // no second id: the index holds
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
