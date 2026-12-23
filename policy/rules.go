package policy

// A policy's rules, as a policy package's spec holds them and its check reads
// them (DESIGN_policy_on_keys.md, section 3). Nothing decides by them yet:
// 0.7.3's third slice adds Decide and puts them on a key.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rule names an action and, if wanted, a resource: an allow lets it, a
// forbid refuses it.
type Rule struct {
	// Action is a level's word (read, write, delete, send, permissions), an
	// action of the vocabulary (an op such as startTurn, or checkFolder), or
	// a tool's call: tool:read, tool:write, tool:send or tool:delete.
	Action string `json:"action" doc:"A level (read, write, delete, send or permissions), an operation's name such as startTurn, or an outside tool's call: tool:read, tool:write, tool:send or tool:delete."`
	// On is the resource, Type::name; a trailing * matches a prefix. Empty
	// is absent, any resource: a rule read from a tree (SpecOf) that holds on
	// empty is refused, so "" never reaches here from a file or a with.
	On string `json:"on,omitempty" doc:"The resource, Type::name, with Type one of Agent, Session, Turn, Workspace, Key, Tool and Model, and name what that type's own names allow; only a trailing * matches a prefix, such as Tool::github_*. Absent: any resource. Present, it is never empty."`
	// Except lists what the rule skips: resources, or, for a rule on a
	// level, action names filed under that level.
	Except []string `json:"except,omitempty" doc:"What the rule skips: resources, or, when action is a level, names of actions under that level, such as createAgent under permissions."`
}

// Budget is a spending limit: limit_usd per request tree or per calendar
// month (UTC).
type Budget struct {
	LimitUSD float64 `json:"limit_usd" doc:"The most it may spend, in US dollars, more than 0."`
	Per      string  `json:"per" doc:"tree: one request tree. month: every turn under the key and the keys made from it, in the calendar month (UTC)."`
}

// Spec is a policy's rules: what it allows, what it forbids, and its budget.
// An absent or empty allow allows nothing, and a forbid wins over an allow.
type Spec struct {
	Allow  []Rule  `json:"allow,omitempty" doc:"The rules it allows. Absent or empty: it allows nothing."`
	Forbid []Rule  `json:"forbid,omitempty" doc:"The rules it forbids; a forbid wins over an allow."`
	Budget *Budget `json:"budget,omitempty" doc:"Its spending limit. Absent: none of its own."`
}

// The budget's periods.
const (
	PerTree  = "tree"
	PerMonth = "month"
)

// Refusal is why a policy's rules are refused: the field, such as
// allow[1].on, and what is wrong with it, in fixed words.
type Refusal struct {
	Field string
	Why   string
}

func (r *Refusal) Error() string {
	if r.Field == "" {
		return r.Why
	}
	return r.Field + ": " + r.Why
}

func refuse(field, why string, args ...any) *Refusal {
	if len(args) > 0 {
		why = fmt.Sprintf(why, args...)
	}
	return &Refusal{Field: field, Why: why}
}

// specFields are the fields of a policy's rules.
var specFields = []string{"allow", "forbid", "budget"}

// NameCheck says what is wrong with name as a name of resource type typ,
// such as a saved agent's name for Agent, or "". It is each type's own check
// (packages.ResourceName); policy imports nothing, so it is handed in. It is
// asked only of a whole name, never of a prefix before a trailing *.
type NameCheck func(typ, name string) string

// SpecOf checks a policy's rules read as a plain tree (objects as
// map[string]any, lists as []any, strings, and numbers as int or float64,
// as YAML or JSON decodes them) and makes them. Every refusal names its
// field and what is wrong, such as an unknown level, action or resource.
// names checks each resource's name by its type.
func SpecOf(tree map[string]any, names NameCheck) (Spec, *Refusal) {
	for _, k := range sortedKeys(tree) {
		if !contains(specFields, k) {
			return Spec{}, refuse(k, "is not a field of a policy (allow, forbid, budget)")
		}
	}
	if r := noNulls(tree, "", specFields); r != nil {
		return Spec{}, r
	}
	var s Spec
	var r *Refusal
	if s.Allow, r = rulesOf(tree["allow"], "allow", names); r != nil {
		return Spec{}, r
	}
	if s.Forbid, r = rulesOf(tree["forbid"], "forbid", names); r != nil {
		return Spec{}, r
	}
	if s.Budget, r = budgetOf(tree["budget"]); r != nil {
		return Spec{}, r
	}
	return s, nil
}

