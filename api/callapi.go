package api

// call_api: the one generic tool (0.6.12, plans/DESIGN_agents_use_tools.md).
// An agent reaches AgentBus only through the tool server: the apps
// (ask_agent, review_turn, run_command, update_files) and this tool, which
// makes one call on this control's API that the call itself names. It takes
// no host, so it reaches only this control.
//
// Its rights are the caller's token's, exactly: the call goes through
// ServeHTTP with the caller's own Authorization header, as any tool call does
// (callTool), so the token check, the route's own door (allow) and [limits]
// decide it. Nothing here grants anything.
//
// The gate is one rule from the method, not from the route: a GET reads, so
// it runs; any other method acts, so it is decided like any tool, by allow,
// ask or forbid. A person's rule names the tool (call_api) or the tool and a
// method (call_api:POST), with or without tool: in front. A rule naming the
// method wins over one naming the tool alone; a GET no rule names runs; any
// other call falls to the catch-alls (tool:*) and then to Ask, as any tool.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/toolreg"
)

// CallAPITool is the generic tool's name.
const CallAPITool = "call_api"

// maxCallReply bounds the text of one call_api reply. A longer one is cut,
// with a note that says so and where the next part starts (callReplyCut).
const maxCallReply = 64 << 10

// callFrom is call_api's optional input that names the byte of the reply to
// start at, so a reply over maxCallReply is read in parts: one diff of a
// single large file pages no further (review P2, 2026-12-04).
const callFrom = "from"

// callGuide is the one path outside /api/v0/ call_api reads: the short guide
// to every route, written for coding agents (guide.go).
const callGuide = "/docs/llms.txt"

// callAPITool is call_api as a stored tool: a call run, whose method, path
// and body are its inputs.
func callAPITool() toolreg.Tool {
	return toolreg.Tool{
		Name: CallAPITool,
		Description: "Call the AgentBus API of this service, with your turn's own rights. " +
			"Read your session's turns (GET /api/v0/turns), a turn (GET /api/v0/turns/{id}), its diff (GET /api/v0/turns/{id}/diff) or its changes file by file (GET /api/v0/turns/{id}/changes), search your session (GET /api/v0/sessions/{id}/search?q=...), list the saved agents (GET /api/v0/agents), stop a turn (POST /api/v0/turns/{id}/stop), and the rest of the routes your turn may call. " +
			"GET /docs/llms.txt is a short guide to every route; GET /api/v0/openapi.json has every parameter. " +
			"A GET runs at once. Any other method acts, so the person's rules may hold it for them or refuse it. " +
			"A call your turn may not make is refused, as it would be over HTTP: the reply is an error that starts with the status, such as HTTP 403 Forbidden, then the route's JSON error, which says why. A Settings rule that refuses the call answers an error that starts Refused by the AgentBus gateway. The reply of a call that ran is the route's own JSON, cut at 64 KiB with a note that, for a GET, names the from to read the next part at; a list pages with ?limit= and ?before=.",
		Inputs: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"method": map[string]any{"type": "string", "enum": []any{"GET", "POST", "PUT", "PATCH", "DELETE"},
					"description": "The HTTP method."},
				"path": map[string]any{"type": "string",
					"description": "The path, starting /api/v0/, with any query string, such as /api/v0/turns?limit=20. One path outside /api/v0/ is taken too: /docs/llms.txt, the guide, with GET. No host: the call goes to this service."},
				"body": map[string]any{"type": "object",
					"description": "Optional. The JSON body of a POST, PUT or PATCH, as an object."},
				callFrom: map[string]any{"type": "integer", "minimum": 0,
					"description": "Optional, for a GET only. The byte of the reply to start at, to read the rest of a reply that was cut: the cut note names it. 0 by default."},
			},
			"required":             []any{"method", "path"},
			"additionalProperties": false,
		},
		Where: toolreg.WhereControl,
		Run:   toolreg.Run{Kind: toolreg.RunCall},
	}
}

// callRequest is the request a call tool's arguments name: the method, the
// path with its query, and the body, or why not, in fixed words that never
// quote a value.
func callRequest(args map[string]any) (method, target string, body []byte, from int, why string) {
	method, _ = args["method"].(string)
	target, _ = args["path"].(string)
	switch {
	case !slices.Contains(callMethods, method):
		return "", "", nil, 0, "method must be GET, POST, PUT, PATCH or DELETE"
	case !strings.HasPrefix(target, "/api/v0/") && target != callGuide:
		return "", "", nil, 0, "path must start /api/v0/ (or be /docs/llms.txt), with no host: the call goes to this service"
	case strings.ContainsAny(target, " \t\r\n#"):
		return "", "", nil, 0, "path must be one URL path with an optional query string"
	}
	for k := range args {
		if !slices.Contains(toolreg.CallInputs, k) && k != callFrom {
			return "", "", nil, 0, "this tool takes method, path, body and from only"
		}
	}
	if b, ok := args["body"]; ok && b != nil {
		if method == http.MethodGet || method == http.MethodDelete {
			return "", "", nil, 0, "a GET or a DELETE takes no body"
		}
		if _, ok := b.(map[string]any); !ok {
			return "", "", nil, 0, "body must be a JSON object"
		}
		body, _ = json.Marshal(b)
	}
	if f, ok := args[callFrom]; ok && f != nil {
		n, ok := f.(float64)
		if !ok || n < 0 || n != float64(int(n)) {
			return "", "", nil, 0, "from must be a whole number of bytes, 0 or more"
		}
		from = int(n)
		// Only a read is called again for its next part: a write called
		// again would act again (review, 2026-12-05).
		if from > 0 && method != http.MethodGet {
			return "", "", nil, 0, "from is for a GET only: a write is never called again to read more of its reply"
		}
	}
	return method, target, body, from, ""
}

