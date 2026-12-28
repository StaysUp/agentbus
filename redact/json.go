package redact

import (
	"bytes"
	"encoding/json"
	"strings"
)

// A JSONRule says which strings of a JSON document are matched. Nil matches
// every string, keys included: a request body, which is all conversation.
type JSONRule struct {
	// Own are the keys whose values AgentBus made itself (an event's kind and
	// ids): their values are never matched, a list's or an object's whole, so a value that was remembered
	// by mistake cannot change them. A key's name is AgentBus's too, so keys
	// are not matched either, except under Free.
	Own map[string]bool
	// Free are the keys whose values are any JSON, made by someone else (a
	// program's data, a tool's input): every string under them is matched,
	// keys included, whatever its name.
	Free map[string]bool
}

// walkStrings is b, JSON, with each string the rule matches passed through
// f as its decoded text. A string f changes is encoded again; every other
// byte is kept as it was, so a key, white space and escapes stay as they
// were. A number is passed through f as its text too, but only where any
// JSON goes (a nil rule, or under a Free key), never in AgentBus's own
// fields: an all-digit cookie a tool echoes as a number is a credential
// too. A number f changes becomes a JSON string of what f made of it
// ("[hidden]"), so the document stays valid; a reader that wants a number
// there gets a string. b that is not valid JSON is matched as plain text,
// whole.
func walkStrings(b []byte, rule *JSONRule, f func(string) string) []byte {
	if !json.Valid(b) {
		return []byte(f(string(b)))
	}
	type level struct {
		object bool
		free   bool   // under a Free key
		own    bool   // under an Own key: nothing in it is matched
		key    string // an object's current key
		ownVal bool   // the current key's value is AgentBus's own
	}
	var stack []level
	free := rule == nil
	out := make([]byte, 0, len(b))
	expectKey := false
	for i := 0; i < len(b); {
		c := b[i]
		switch c {
		case '"':
			j := i + 1
			for b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			tok := b[i : j+1]
			var s string
			_ = json.Unmarshal(tok, &s) // valid: json.Valid held
			top := len(stack) - 1
			switch {
			case top >= 0 && stack[top].own:
				out = append(out, tok...)
				expectKey = false
			case expectKey:
				if free || (top >= 0 && stack[top].free) {
					out = appendString(out, tok, s, f)
				} else {
					out = append(out, tok...)
				}
				if top >= 0 {
					stack[top].key = s
					stack[top].ownVal = !stack[top].free && rule != nil && rule.Own[s]
				}
				expectKey = false
			case top >= 0 && stack[top].object && stack[top].ownVal:
				out = append(out, tok...)
			default:
				out = appendString(out, tok, s, f)
			}
			i = j + 1
			continue
		case '{', '[':
			fr, own := free, false
			if top := len(stack) - 1; top >= 0 {
				l := stack[top]
				fr = l.free || (l.object && rule != nil && rule.Free[l.key])
				own = l.own || (l.object && l.ownVal)
			}
			stack = append(stack, level{object: c == '{', free: fr, own: own})
			expectKey = c == '{'
		case '}', ']':
			stack = stack[:len(stack)-1]
		case ',':
			expectKey = len(stack) > 0 && stack[len(stack)-1].object
		default:
			if c == '-' || '0' <= c && c <= '9' {
				j := i + 1
				for j < len(b) && strings.IndexByte("+-.eE0123456789", b[j]) >= 0 {
					j++
				}
				num := b[i:j]
				anyJSON := free
				if top := len(stack) - 1; top >= 0 {
					l := stack[top]
					anyJSON = !l.own && !(l.object && l.ownVal) &&
						(l.free || (l.object && rule != nil && rule.Free[l.key]))
				}
				if anyJSON {
					out = appendNumber(out, num, f)
				} else {
					out = append(out, num...)
				}
				i = j
				continue
			}
		}
		out = append(out, c)
		i++
	}
	return out
}

// appendNumber appends num, a JSON number, or f of its text as a JSON string
// when f changes it.
func appendNumber(out, num []byte, f func(string) string) []byte {
	s := string(num)
	if r := f(s); r != s {
		return appendString(out, nil, s, func(string) string { return r })
	}
	return append(out, num...)
}

// appendString appends tok, a JSON string whose text is s, or f(s) encoded
// again when f changes it.
func appendString(out, tok []byte, s string, f func(string) string) []byte {
	r := f(s)
	if r == s {
		return append(out, tok...)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(r)
	return append(out, bytes.TrimRight(buf.Bytes(), "\n")...)
}