// Check is SpecOf for rules already made, such as a decoded request's. An
// empty On there is absent: a request read as a tree refuses one first.
func (s Spec) Check(names NameCheck) *Refusal {
	for _, list := range []struct {
		name  string
		rules []Rule
	}{{"allow", s.Allow}, {"forbid", s.Forbid}} {
		for i, rule := range list.rules {
			if r := rule.check(list.name+"["+strconv.Itoa(i)+"]", names); r != nil {
				return r
			}
		}
	}
	if s.Budget != nil {
		return s.Budget.check()
	}
	return nil
}

func rulesOf(v any, field string, names NameCheck) ([]Rule, *Refusal) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, refuse(field, "must be a list of rules, each with action and optionally on and except")
	}
	out := make([]Rule, 0, len(list))
	for i, e := range list {
		f := field + "[" + strconv.Itoa(i) + "]"
		m, ok := e.(map[string]any)
		if !ok {
			return nil, refuse(f, "must be a rule: an object with action and optionally on and except")
		}
		for _, k := range sortedKeys(m) {
			if !contains([]string{"action", "on", "except"}, k) {
				return nil, refuse(f+"."+k, "is not a field of a rule (action, on, except)")
			}
		}
		if r := noNulls(m, f+".", []string{"on", "except"}); r != nil {
			return nil, r
		}
		var rule Rule
		a, ok := m["action"].(string)
		if !ok {
			return nil, refuse(f+".action", "is required: a level, an operation's name or a tool's call, as a string")
		}
		rule.Action = a
		if on, present := m["on"]; present && on != nil {
			s, ok := on.(string)
			if !ok {
				return nil, refuse(f+".on", "must be a resource, Type::name, as a string")
			}
			if s == "" {
				// Read as absent it would match any resource: an allow, or
				// an input left empty, would widen to everything.
				return nil, refuse(f+".on", "is empty: leave on out for any resource, or name one, Type::name")
			}
			rule.On = s
		}
		if ex, present := m["except"]; present && ex != nil {
			l, ok := ex.([]any)
			if !ok {
				return nil, refuse(f+".except", "must be a list of resources or action names")
			}
			for j, x := range l {
				s, ok := x.(string)
				if !ok {
					return nil, refuse(f+".except["+strconv.Itoa(j)+"]", "must be a resource or an action name, as a string")
				}
				rule.Except = append(rule.Except, s)
			}
		}
		if r := rule.check(f, names); r != nil {
			return nil, r
		}
		out = append(out, rule)
	}
	return out, nil
}

// check refuses a rule that names an unknown level, action or resource.
func (rule Rule) check(field string, names NameCheck) *Refusal {
	level, ok := ActionLevel(rule.Action)
	if !ok {
		return refuse(field+".action", "%s is no level, action or tool call: a level is read, write, delete, send or permissions, an action is an operation's name such as startTurn, and a tool call is tool:read, tool:write, tool:send or tool:delete", strconv.Quote(rule.Action))
	}
	tool := strings.HasPrefix(rule.Action, toolPrefix)
	if rule.On != "" {
		if r := checkResource(rule.On, field+".on", names); r != nil {
			return r
		}
		if tool && !strings.HasPrefix(rule.On, "Tool::") {
			return refuse(field+".on", "%s is no tool: a tool's call takes a resource Tool::name", strconv.Quote(rule.On))
		}
	}
	_, isLevel := LevelOf(rule.Action)
	for j, x := range rule.Except {
		f := field + ".except[" + strconv.Itoa(j) + "]"
		if strings.Contains(x, "::") {
			if r := checkResource(x, f, names); r != nil {
				return r
			}
			if tool && !strings.HasPrefix(x, "Tool::") {
				return refuse(f, "%s is no tool: a tool's call skips only resources Tool::name", strconv.Quote(x))
			}
			continue
		}
		l, ok := actions[x]
		switch {
		case !ok:
			return refuse(f, "%s is no resource (Type::name) and no action's name", strconv.Quote(x))
		case !isLevel:
			return refuse(f, "%s is an action's name, and only a rule on a level skips actions; this rule's action is %s", strconv.Quote(x), rule.Action)
		case l != level:
			return refuse(f, "%s is under %s, not under this rule's level, %s", strconv.Quote(x), l, level)
		}
	}
	return nil
}

