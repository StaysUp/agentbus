package api

// Control's own address, and the two checks that go by it: the Host check,
// against DNS rebinding, and the sign-in's Origin check, against a page on
// another origin. Both are here, so one rule says which names are control's.
//
// Control is told its public address once (agentbus up or server -url), such
// as https://control.example, when people and machines reach it through a
// proxy or a tunnel. Then that one origin is control's too, with its scheme
// and port exactly: the proxy speaks HTTPS to the browser and plain HTTP to
// control on loopback. Nothing is believed from X-Forwarded-* or Forwarded:
// any caller can send those.
//
// How others do it (DESIGN_PRINCIPLES #17): Grafana's root_url, Gitea's
// ROOT_URL and Jupyter's allow_origin with a proxy all have the person name
// the public address once, and check requests and links against that, not
// against what a proxy says; Django's ALLOWED_HOSTS and CSRF_TRUSTED_ORIGINS
// are the same two checks, set apart. We take one setting for both, since
// here the cockpit is always served from control's own address.

import (
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/queue"
)

// URLRule is what is wrong with an address CheckURL refuses, in plain words. It never
// quotes the address: one pasted by mistake may hold a password or a sign-in code.
const URLRule = "must be the address people open, such as https://control.example: http or https, the host name in lower case with no dot at its end, or an IP address in its usual short form, a port only when it is not the scheme's own, nothing after it, not even a /, and at most 200 bytes"

// CheckURL says whether raw is a clean origin for Config.URL: http or https,
// a host a browser sends as it is written (plainHost), a port only when it is
// not the scheme's default, and no user, path, query or fragment. Such an
// origin is exactly what a browser sends in Origin, and its host exactly what
// it sends in Host, so the checks compare it as it is.
func CheckURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Scheme+"://"+u.Host != raw {
		return false
	}
	// A machine joins by this address, and sends it back as it joins.
	if !queue.ServerOK(raw) {
		return false
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") { // an empty port
		return false
	}
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || strconv.FormatUint(n, 10) != port || n == 0 ||
			n == 80 && u.Scheme == "http" || n == 443 && u.Scheme == "https" {
			return false
		}
	}
	return plainHost(u.Hostname())
}

// plainHost says whether a browser sends host as it is written. It rewrites an
// address that is not in its usual form (127.1, 0x7f.0.0.1, 2001:0db8::1), upper
// case and letters beyond ASCII, so those are refused, not rewritten here too. A
// name is letters a to z, digits and - in parts between dots, its last part not
// a number: a browser reads such a name as an IPv4 address.
func plainHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		// Go and browsers write an IPv4 address inside an IPv6 one differently.
		return ip.Zone() == "" && !ip.Is4In6() && ip.String() == host
	}
	parts := strings.Split(host, ".")
	for _, p := range parts {
		if p == "" || strings.Trim(p, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	last := parts[len(parts)-1]
	return strings.Trim(last, "0123456789") != "" && !strings.HasPrefix(last, "0x")
}

// joinCommand is what to run on a machine to join control at address, a CheckURL
// origin. An IPv6 address is in quotes: its brackets are a pattern to zsh.
func joinCommand(address string) string {
	if strings.Contains(address, "[") {
		address = "'" + address + "'"
	}
	return "agentbus join " + address + " -code-stdin"
}

// hostOK says whether a request's Host names this service: one of a.hosts (the
// loopback names and -host names, each with control's port), or the host of
// Config.URL. Upper case of those names is the same name; a trailing dot, or
// another port, is not. While the service listens beyond loopback (AnyHost)
// every Host passes, as before: -url does not change that.
func (a *API) hostOK(host string) bool {
	if a.cfg.AnyHost {
		return true
	}
	if a.own != nil && strings.EqualFold(host, a.own.Host) {
		return true
	}
	return slices.ContainsFunc(a.hosts, func(h string) bool { return strings.EqualFold(h, host) })
}

// hostRefused is the Host check's refusal. It names the setting to change,
// and nothing of this service's own names or port.
const hostRefused = "the Host header does not name this service. Behind a proxy or a tunnel, start control with -url set to the address people open, such as -url https://control.example; for another name of this machine's loopback, add -host"

// ownOrigin says whether r comes from a page on this service's own address,
// or from no page at all (a program sends no Origin). A browser sends Origin
// on every POST, and Sec-Fetch-Site too. This service's own address is
// Config.URL, exactly, scheme and port too; or, for a request that does not
// name that host, the address the request names (Host), as it always was. So
// with -url https://control.example, a page on http://control.example, or on
// control.example with another port, is refused.
func (a *API) ownOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if a.own != nil && strings.EqualFold(origin, a.publicOrigin) {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" {
		return false
	}
	if a.own != nil && strings.EqualFold(r.Host, a.own.Host) {
		return false // the public host takes its own origin only
	}
	return strings.EqualFold(u.Host, r.Host)
}
