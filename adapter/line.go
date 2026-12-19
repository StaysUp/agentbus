package adapter

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Canon re-encodes JSON values for Line: map keys sorted, no spacing,
// numbers as written, and every cache_control key left out, since a harness
// moves its cache markers between requests of one conversation. A JSON null,
// or a value that is not JSON, adds nothing. It returns nil when nothing
// was added.
func Canon(raws ...json.RawMessage) []byte {
	var out []byte
	for _, raw := range raws {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			continue
		}
		b, err := json.Marshal(stripCache(v))
		if err != nil {
			continue
		}
		out = append(append(out, b...), '\n')
	}
	return out
}

func stripCache(v any) any {
	switch t := v.(type) {
	case map[string]any:
		delete(t, "cache_control")
		for k, e := range t {
			t[k] = stripCache(e)
		}
	case []any:
		for i, e := range t {
			t[i] = stripCache(e)
		}
	}
	return v
}

// HasPrompt says whether one of texts is prompt, spacing at either end left
// aside: what each adapter's Prompted compares, the texts being those its
// format's user messages carry (each text part, and the parts joined). An
// empty prompt is carried by none. It is own replay's test of the prompt
// (replay samePrompt), so the two never disagree on which request carries it.
func HasPrompt(prompt string, texts ...string) bool {
	p := strings.TrimSpace(prompt)
	if p == "" {
		return false
	}
	for _, t := range texts {
		if strings.TrimSpace(t) == p {
			return true
		}
	}
	return false
}
