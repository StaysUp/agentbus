package gitmirror

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/go-git/go-git/v6/plumbing/protocol/packp"
)

const pushedRef = "refs/heads/agent/x"

// sideband wraps a report in side-band 1, split across two packets, with
// progress on band 2 between, and the stream's flush.
func sideband(rep string) string {
	cut := len(rep) / 2
	return pl("\x01"+rep[:cut]) + pl("\x02progress\n") + pl("\x01"+rep[cut:]) + "0000"
}

// classify is what a sent push with this answer, read to a clean end, and
// go-git error ends as.
func classify(raw string, kind errKind) (string, string) { return classifyEnded(raw, nil, kind) }

func classifyEnded(raw string, end error, kind errKind) (string, string) {
	r, valid := decodeReport([]byte(raw), end)
	return outcome(r, valid, pushedRef, kind)
}

// The answers the review rounds named (8 to 11), and the malformed ones,
// with their outcome, plain and inside side-band 1. Round 11 recorded
// "unpack " with no reason as rejected, and an unpack failure followed by
// "ng <ref> unpacker error", what git's receive-pack sends, as unknown.
func TestOutcome(t *testing.T) {
	u, fail, f := pl("unpack ok\n"), pl("unpack index-pack abnormal exit\n"), "0000"
	ok, ng := pl("ok "+pushedRef+"\n"), pl("ng "+pushedRef+" refused\n")
	for _, c := range []struct {
		name, reply string
		kind        errKind
		push, why   string
	}{
		// The fourteen rows of the round-11 classification.
		{"ok", u + ok + f, errNone, PushAccepted, ""},
		{"ng refused", u + ng + f, errCommand, PushRejected, whyRejected},
		{"ng ok", u + pl("ng "+pushedRef+" ok\n") + f, errNone, PushUnknown, whyUnknown},
		{"ok then ng refused", u + ok + ng + f, errCommand, PushUnknown, whyContradicts},
		{"ng refused then ok", u + ng + ok + f, errCommand, PushUnknown, whyContradicts},
		{"ok then ng ok", u + ok + pl("ng "+pushedRef+" ok\n") + f, errNone, PushUnknown, whyUnknown},
		{"ok twice", u + ok + ok + f, errNone, PushUnknown, whyContradicts},
		{"ok and another ref", u + ok + pl("ok refs/heads/agent/y\n") + f, errNone, PushUnknown, whyContradicts},
		{"ok and an ng of another", u + ok + pl("ng refs/heads/agent/y refused\n") + f, errCommand, PushUnknown, whyContradicts},
		{"another ref alone", u + pl("ok refs/heads/agent/y\n") + f, errNone, PushUnknown, whyContradicts},
		{"unpack failed, no status line", fail + f, errUnpack, PushRejected, whyRejected},
		{"unpack failed, then ng unpacker error", fail + pl("ng "+pushedRef+" unpacker error\n") + f, errUnpack, PushRejected, whyRejected},
		{"unpack failed, then ok", fail + ok + f, errUnpack, PushUnknown, whyContradicts},
		{"no unpack line", ok + f, errNone, PushUnknown, whyUnknown},
		// go-git disagreeing: its error must be the matching kind.
		{"ok, with a command error", u + ok + f, errCommand, PushUnknown, whyContradicts},
		{"ng refused, with no error", u + ng + f, errNone, PushUnknown, whyContradicts},
		{"ng refused, with another error", u + ng + f, errOther, PushUnknown, whyContradicts},
		{"unpack failed, with a command error", fail + f, errCommand, PushUnknown, whyContradicts},
		{"unpack failed, with another error", fail + f, errOther, PushUnknown, whyContradicts},
		{"unpack failed, then an ng of another", fail + pl("ng refs/heads/agent/y unpacker error\n") + f, errUnpack, PushUnknown, whyContradicts},
		{"unpack ok, no status line", u + f, errNone, PushUnknown, whyContradicts},
		// Malformed: unknown, nothing more read.
		{"bare unpack", pl("unpack\n") + f, errUnpack, PushUnknown, whyUnknown},
		{"unpack with no reason", pl("unpack \n") + f, errUnpack, PushUnknown, whyUnknown},
		{"unknown status word", u + pl("maybe "+pushedRef+"\n") + f, errOther, PushUnknown, whyUnknown},
		{"ng with no reason", u + pl("ng "+pushedRef+"\n") + f, errOther, PushUnknown, whyUnknown},
		{"ok with a reason", u + pl("ok "+pushedRef+" fine\n") + f, errOther, PushUnknown, whyUnknown},
		{"not a ref name", u + pl("ok refs/heads/a..b\n") + f, errNone, PushUnknown, whyUnknown},
		{"a ref not under refs/", u + pl("ok a/b\n") + f, errNone, PushUnknown, whyUnknown},
		{"an ng of a ref not under refs/", u + pl("ng a/b refused\n") + f, errCommand, PushUnknown, whyUnknown},
		{"HEAD", u + pl("ok HEAD\n") + f, errNone, PushUnknown, whyContradicts},
		{"missing flush", u + ok, errOther, PushUnknown, whyUnknown},
		{"after the flush", u + ok + f + ok + f, errNone, PushUnknown, whyUnknown},
		{"an ERR line", pl("ERR " + pushedRef + "\n"), errOther, PushUnknown, whyUnknown},
		{"nothing", "", errOther, PushUnknown, whyUnknown},
		{"not git", "<html>ok " + pushedRef + "</html>", errOther, PushUnknown, whyUnknown},
	} {
		if push, why := classify(c.reply, c.kind); push != c.push || why != c.why {
			t.Errorf("%s: %s %q, want %s %q", c.name, push, why, c.push, c.why)
		}
		if c.reply == "" || c.reply[0] == '<' {
			continue
		}
		if push, why := classify(sideband(c.reply), c.kind); push != c.push || why != c.why {
			t.Errorf("%s, side-band: %s %q, want %s %q", c.name, push, why, c.push, c.why)
		}
	}
	// Side-band itself, strictly: a fatal error on band 3, no closing
	// flush, bytes after it.
	rep := u + ok + f
	for name, raw := range map[string]string{
		"band 3":         pl("\x01"+rep) + pl("\x03fatal\n") + "0000",
		"channel 0":      pl("\x01"+rep) + pl("\x00data\n") + "0000",
		"channel 0 only": pl("\x00"+rep) + "0000",
		"channel 4":      pl("\x01"+rep) + pl("\x04data\n") + "0000",
		"channel 0x1f":   pl("\x1f"+rep) + "0000",
		"no outer flush": pl("\x01" + rep),
		"after flush":    pl("\x01"+rep) + "0000" + pl("\x01"+rep),
	} {
		if push, _ := classify(raw, errNone); push != PushUnknown {
			t.Errorf("side-band %s: %s", name, push)
		}
	}
	// A refusal go-git decoded, its reply's read failing after: incomplete,
	// so unknown, whatever go-git returned (review 12, P2 1).
	for name, end := range map[string]error{"read error": io.ErrUnexpectedEOF, "never ended": errNotEnded} {
		for _, raw := range []string{u + ng + f, sideband(u + ng + f), fail + f} {
			kind := errCommand
			if raw == fail+f {
				kind = errUnpack
			}
			if push, why := classifyEnded(raw, end, kind); push != PushUnknown || why != whyUnknown {
				t.Errorf("%s: %s %q", name, push, why)
			}
		}
	}
}