// cleanPath is p with every . and .. part and doubled / taken out, as a
// server would read it, so a path that differs from its clean form is
// refused rather than read two ways.
func cleanPath(p string) string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, s)
		}
	}
	c := "/" + strings.Join(out, "/")
	if strings.HasSuffix(p, "/") && c != "/" {
		c += "/"
	}
	return c
}

// callMethods are the methods call_api takes.
var callMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// mcpPath is the tool server's own path (routes.go).
const mcpPath = "/api/v0/mcp"

// callRoute is the route a call names, as the router would pick it (route):
// a token's route with this method that matches the path, or nil when none
// does, and the router answers the call itself (404 or 405). It reads the
// route index (routeIndex), not the table, which refers to this file's tool.
func (a *API) callRoute(method, path string) *route {
	for _, rt := range a.routes {
		if rt.public || rt.self || rt.method != method {
			continue
		}
		if _, _, ok := rt.match(path); ok {
			return rt
		}
	}
	return nil
}

// streams says a route answers with a stream, which a tool call cannot hold
// open: its reply would never end.
func streams(rt *route) bool {
	return slices.ContainsFunc(rt.replies, func(r reply) bool { return r.stream })
}

// runCall runs one call tool's call: built from its arguments, decided by the
// gate (gateCall), then sent through ServeHTTP with the caller's own token.
func (a *API) runCall(r *http.Request, st servedTool, args map[string]any) toolResult {
	method, target, body, from, why := callRequest(args)
	if why != "" {
		return toolFail(why)
	}
	var rd io.Reader = http.NoBody
	if body != nil {
		rd = bytes.NewReader(body)
	}
	inner, err := http.NewRequestWithContext(r.Context(), method, target, rd)
	if err != nil {
		return toolFail("path must be one URL path with an optional query string")
	}
	// The path as the router reads it, decoded: it must be its own clean
	// form, so no %2e%2e or doubled / reads as another route.
	if p := inner.URL.Path; p != cleanPath(p) || inner.URL.Host != "" {
		return toolFail("path must be a clean path, with no . or .. parts and no doubled /")
	}
	if inner.URL.Path == mcpPath {
		return toolFail("path is the tool server itself: call its tools directly")
	}
	inner.Host, inner.RemoteAddr = r.Host, r.RemoteAddr
	inner.Header.Set("Authorization", r.Header.Get("Authorization"))
	if ua := r.Header.Get("User-Agent"); ua != "" {
		inner.Header.Set("User-Agent", ua)
	}
	if body != nil {
		inner.Header.Set("Content-Type", "application/json")
	}
	rt := a.callRoute(method, inner.URL.Path)
	if rt != nil && streams(rt) {
		return toolFail("this route is a stream, which a tool call cannot follow: read the record with GET /api/v0/sessions/{id}/events instead")
	}
	if ok, result := a.gateCall(r, inner, st, rt, method, args); !ok {
		return result
	}
	// A page of a workspace's changes is recorded here, not by its route,
	// so the record says which part of the reply the turn got.
	slot := &pageReadSlot{}
	inner = inner.WithContext(context.WithValue(inner.Context(), pageReadKey{}, slot))
	rec := &toolRecorder{header: http.Header{}}
	http.Handler(a).ServeHTTP(rec, inner)
	ran := rec.code != http.StatusUnauthorized
	whole := strings.TrimSpace(rec.body.String())
	if slot.read != nil && rec.code == http.StatusOK {
		if err := a.recordPageReads(r, pageReadOf(*slot.read, whole, from)); err != nil {
			// The route ran, so its tool.served is recorded whatever became
			// of the caller's key since (toolServed).
			res := toolFail("the page could not be recorded, so it is not handed on: read it again")
			res.ran = ran
			return res
		}
	}
	text := callReplyCut(whole, from, method == http.MethodGet)
	if rec.code >= 400 {
		res := toolFail(toolStatus(rec.code) + ": " + text)
		res.status = rec.code
		res.ran = ran
		return res
	}
	if text == "" {
		text = toolStatus(rec.code)
	}
	return toolResult{Content: []textContent{{"text", text}}, status: rec.code, ran: ran}
}

