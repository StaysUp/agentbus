package run

import (
	"net"
	"net/url"
	"strings"
)

// TurnURL is control's address as a turn gets it (harness.URLEnv): apiURL,
// the address this runner reaches control at, as scheme://host[:port] and
// any path, with no user, query or fragment and no slash at its end. The
// turn's key goes with every call a turn makes to it, so it is never plain
// http to a host off this machine: http stays on loopback only (localhost,
// 127.0.0.0/8, ::1), and any other host gets https, the TLS front a remote
// control sits behind (review P2 8, 2026-12-21). An address that is not
// http or https, or names no host, gives "": the turn gets no address
// rather than a wrong one.
func TurnURL(apiURL string) string {
	u, err := url.Parse(strings.TrimSpace(apiURL))
	if err != nil || u.Host == "" || u.Opaque != "" {
		return ""
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopbackHost(u.Hostname()) {
			u.Scheme = "https"
		}
	default:
		return ""
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return strings.TrimSuffix(u.String(), "/")
}

// loopbackHost says host names this machine: localhost or a loopback
// address.
func loopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
