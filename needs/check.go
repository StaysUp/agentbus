package needs

// The one check of a need as a person writes it: in a package's needs.runner,
// and in an agent's own needs. It was the packages' (packages/needs.go) until
// an agent could have needs of its own (0.8.2).

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The bounds of a need's texts: its how and its url in bytes, its short line in
// characters.
const (
	MaxHow   = 1024
	MaxShort = 80
	MaxURL   = 512
)

// LabelName is, in a regular expression, the name of a label on a machine
// (queue's labelShape), and of a need: a need no runner looks for is met by
// the label of its name, so each label may be needed, always-on too.
const LabelName = `[A-Za-z0-9][A-Za-z0-9._:-]{0,63}`

// NameShape is the shape of a need's name: a label's name.
var NameShape = regexp.MustCompile(`^` + LabelName + `$`)

// Refusal says which field of a need is refused, such as needs.runner[0].how,
// and why.
type Refusal struct {
	Field string
	Why   string
}

func (r *Refusal) Error() string { return r.Field + ": " + r.Why }

func refuse(field, why string, args ...any) *Refusal {
	if len(args) > 0 {
		why = fmt.Sprintf(why, args...)
	}
	return &Refusal{Field: field, Why: why}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Parse reads a list of needs at field, as JSON or YAML decodes it into Go's
// plain values: the one check of a need, for a package's needs.runner and an
// agent's own needs alike.
func Parse(v any, field string) ([]RunnerNeed, *Refusal) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, refuse(field, "must be a list of objects with name or os, and how, and optionally version, platforms, short and url")
	}
	var out []RunnerNeed
	seen := map[string]bool{}
	for i, e := range list {
		field := field + "[" + strconv.Itoa(i) + "]"
		m, ok := e.(map[string]any)
		if !ok {
			return nil, refuse(field, "must be an object with name or os, and how, and optionally version, platforms, short and url")
		}
		n, r := runnerNeed(m, field)
		if r != nil {
			return nil, r
		}
		// A machine runs one system, so a second one could never be met.
		if n.OS != "" && seen["os"] {
			return nil, refuse(field+".os", "is listed twice: a machine runs one operating system")
		} else if n.OS == "" && seen["name "+n.Name] {
			return nil, refuse(field+".name", "%s is listed twice", n.Name)
		}
		if n.OS != "" {
			seen["os"] = true
		} else {
			seen["name "+n.Name] = true
		}
		out = append(out, n)
	}
	return out, nil
}

// goosWords are the operating systems a need names, for its refusals.
const goosWords = "linux, darwin (macOS) or windows"

// runnerNeed reads one entry of needs.runner, at field: a thing by name, or an
// operating system.
func runnerNeed(m map[string]any, field string) (n RunnerNeed, r *Refusal) {
	_, isOS := m["os"]
	for _, k := range sortedKeys(m) {
		switch k {
		case "how", "short", "url":
		case "os":
			if n.OS, _ = m[k].(string); !OSOK(n.OS) {
				return n, refuse(field+".os", "must be "+goosWords)
			}
		case "name", "version", "platforms":
			if isOS {
				return n, refuse(field+"."+k, "is not supported beside os; an entry is one thing, a name or an os")
			}
		default:
			return n, refuse(field+"."+k, "is not supported; a runner need has name or os, and how, and optionally version, platforms, short and url")
		}
	}
	if !isOS {
		if n.Name, _ = m["name"].(string); !NameShape.MatchString(n.Name) {
			return n, refuse(field+".name", "is required: a label's name, a letter or digit, then up to 63 letters, digits and . _ : -, such as always-on")
		}
	}
	if v, ok := m["version"]; ok {
		if n.Version, _ = v.(string); !RangeOK(n.Version) {
			return n, refuse(field+".version", BadRange)
		}
	}
	if n.How, n.Short, n.URL, r = Texts(m, field, true); r != nil {
		return n, r
	}
	if v, ok := m["platforms"]; ok {
		n.Platforms, r = platformsOf(v, field+".platforms")
	}
	return n, r
}

