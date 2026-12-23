package gitmirror

// The remote's answer to a push: decoded once, strictly, then classified
// by one pure function (outcome). Four review rounds in a row (8 to 11)
// found a report misread by case-by-case reading, so the report is now
// read as git's protocol defines it, and anything else is unknown.

import (
	"bytes"
	"errors"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/pktline"
	"github.com/go-git/go-git/v6/plumbing/protocol/packp"
)

// report is a report-status, decoded.
type report struct {
	unpackOK bool
	statuses []refStatus
}

type refStatus struct {
	ok  bool
	ref string
}

// decodeReport decodes the remote's answer to a push as a report-status,
// strictly, as gitprotocol-pack defines it (git 2.47, "Report Status"):
//
//	report-status  = unpack-status *(command-status) flush-pkt
//	unpack-status  = PKT-LINE("unpack" SP unpack-result)
//	unpack-result  = "ok" / error-msg
//	command-status = PKT-LINE("ok" SP refname) / PKT-LINE("ng" SP refname SP error-msg)
//	error-msg      = 1*(OCTET) ; where not "ok"
//
// inside side-band 1 when the reply is multiplexed: an explicit switch
// over the channel, as git allows only 1 to 3: 1 is data, 2 is progress
// (dropped), 3 is a fatal error (malformed), any other is malformed. A
// ref is HEAD or starts with refs/, and passes git's format check.
//
// end is how the reply's read ended: nil for a clean EOF. Any other (a
// read error, a read that never ended) makes the reply incomplete, and
// an incomplete reply is malformed: go-git may have decoded a refusal
// from its first bytes and returned that, though the rest never came. The documented
// grammar asks for one or more command lines; zero are taken, since a
// receive-pack whose unpack failed may try no command and say so with
// the unpack line alone (go-git's own server does). go-git's decoder
// (packp.ReportStatus) is not used for this: it takes "unpack " with no
// reason, and reads "ng <ref> ok" as taken. ok false: the answer is not a
// report-status, and nothing more is read of it.
func decodeReport(raw []byte, end error) (report, bool) {
	if end != nil {
		return report{}, false
	}
	lines, rest, ok := pkts(raw)
	if !ok {
		return report{}, false
	}
	if len(lines) > 0 && lines[0] != nil && len(lines[0]) > 0 && lines[0][0] < ' ' {
		// Side-band: every data packet carries a band; the stream ends with
		// a flush.
		var inner []byte
		ended := false
		for _, l := range lines {
			if ended {
				return report{}, false
			}
			if l == nil {
				ended = true
				continue
			}
			if len(l) == 0 {
				return report{}, false
			}
			switch l[0] {
			case 1:
				inner = append(inner, l[1:]...)
			case 2:
				// progress: dropped
			default: // 3, a fatal error, and any channel git does not have
				return report{}, false
			}
		}
		if !ended || len(rest) > 0 {
			return report{}, false
		}
		lines, rest, ok = pkts(inner)
		if !ok {
			return report{}, false
		}
	}
	// One report: lines up to and with its flush, and nothing after.
	if len(rest) > 0 || len(lines) < 2 || lines[len(lines)-1] != nil {
		return report{}, false
	}
	body := lines[:len(lines)-1]
	var r report
	unpack, ok := line(body[0], "unpack ")
	if !ok || unpack == "" {
		return report{}, false
	}
	r.unpackOK = unpack == "ok"
	for _, l := range body[1:] {
		if l == nil {
			return report{}, false
		}
		if ref, ok := line(l, "ok "); ok {
			if !refOK(ref) {
				return report{}, false
			}
			r.statuses = append(r.statuses, refStatus{ok: true, ref: ref})
			continue
		}
		s, ok := line(l, "ng ")
		if !ok {
			return report{}, false
		}
		ref, msg, found := bytes.Cut([]byte(s), []byte(" "))
		if !found || len(msg) == 0 || string(msg) == "ok" || !refOK(string(ref)) {
			return report{}, false
		}
		r.statuses = append(r.statuses, refStatus{ref: string(ref)})
	}
	return r, true
}

// pkts splits b into pkt-lines by go-git's reader: a data line's payload,
// nil for a flush; rest is what follows a line it cannot read. ok false:
// a delim or response-end packet, which a report never holds.
func pkts(b []byte) (lines [][]byte, rest []byte, ok bool) {
	r := bytes.NewReader(b)
	for r.Len() > 0 {
		at := r.Len()
		l, p, err := pktline.ReadLine(r)
		switch {
		case err != nil:
			return lines, b[len(b)-at:], true
		case l == pktline.Flush:
			lines = append(lines, nil)
		case l < pktline.LenSize:
			return nil, nil, false
		default:
			if p == nil {
				p = []byte{}
			}
			lines = append(lines, p)
		}
	}
	return lines, nil, true
}

// line is l's text after prefix, its LF taken off; ok false when l does
// not start with prefix.
func line(l []byte, prefix string) (string, bool) {
	s := string(bytes.TrimSuffix(l, []byte("\n")))
	if len(s) < len(prefix) || s[:len(prefix)] != prefix {
		return "", false
	}
	return s[len(prefix):], true
}

// refOK says ref is a ref name as the protocol has it: HEAD, or a name
// under refs/ that passes git's format check.
func refOK(ref string) bool {
	if ref == "HEAD" {
		return true
	}
	return strings.HasPrefix(ref, "refs/") && plumbing.ReferenceName(ref).Validate() == nil
}

// errKind is which of go-git's report errors a push returned.
type errKind int

const (
	errNone    errKind = iota // nil: go-git read the report as taken
	errUnpack                 // packp.UnpackStatusErr
	errCommand                // packp.CommandStatusErr
	errOther                  // any other: not a report go-git read
)

func kindOf(err error) errKind {
	var unpack packp.UnpackStatusErr
	var cmd packp.CommandStatusErr
	switch {
	case err == nil:
		return errNone
	case errors.As(err, &unpack):
		return errUnpack
	case errors.As(err, &cmd):
		return errCommand
	}
	return errOther
}

// outcome is how a sent push ended, from its report, decoded (valid false:
// not a report-status), and go-git's error: what it is, and why, in fixed
// words. Agreement with go-git is its error being the matching kind,
// never any error.
//   - Accepted: unpack ok, exactly one status line, "ok", for ref, and no
//     go-git error.
//   - Rejected, only where the report proves no ref moved: unpack failed,
//     every status line (if any) "ng" for ref, and go-git's error the
//     unpack kind; or unpack ok, exactly one status line, "ng", for ref,
//     and go-git's error the command kind.
//   - Unknown, anything else: a report that is not one (whyUnknown), or
//     one that proves neither (whyContradicts).
func outcome(r report, valid bool, ref string, kind errKind) (push, why string) {
	if !valid {
		return PushUnknown, whyUnknown
	}
	one := len(r.statuses) == 1 && r.statuses[0].ref == ref
	switch {
	case r.unpackOK && one && r.statuses[0].ok && kind == errNone:
		return PushAccepted, ""
	case r.unpackOK && one && !r.statuses[0].ok && kind == errCommand:
		return PushRejected, whyRejected
	case !r.unpackOK && kind == errUnpack && allNg(r.statuses, ref):
		return PushRejected, whyRejected
	}
	return PushUnknown, whyContradicts
}

func allNg(ss []refStatus, ref string) bool {
	for _, s := range ss {
		if s.ok || s.ref != ref {
			return false
		}
	}
	return true
}
