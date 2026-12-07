package gateway

import (
	"path"
	"slices"
	"strings"
)

// B6: the gate's second checkpoint. The command gate (command.go) decides a
// shell command the model wrote; DecideTool decides a tool call the agent made
// to the AgentBus tool server (api/mcp.go). Both are the ONE decision — his
// call, 2026-11-18: one rules list and one decision function, no second copy,
// so a rule gives the same answer at both checkpoints.
//
// A tool name is one word, so DecideTool matches it through the SAME matchAny
// the command gate uses (decideWords): a forbid, ask or allow entry of
// permissions.toml decides a tool call and a shell command alike. His decision,
// 2026-11-18 (DESIGN_0_6_tools.md #9): a tool is decided by NAME alone, against
// the same rules; nothing about the tool is trusted, so there is no effect and
// no per-tool default. A tool on no list is held for a person (Ask). The apps
// that do something, such as ask_agent, carry no rule and so are asked by
// default; reading the record is the API's own routes, not tools (B12).

func matchExactTool(rule, target, bare string) bool {
	f := strings.Fields(rule)
	if len(f) != 1 {
		return false
	}
	r := f[0]
	if target == "tool:*" {
		return r == "tool:*"
	}
	if r == target || r == bare {
		return true
	}
	ruleBase := path.Base(strings.TrimPrefix(r, "tool:"))
	return ruleBase == bare
}

// DecideTool decides one tool call by the person's rules and the tool's name.
// A forbid entry naming the tool refuses it. Then the more exact entry wins:
// an ask or allow entry written tool:<name> (ask first), then one written as
// a bare name or a path, which also names a shell command (ask first); then
// the tool:* catch-alls, in the same precedence (forbid over ask over allow).
// So an "always" on a tool adds tool:<name> to allow and lets the tool run
// while a bare entry in ask still holds the shell command of that name. With
// no rule the call is held for a person (Ask), never allowed silently. rule is
// the ask or forbid entry that drove an Ask or a Refuse, "" when none matched.
func DecideTool(r Rules, name string) (Decision, string) {
	bare := strings.TrimPrefix(name, "tool:")
	target := "tool:" + bare
	for _, rule := range r.Forbid {
		if matchExactTool(rule, target, bare) {
			return Refuse, rule
		}
	}
	for _, exact := range []bool{true, false} {
		for _, rule := range r.Ask {
			if toolPrefixed(rule) == exact && matchExactTool(rule, target, bare) {
				return Ask, rule
			}
		}
		for _, rule := range r.Allow {
			if toolPrefixed(rule) == exact && matchExactTool(rule, target, bare) {
				return Allow, ""
			}
		}
	}
	if target != "tool:*" {
		if slices.Contains(r.Forbid, "tool:*") {
			return Refuse, "tool:*"
		}
		if slices.Contains(r.Ask, "tool:*") {
			return Ask, "tool:*"
		}
		if slices.Contains(r.Allow, "tool:*") {
			return Allow, ""
		}
	}
	return Ask, ""
}

// toolPrefixed says whether rule is written tool:<name>, naming a tool only.
func toolPrefixed(rule string) bool {
	return strings.HasPrefix(strings.TrimSpace(rule), "tool:")
}

// WildcardRule says whether rule is a catch-all: "*" for commands, "tool:*"
// for tools. An "always" never adds one to allow or takes one out of ask: a
// person approved one call, not everything the wildcard covers.
func WildcardRule(rule string) bool {
	r := strings.TrimSpace(rule)
	return r == "*" || r == "tool:*"
}

// ToolRule is the allow entry an "always" on a tool call adds: the tool's name
// with the tool: prefix, so it allows that tool and never a shell command of
// the same name.
func ToolRule(name string) string {
	return "tool:" + strings.TrimPrefix(name, "tool:")
}

// MatchingRules are the entries of list written tool:<...> that name the
// tool, by the SAME matcher the gate decides with (matchExactTool). An
// "always" on the tool takes all of them out of ask, so several equivalent
// entries are cleared, not just the first. A bare name or a path is never one
// of them: it names a shell command too, which the person did not approve. A
// wildcard is never one of them. The order is list's.
func MatchingRules(list []string, name string) []string {
	var out []string
	bare := strings.TrimPrefix(name, "tool:")
	target := "tool:" + bare
	for _, r := range list {
		if toolPrefixed(r) && !WildcardRule(r) && matchExactTool(r, target, bare) {
			out = append(out, r)
		}
	}
	return out
}