// gateCall decides one call tool's call, in the gate's own order (toolgate.go):
// authorize by the route's own door, then decide by the method, then hold if
// Ask. A call that is not an agent's own (no turn token) is not gated: the
// route decides it. rt nil: no route answers the path, and the router says so.
func (a *API) gateCall(r, inner *http.Request, st servedTool, rt *route, method string, args map[string]any) (bool, toolResult) {
	c := callerOf(r)
	if !c.limits.gated() {
		return true, toolResult{}
	}
	g := &c.Grant
	if rt != nil {
		if res, ok := a.authorizeToolCall(inner, rt, *g); !ok {
			return false, res
		}
	}
	rules := c.toolRules()
	dec, rule, name := decideCall(rules, st.def.Name, method)
	switch dec {
	case gateway.Refuse:
		if res, ok := a.recordToolRefused(r, g, name, args, rule); !ok {
			return false, res
		}
		return false, toolFail(refusedToolText(rule))
	case gateway.Ask:
		return a.holdToolCall(r, g, name, args)
	}
	return true, toolResult{}
}

// decideCall decides a call tool's call by the method (the package's doc):
// an entry naming tool and method first, then one naming the tool, then a
// GET runs, then the catch-alls and Ask, as for any tool. name is what the
// call is recorded and held as: the tool and its method, such as
// call_api:POST, so "always allow" on its card allows that method only.
func decideCall(rules gateway.Rules, tool, method string) (gateway.Decision, string, string) {
	named := tool + ":" + method
	own := gateway.Rules{Allow: withoutCatchAll(rules.Allow), Ask: withoutCatchAll(rules.Ask), Forbid: withoutCatchAll(rules.Forbid)}
	// Forbid wins over every allow at every level: a forbid naming the tool
	// or the tool and method refuses the call before any allow is read
	// (review P2, 2026-12-06: an allow on tool:call_api:POST ran a POST that
	// a forbid on tool:call_api refused).
	for _, n := range []string{named, tool} {
		if d, rule := gateway.DecideTool(gateway.Rules{Forbid: own.Forbid}, n); d == gateway.Refuse {
			return d, rule, named
		}
	}
	for _, n := range []string{named, tool} {
		// With the catch-alls taken out, DecideTool's Ask with no rule is
		// "no entry names it".
		if d, rule := gateway.DecideTool(own, n); d != gateway.Ask || rule != "" {
			return d, rule, named
		}
	}
	if method == http.MethodGet {
		return gateway.Allow, "", named
	}
	d, rule := gateway.DecideTool(rules, named)
	return d, rule, named
}

// withoutCatchAll is list without tool:*.
func withoutCatchAll(list []string) []string {
	out := make([]string, 0, len(list))
	for _, r := range list {
		if strings.TrimSpace(r) != "tool:*" {
			out = append(out, r)
		}
	}
	return out
}

// callReplyCut is the part of text that starts at byte from, cut to
// maxCallReply. Both ends fall on a rune boundary. A part that is not the
// whole reply ends with a note: the reply's size, the bytes shown, and, for a
// read (again), the from that reads the next part.
func callReplyCut(text string, from int, again bool) string {
	if from == 0 && len(text) <= maxCallReply {
		return text
	}
	if from >= len(text) {
		return "[the reply is " + strconv.Itoa(len(text)) + " bytes: from " + strconv.Itoa(from) + " is past its end]"
	}
	from, end := callReplyPart(text, from)
	note := "\n[part: the reply is " + strconv.Itoa(len(text)) + " bytes and this is bytes " + strconv.Itoa(from) + " to " + strconv.Itoa(end) + "."
	if end < len(text) && !again {
		note += " This was a write: it is not called again for the rest. Read what it changed with a GET."
	} else if end < len(text) {
		note += " Call again with from " + strconv.Itoa(end) + " for the next part, or read less: page a list with ?limit= and ?before=, or read a turn's files one by one at GET /api/v0/turns/{id}/changes."
	}
	return text[from:end] + note + "]"
}

// callReplyPart is the part of text that a call with from gets: bytes from
// start up to end, at most maxCallReply, both on a rune boundary. The whole
// text when it fits from 0; empty (end == start) when from is past its end.
func callReplyPart(text string, from int) (start, end int) {
	if from >= len(text) {
		return len(text), len(text)
	}
	from = max(from, 0)
	for from > 0 && !utf8.RuneStart(text[from]) {
		from--
	}
	end = min(len(text), from+maxCallReply)
	for end < len(text) && end > from && !utf8.RuneStart(text[end]) {
		end--
	}
	return from, end
}

// pageReadOf is the changes.read of a page a call_api call got
// (writePreviewPage left it in the call's slot): with the part of the reply
// text it got, when that is not the whole reply.
func pageReadOf(read event.Event, text string, from int) event.Event {
	pr := *read.PageRead
	if start, end := callReplyPart(text, from); start > 0 || end < len(text) {
		pr.Bytes, pr.ByteFrom, pr.ByteTo = len(text), start, end
	}
	read.PageRead = &pr
	return read
}