// Every report of a family, built from {no unpack line, unpack ok, unpack
// failed, malformed unpack} x {0, 1, 2 status lines, each ok, ng or the
// malformed "ng <ref> ok", for the pushedRef ref or another} x {no error, an
// unpack error, a command error, another error}, plain and in side-band:
// rejected comes out only when the report proves no ref moved, accepted
// only when the accept rule holds, and anything malformed is unknown.
func TestOutcomeNeverClaimsMoreThanTheReport(t *testing.T) {
	type st struct {
		word string // "ok", "ng", "ngok"
		mine bool
		bad  bool // a ref not under refs/: a/b
	}
	unpacks := []struct {
		name, line string
		ok, valid  bool
		present    bool
	}{
		{"none", "", false, false, false},
		{"ok", pl("unpack ok\n"), true, true, true},
		{"failed", pl("unpack index-pack abnormal exit\n"), false, true, true},
		{"bare", pl("unpack\n"), false, false, true},
		{"empty", pl("unpack \n"), false, false, true},
	}
	var statuses []st
	for _, w := range []string{"ok", "ng", "ngok"} {
		for _, mine := range []bool{true, false} {
			statuses = append(statuses, st{w, mine, false})
		}
		statuses = append(statuses, st{w, false, true})
	}
	var sets [][]st
	sets = append(sets, nil)
	for _, a := range statuses {
		sets = append(sets, []st{a})
		for _, b := range statuses {
			sets = append(sets, []st{a, b})
		}
	}
	errs := []error{nil, packp.UnpackStatusErr{Status: "x"}, fmt.Errorf("push: %w", packp.CommandStatusErr{Status: "x"}), errors.New("other")}
	n := 0
	for _, up := range unpacks {
		for _, set := range sets {
			for _, err := range errs {
				raw := up.line
				valid := up.valid
				for _, s := range set {
					ref := pushedRef
					switch {
					case s.bad:
						ref = "a/b"
						valid = false
					case !s.mine:
						ref = "refs/heads/agent/y"
					}
					switch s.word {
					case "ok":
						raw += pl("ok " + ref + "\n")
					case "ng":
						raw += pl("ng " + ref + " refused\n")
					default:
						raw += pl("ng " + ref + " ok\n")
						valid = false
					}
				}
				raw += "0000"
				kind := kindOf(err)
				allNgMine := true
				for _, s := range set {
					if s.word != "ng" || !s.mine {
						allNgMine = false
					}
				}
				one := len(set) == 1 && set[0].mine
				proves := valid && ((!up.ok && allNgMine && kind == errUnpack) ||
					(up.ok && one && set[0].word == "ng" && kind == errCommand))
				accepts := valid && up.ok && one && set[0].word == "ok" && kind == errNone
				type form struct {
					raw   string
					end   error
					valid bool
				}
				forms := []form{
					{raw, nil, valid},
					{sideband(raw), nil, valid},
					{pl("\x00x") + sideband(raw), nil, false},
					{sideband(raw)[:len(sideband(raw))-4] + pl("\x04x") + "0000", nil, false},
					{raw, io.ErrUnexpectedEOF, false},
					{sideband(raw), errNotEnded, false},
				}
				for _, fm := range forms {
					n++
					push, _ := classifyEnded(fm.raw, fm.end, kind)
					valid := fm.valid
					proves := proves && valid
					accepts := accepts && valid
					switch {
					case push == PushRejected && !proves:
						t.Errorf("rejected, unproven: unpack %s, %v, %v", up.name, set, err)
					case push == PushAccepted && !accepts:
						t.Errorf("accepted, rule unmet: unpack %s, %v, %v", up.name, set, err)
					case !valid && push != PushUnknown:
						t.Errorf("malformed, not unknown: unpack %s, %v, %v", up.name, set, err)
					case proves && push != PushRejected, accepts && push != PushAccepted:
						t.Errorf("proven, but %s: unpack %s, %v, %v", push, up.name, set, err)
					}
				}
			}
		}
	}
	if n < 1000 {
		t.Fatalf("only %d reports", n)
	}
}