// checkResource refuses s unless it is Type::name of a known type, whose
// name is no pattern but a trailing *, and fits the type's own names: a whole
// name by names, a prefix before * by text alone.
func checkResource(s, field string, names NameCheck) *Refusal {
	typ, name, ok := strings.Cut(s, "::")
	if !ok {
		return refuse(field, "%s is no resource: a resource is Type::name, such as Tool::github_*", strconv.Quote(s))
	}
	if !contains(ResourceTypes, typ) {
		return refuse(field, "%s names no known type of resource: the types are %s", strconv.Quote(typ), strings.Join(ResourceTypes, ", "))
	}
	prefix, pattern := strings.CutSuffix(name, "*")
	switch {
	case name == "":
		return refuse(field, "names no %s: the name after %s:: is empty", strings.ToLower(typ), typ)
	case strings.Contains(prefix, "*"):
		return refuse(field, "%s holds * other than as its last character: only a trailing * matches, a prefix", strconv.Quote(name))
	case !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl):
		return refuse(field, "%s holds a control character", strconv.Quote(name))
	case strings.TrimLeftFunc(name, unicode.IsSpace) != name:
		return refuse(field, "%s starts with a space", strconv.Quote(name))
	case pattern:
		return nil
	case strings.TrimRightFunc(name, unicode.IsSpace) != name:
		return refuse(field, "%s ends with a space", strconv.Quote(name))
	}
	if names != nil {
		if why := names(typ, name); why != "" {
			return refuse(field, "%s is no %s's name: %s", strconv.Quote(name), strings.ToLower(typ), why)
		}
	}
	return nil
}

// noNulls refuses each of keys that m holds as null (YAML's "on:" with
// nothing after it): a key that is present must hold a value. Read as
// absent, a null on would match any resource. prefix starts each field.
func noNulls(m map[string]any, prefix string, keys []string) *Refusal {
	for _, k := range keys {
		if v, present := m[k]; present && v == nil {
			return refuse(prefix+k, "is present with no value: leave the field out, or give it one")
		}
	}
	return nil
}

func budgetOf(v any) (*Budget, *Refusal) {
	if v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("budget", "must be an object with limit_usd and per")
	}
	for _, k := range sortedKeys(m) {
		if !contains([]string{"limit_usd", "per"}, k) {
			return nil, refuse("budget."+k, "is not a field of a budget (limit_usd, per)")
		}
	}
	b := &Budget{}
	switch n := m["limit_usd"].(type) {
	case int:
		b.LimitUSD = float64(n)
	case float64:
		b.LimitUSD = n
	default:
		return nil, refuse("budget.limit_usd", "is required: a number of US dollars, more than 0")
	}
	b.Per, _ = m["per"].(string)
	return b, b.check()
}

func (b Budget) check() *Refusal {
	if !(b.LimitUSD > 0) || math.IsInf(b.LimitUSD, 0) {
		return refuse("budget.limit_usd", "must be a number of US dollars, more than 0")
	}
	if b.Per != PerTree && b.Per != PerMonth {
		return refuse("budget.per", "must be tree or month")
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}
