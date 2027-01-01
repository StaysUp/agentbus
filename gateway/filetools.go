package gateway

// The mark on a file tool's call that names a path outside the turn's folders
// (event.ToolOutside). The paths are read here, out of the call's input, by
// the harness's registry entry (harness.FileTools). Whether one is outside is the
// runner's to say, by the folders' real paths (run's outside.go): this package
// touches no file. Nothing is refused, and the agent is told nothing.

import (
	"encoding/json"
	"strings"

	"github.com/staysup/agentbus/harness"
)

// FileCalls are a run turn's file tools, and what says of the paths one call
// names whether any is outside the turn's folders. known false: the paths are a
// side call's, whose program may work in another folder, so a relative path is
// not read. A zero one marks nothing.
type FileCalls struct {
	Tools   harness.FileTools
	Outside func(paths []string, known bool) bool
}

// SetFiles sets what gives a run's turn's FileCalls. Call it before serving.
func (g *Gateway) SetFiles(f func(session, turn string) FileCalls) { g.files = f }

// outside says a call of the tool name with input names a path outside the
// turn's folders. False too for a call that cannot be read.
func (f FileCalls) outside(name string, input json.RawMessage, side bool) bool {
	if f.Outside == nil {
		return false
	}
	for _, t := range f.Tools.Tools {
		if t.Tool == name {
			paths := distinct(pathsOf(t, input))
			return len(paths) > 0 && f.Outside(paths, !side)
		}
	}
	return false
}

// maxPaths is how many paths of one call are looked at: each costs a few reads of
// the disk, and a call may name any number. The rest have no say.
const maxPaths = 100

// distinct is each of paths once, the first maxPaths of them.
func distinct(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if len(out) == maxPaths {
			break
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// pathsOf are the paths a call of t names in input, those that can be read.
func pathsOf(t harness.FileTool, input json.RawMessage) []string {
	raw := input
	if t.Field != "" {
		var obj map[string]json.RawMessage
		if json.Unmarshal(input, &obj) != nil {
			return nil
		}
		raw = obj[t.Field]
	}
	var text string
	if json.Unmarshal(raw, &text) != nil || text == "" {
		return nil
	}
	switch t.Holds {
	case harness.OnePath:
		return []string{text}
	case harness.PatchPaths:
		return patchPaths(text)
	case harness.ScriptPaths:
		return scriptPaths(text)
	}
	return nil
}

// patchHeaders start the lines of a patch that name a file (codex-cli 0.164.0
// and opencode 2.1.1, 2026-12-30). A line of a file's text starts with +, - or a
// space, so none of it reads as one.
var patchHeaders = []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "}

// patchPaths are the paths the headers of a patch name.
func patchPaths(patch string) []string {
	var out []string
	for line := range strings.Lines(patch) {
		for _, h := range patchHeaders {
			if p, ok := strings.CutPrefix(line, h); ok {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// scriptPaths are the paths of the patches a codex exec script plainly applies:
// tools.apply_patch(…) of one string literal, or of a name the script gives a
// literal once and uses nowhere else. This reads tokens and is no parser, so
// anything else names none: a patch built as the script runs, joined or passed on.
func scriptPaths(script string) []string {
	toks, ok := scriptTokens(script)
	if !ok {
		return nil
	}
	at := func(i int) scriptToken {
		if i < 0 || i >= len(toks) {
			return scriptToken{}
		}
		return toks[i]
	}
	used := map[string]int{}     // how often the script says a name
	given := map[string]string{} // the literal a name is given as it is declared
	for i, t := range toks {
		if !t.word {
			continue
		}
		used[t.text]++
		switch at(i - 1).text {
		case "const", "let", "var":
			// The literal is the whole value: a statement starts after it.
			end := at(i + 3)
			if at(i+1).is("=") && at(i+2).literal && (end.is(";") || end == scriptToken{} || end.word && end.text != "in" && end.text != "instanceof") {
				given[t.text] = at(i + 2).text
			}
		}
	}
	var out []string
	for i := range toks {
		if !at(i).says("tools") || at(i-1).is(".") || !at(i+1).is(".") || !at(i+2).says("apply_patch") || !at(i+3).is("(") || !at(i+5).is(")") {
			continue
		}
		switch arg := at(i + 4); {
		case arg.literal:
			out = append(out, patchPaths(arg.text)...)
		case arg.word && used[arg.text] == 2:
			out = append(out, patchPaths(given[arg.text])...)
		}
	}
	return out
}

// scriptToken is a word, a string literal by its value, or one other character.
type scriptToken struct {
	text          string
	word, literal bool
}

func (t scriptToken) is(c string) bool   { return !t.word && !t.literal && t.text == c }
func (t scriptToken) says(w string) bool { return t.word && t.text == w }

// scriptTokens are a script's tokens, its comments left out. Not ok where a
// string's end cannot be told for sure: a literal that never ends, a template with
// a ${…} in it, and a / that is no comment, which may start a regular expression.
func scriptTokens(script string) (toks []scriptToken, ok bool) {
	for i := skipJS(script, 0); i < len(script); i = skipJS(script, i) {
		switch c := script[i]; {
		case c == '/':
			return nil, false
		case c == '"' || c == '\'' || c == '`':
			text, end, whole := jsString(script, i)
			if !whole || c == '`' && strings.Contains(script[i:end], "${") {
				return nil, false
			}
			toks, i = append(toks, scriptToken{text: text, literal: true}), end
		case isIdent(c):
			k := i
			for k < len(script) && isIdent(script[k]) {
				k++
			}
			toks, i = append(toks, scriptToken{text: script[i:k], word: true}), k
		default:
			toks, i = append(toks, scriptToken{text: script[i : i+1]}), i+1
		}
	}
	return toks, true
}