// platformsOf reads a need's platforms, at field: texts by operating system.
func platformsOf(v any, field string) (map[string]Platform, *Refusal) {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, refuse(field, "must be an object of "+goosWords+", each with how, short or url")
	}
	out := map[string]Platform{}
	for _, goos := range sortedKeys(m) {
		on := field + "." + goos
		if !OSOK(goos) {
			return nil, refuse(on, "is not supported; a platform is "+goosWords)
		}
		texts, ok := m[goos].(map[string]any)
		if !ok || len(texts) == 0 {
			return nil, refuse(on, "must be an object with how, short or url")
		}
		for _, k := range sortedKeys(texts) {
			if k != "how" && k != "short" && k != "url" {
				return nil, refuse(on+"."+k, "is not supported; a platform has how, short and url")
			}
		}
		how, short, link, r := Texts(texts, on, false)
		if r != nil {
			return nil, r
		}
		out[goos] = Platform{How: how, Short: short, URL: link}
	}
	return out, nil
}

// Texts are the texts of the need m at field: its how, which required asks
// for, and its short line and its link, "" for one it has not.
func Texts(m map[string]any, field string, required bool) (how, short, link string, r *Refusal) {
	if _, ok := m["how"]; !ok && required {
		return "", "", "", refuse(field+".how", "is required: how a person gets it, in plain text")
	} else if ok {
		if how, r = needText(m, field, "how"); r != nil {
			return "", "", "", r
		}
	}
	if len(how) > MaxHow {
		return "", "", "", refuse(field+".how", "must be at most %d bytes", MaxHow)
	}
	if _, ok := m["short"]; ok {
		if short, r = needText(m, field, "short"); r != nil {
			return "", "", "", r
		}
		if utf8.RuneCountInString(short) > MaxShort {
			return "", "", "", refuse(field+".short", "must be at most %d characters", MaxShort)
		}
	}
	if _, ok := m["url"]; ok {
		if link, r = needText(m, field, "url"); r != nil {
			return "", "", "", r
		}
		// A screen opens it as it is, so it is a web page and nothing else.
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsFunc(link, notInLink) || len(link) > MaxURL {
			return "", "", "", refuse(field+".url", "must be an https address in plain ASCII, with no quote, angle bracket or backslash and no name or password in it, at most %d bytes", MaxURL)
		}
	}
	return how, short, link, nil
}

// notInLink is any rune but the visible ASCII ones, which keeps out a host that
// only looks like another, and the quotes and brackets that could end the
// markup a link is written into.
func notInLink(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune("\"'<>`\\", r) }

// needText is m's text k, of the need at field: a person reads it as it is.
func needText(m map[string]any, field, k string) (string, *Refusal) {
	field += "." + k
	s, ok := m[k].(string)
	if s = strings.TrimSpace(s); !ok || s == "" {
		return "", refuse(field, "must be plain text, not empty")
	}
	// Not printable: control characters, line breaks of any kind, and what is
	// invisible or turns the order of the text round.
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", refuse(field, "must be plain text on one line, with no invisible character; a folded YAML text (>-) may take several lines in the file")
	}
	if r := NoInputs(s, field); r != nil {
		return "", r
	}
	return s, nil
}

// NoInputs refuses an expression anywhere in v: a role's lines are the
// package's, never filled by the caller, who sends policy to choose others.
func NoInputs(v any, field string) *Refusal {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(v) {
			if r := NoInputs(v[k], field+"."+k); r != nil {
				return r
			}
		}
	case []any:
		for i, e := range v {
			if r := NoInputs(e, field+"["+strconv.Itoa(i)+"]"); r != nil {
				return r
			}
		}
	case string:
		if strings.Contains(v, "$inputs") || strings.Contains(v, "${") {
			return refuse(field, "takes no input: what a package needs is its own to say")
		}
	}
	return nil
}
