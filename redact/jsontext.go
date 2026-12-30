package redact

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// RestHidden is the line Text ends a text with that it hid to the end. No rule finds a
// name of a secret's in it.
const RestHidden = "[AgentBus hid the rest of this text, as it may hold a secret]"

// Text is s, what an outside service answered, with what String hides hidden. It is
// matched as String matches it, whole, and differs in how far the rest goes that a name
// such as password: hides. In JSON that would take every entry after it, so there it ends
// with the value the name stands in, or is the key of. Where that is not plain, the rest
// is all of the text, as in String, and RestHidden says so. A key of JSON is read as JSON
// reads it, its escapes too.
func Text(s string) string {
	r := reach{s: s, ends: map[int]int{}, values: map[[2]int]bool{}}
	var found spans
	if strings.Contains(s, `\u`) { // no other escape writes a letter, a digit, _ or -
		r.documents()
		for _, i := range r.escaped {
			found.add(r.rest(s, i))
		}
	}
	out := hide(s, r.rest, r.values, found)
	if r.cut || pemRunsOut(s) {
		out += "\n" + RestHidden
	}
	return out
}

// reach says how far the rest of a text goes from a place in it.
type reach struct {
	s       string
	read    bool
	strs    []jsonString
	ends    map[int]int     // where the value of a key ends, by where it starts
	escaped []int           // where the value starts of a key that is a secret's name, written with an escape
	values  map[[2]int]bool // the lists, objects and numbers rest gave whole
	cut     bool            // rest gave all that follows a place
}

// jsonString is a string of JSON in a text, its quotes too.
type jsonString struct {
	from, to int
	key      bool
}

func (r *reach) rest(text string, i int) (from, to int) {
	r.documents()
	// A string i is inside of. One that ends right at i says a secret comes and holds
	// none, and one that is a key has its value after it: both may be anywhere after.
	k, _ := slices.BinarySearchFunc(r.strs, i, func(t jsonString, i int) int { return t.from - i })
	if k--; k >= 0 && i < r.strs[k].to {
		if t := r.strs[k]; !t.key && i < t.to-1 {
			return unhidden(text, i, t.to-1)
		}
		return r.toEnd(text, i)
	}
	end, ok := r.ends[i]
	if !ok {
		return r.toEnd(text, i)
	}
	switch v := r.s[i:end]; {
	case v[0] == '"':
		return unhidden(text, i+1, end-1)
	case v == "null" || v == "true" || v == "false" || (v[0] == '[' || v[0] == '{') && strings.Trim(v[1:len(v)-1], " \t\r\n") == "":
		return 0, 0 // no secret, and what reads the JSON can tell that from a hidden one
	}
	r.values[[2]int{i, end}] = true
	return i, end
}

// toEnd is rest, and notes that the text is cut there.
func (r *reach) toEnd(text string, i int) (from, to int) {
	from, to = rest(text, i)
	r.cut = r.cut || from < to
	return from, to
}

// unhidden is the place from i to j, or nothing when that is exactly Marker.
func unhidden(s string, i, j int) (from, to int) {
	if s[i:j] == Marker {
		return 0, 0
	}
	return i, j
}

// documents reads each JSON object and list of s that starts a line and ends one: an
// answer of several parts holds one a part. What stands beside one on its line is no
// JSON's, so there the line is plain text. The reading that lines of plain text cost is
// bounded; past that, what follows is plain text too. They are read once.
func (r *reach) documents() {
	if r.read {
		return
	}
	r.read = true
	for i, spent := 0, 0; i < len(r.s) && spent <= len(r.s)+1<<20; {
		if c := r.s[i]; c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		line := len(r.s)
		if n := strings.IndexByte(r.s[i:], '\n'); n >= 0 {
			line = i + n
		}
		if c := r.s[i]; c == '{' || c == '[' {
			if json.Valid([]byte(r.s[i:line])) {
				r.document(i, line)
				i = line
				continue
			}
			var raw json.RawMessage
			d := json.NewDecoder(strings.NewReader(r.s[i:]))
			err := d.Decode(&raw)
			if err == nil {
				end := i + int(d.InputOffset())
				spent += 512 + end - i
				if after := strings.TrimLeft(r.s[end:], " \t\r"); after == "" || after[0] == '\n' {
					r.document(i, end)
					i, spent = end, spent-(end-i)
					continue
				}
			} else if bad := (*json.SyntaxError)(nil); errors.As(err, &bad) {
				spent += 512 + int(bad.Offset)
			} else {
				return // it never ends
			}
		}
		i = line
	}
}

// document notes the strings, the ends of the keys' values, and the keys written with an
// escape, of the JSON s holds from i to end.
func (r *reach) document(i, end int) {
	s := r.s
	space := func(i int) int { // the first place from i on that is no white space
		for i < end && strings.IndexByte(" \t\r\n", s[i]) >= 0 {
			i++
		}
		return i
	}
	var open []int // where each list or object that is open starts; -1 for one no key has
	keyed := false // the value that comes is a key's
	for i < end {
		from, value := i, false
		switch c := s[i]; {
		case c == '"':
			for i++; s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
			i++
			next := space(i)
			key := next < end && s[next] == ':'
			if key && secretEscaped(s[from:i]) {
				r.escaped = append(r.escaped, space(next+1))
			}
			r.strs = append(r.strs, jsonString{from: from, to: i, key: key})
			value = true
		case c == '{' || c == '[':
			if !keyed {
				from = -1
			}
			open, keyed = append(open, from), false
			i++
		case c == '}' || c == ']':
			i++
			if from = open[len(open)-1]; from >= 0 {
				r.ends[from] = i
			}
			open = open[:len(open)-1]
		case c == ':':
			keyed = true
			i++
		case strings.IndexByte(", \t\r\n", c) >= 0:
			i++
		default: // a number or a word
			for i < end && strings.IndexByte("{}[]:, \t\r\n", s[i]) < 0 {
				i++
			}
			value = true
		}
		if value {
			if keyed {
				r.ends[from] = i
			}
			keyed = false
		}
	}
}

// secretEscaped says key, a string of JSON, is written with a \u escape and says, read,
// that its value is a secret.
func secretEscaped(key string) bool {
	if !strings.Contains(key, `\u`) {
		return false
	}
	var name string
	return json.Unmarshal([]byte(key), &name) == nil && named.MatchString(name+":")
}
