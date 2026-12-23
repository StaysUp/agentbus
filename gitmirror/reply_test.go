package gitmirror

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

func pl(s string) string { return string(pkt([]byte(s))) }

// readPkts splits a reply into its pkt-lines' payloads, "0000" for a
// flush, and the rest after a raw pack as one "RAW:" entry.
func readPkts(t *testing.T, b []byte) []string {
	t.Helper()
	var out []string
	for len(b) > 0 {
		if bytes.HasPrefix(b, []byte("PACK")) {
			return append(out, "RAW:"+string(b))
		}
		n, err := strconv.ParseUint(string(b[:4]), 16, 16)
		if err != nil {
			t.Fatalf("not a pkt-line: %q", b)
		}
		if n < 4 {
			out = append(out, string(b[:4]))
			b = b[4:]
			continue
		}
		out = append(out, string(b[4:n]))
		b = b[n:]
	}
	return out
}

// Every byte a reply writes, fed to the writer one byte at a time as
// go-git might split it: go-git's own text (an unpack error, an ng
// reason, side-band 2 and 3, an ERR line) never passes, and is written in
// fixed words; refs, negotiation and pack data pass as they are (review
// 5, P2 7). On round 5 there was no such writer.
func TestReplyWritesFixedWords(t *testing.T) {
	const mark = "MARKER /srv/control/x"
	feed := func(r *reply, s string) {
		for i := range len(s) {
			_, _ = r.Write([]byte{s[i]})
		}
	}
	// A fetch: negotiation, the pack on side-band 1, go-git's text on 2
	// and 3, an ERR line.
	var w bytes.Buffer
	r := &reply{w: &w, out: &Outcome{}}
	feed(r, pl("NAK\n")+pl("\x01PACKdata")+pl("\x02counting "+mark)+pl("\x03fatal "+mark)+pl("ERR "+mark)+"0000")
	got := readPkts(t, w.Bytes())
	want := []string{"NAK\n", "\x01PACKdata", "\x03AgentBus: " + whyFailed + "\n", "ERR " + whyFailed + "\n", "0000"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("fetch: %q", got)
	}
	// A v0 fetch's pack with no side-band passes whole.
	w.Reset()
	r = &reply{w: &w, out: &Outcome{}}
	feed(r, pl("NAK\n")+"PACK\x00\x00\x00\x02raw "+mark)
	if got := readPkts(t, w.Bytes()); len(got) != 2 || got[1] != "RAW:PACK\x00\x00\x00\x02raw "+mark {
		t.Fatalf("raw pack: %q", got)
	}
	// A push's report inside side-band 1, split across its packets.
	report := pl("unpack open "+mark+"\n") + pl("ng refs/heads/agent/x hook said "+mark+"\n") + "0000"
	cut := len(report) / 2
	for _, c := range []struct {
		out  Outcome
		want []string
	}{
		{Outcome{Push: PushRejected, Why: whyRejected, Update: &Update{Ref: "refs/heads/agent/x"}},
			[]string{"unpack " + whyUnpack + "\n", "ng refs/heads/agent/x " + whyRejected + "\n", "0000"}},
		{Outcome{Push: PushAccepted, Update: &Update{Ref: "refs/heads/agent/x"}},
			[]string{"unpack " + whyUnpack + "\n", "ok refs/heads/agent/x\n", "0000"}},
	} {
		w.Reset()
		out := c.out
		r = &reply{w: &w, report: true, out: &out}
		feed(r, pl("\x01"+report[:cut])+pl("\x02progress "+mark)+pl("\x01"+report[cut:])+"0000")
		var lines []string
		for _, p := range readPkts(t, w.Bytes()) {
			if p == "0000" {
				continue
			}
			if !strings.HasPrefix(p, "\x01") {
				t.Fatalf("not side-band 1: %q", p)
			}
			lines = append(lines, readPkts(t, []byte(p[1:]))...)
		}
		if strings.Join(lines, "|") != strings.Join(c.want, "|") || strings.Contains(w.String(), mark) {
			t.Fatalf("%s: %q", c.out.Push, lines)
		}
	}
	// A report with no side-band.
	w.Reset()
	out := Outcome{Push: PushUnknown, Why: whyUnknown, Update: &Update{Ref: "refs/heads/agent/x"}}
	r = &reply{w: &w, report: true, out: &out}
	feed(r, pl("unpack ok\n")+pl("ok refs/heads/agent/x\n")+pl("something "+mark+"\n")+"0000")
	if got := readPkts(t, w.Bytes()); strings.Join(got, "|") != "unpack ok\n|ng refs/heads/agent/x "+whyUnknown+"\n|0000" {
		t.Fatalf("plain report: %q", got)
	}
}
