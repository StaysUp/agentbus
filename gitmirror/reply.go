package gitmirror

// The one writer every byte go-git writes to a box passes through. go-git
// puts its own error text in its replies: an unpack failure's error on the
// report's unpack line, a hook's or a ref update's error on an ng line,
// side-band 3 for a fatal error, and ERR lines; that text can name a file
// of control's or quote a storage error (review 5, P2 7). So the writer
// reads git's pkt-line framing and lets through only what carries no text
// of go-git's: refs, negotiation lines, pack data. Every error and report
// line it writes in fixed words: the unpack line's, and each ref's as this
// push ended (Outcome), whatever go-git said. Progress (side-band 2) is
// dropped. A stream it cannot read is cut there.

import (
	"bytes"
	"io"
	"strconv"
	"strings"
)

type reply struct {
	w      io.Writer
	report bool     // a push's result: its lines are git's report-status
	out    *Outcome // how the push ended, read as the report is written

	buf    []byte // a pkt-line not yet whole
	inner  []byte // a report inside side-band 1, not yet a whole pkt-line
	raw    bool   // past a pack sent without side-band: data only
	broken bool
}

func (r *reply) Write(p []byte) (int, error) {
	n := len(p)
	if r.broken {
		return n, nil
	}
	if r.raw {
		_, err := r.w.Write(p)
		return n, err
	}
	r.buf = append(r.buf, p...)
	for len(r.buf) >= 4 {
		if !r.report && string(r.buf[:4]) == "PACK" {
			// A fetch's pack without side-band (protocol v0): the rest of
			// the reply is the pack's own data.
			r.raw = true
			_, err := r.w.Write(r.buf)
			r.buf = nil
			return n, err
		}
		l, err := strconv.ParseUint(string(r.buf[:4]), 16, 16)
		if err != nil || l == 3 {
			r.broken, r.buf = true, nil
			return n, nil
		}
		if l < 4 { // flush, delim, response-end
			if err := r.emit(r.buf[:4]); err != nil {
				return n, err
			}
			r.buf = r.buf[4:]
			continue
		}
		if len(r.buf) < int(l) {
			break
		}
		payload := append([]byte(nil), r.buf[4:l]...)
		r.buf = r.buf[l:]
		if err := r.packet(payload); err != nil {
			return n, err
		}
	}
	if len(r.buf) == 0 {
		r.buf = nil
	}
	return n, nil
}

func (r *reply) Close() error { return nil }

func (r *reply) emit(b []byte) error {
	_, err := r.w.Write(b)
	return err
}

func pkt(payload []byte) []byte {
	return append([]byte(strconv.FormatInt(int64(len(payload)+4)|0x10000, 16)[1:]), payload...)
}

func (r *reply) packet(p []byte) error {
	switch {
	case len(p) == 0:
		return nil
	case p[0] == 1 && r.report:
		return r.sideReport(p[1:])
	case p[0] == 1:
		return r.emit(pkt(p))
	case p[0] == 2:
		return nil // progress: go-git's text, dropped
	case p[0] == 3:
		return r.emit(pkt(append([]byte{3}, "AgentBus: "+r.refusal()+"\n"...)))
	case bytes.HasPrefix(p, []byte("ERR ")):
		return r.emit(pkt([]byte("ERR " + r.refusal() + "\n")))
	case r.report:
		if line, ok := r.line(string(p)); ok {
			return r.emit(pkt([]byte(line)))
		}
		return nil
	}
	return r.emit(pkt(p))
}

// sideReport reads the report inside side-band 1, a pkt-line stream of
// its own that may be split across side-band packets, and writes each of
// its lines in fixed words, each in a side-band 1 packet of its own.
func (r *reply) sideReport(b []byte) error {
	r.inner = append(r.inner, b...)
	for len(r.inner) >= 4 {
		l, err := strconv.ParseUint(string(r.inner[:4]), 16, 16)
		if err != nil || (l > 0 && l < 4) {
			r.broken, r.inner = true, nil
			return nil
		}
		if l == 0 {
			r.inner = r.inner[4:]
			if err := r.emit(pkt([]byte("\x010000"))); err != nil {
				return err
			}
			continue
		}
		if len(r.inner) < int(l) {
			return nil
		}
		text := string(r.inner[4:l])
		r.inner = r.inner[l:]
		if line, ok := r.line(text); ok {
			if err := r.emit(pkt(append([]byte{1}, pkt([]byte(line))...))); err != nil {
				return err
			}
		}
	}
	return nil
}

// line is one report-status line in fixed words: unpack ok as it is, any
// other unpack line whyUnpack; a ref's line ok only when this push to it
// was accepted, else ng with the push's refusal; option lines (report-
// status-v2, refs and ids only) as they are. Any other line is dropped.
func (r *reply) line(s string) (string, bool) {
	s = strings.TrimSuffix(s, "\n")
	switch {
	case s == "unpack ok":
		return s + "\n", true
	case strings.HasPrefix(s, "unpack "):
		return "unpack " + whyUnpack + "\n", true
	case strings.HasPrefix(s, "ok ") || strings.HasPrefix(s, "ng "):
		ref, _, _ := strings.Cut(s[3:], " ")
		if r.out.Push == PushAccepted && r.out.Update != nil && r.out.Update.Ref == ref {
			return "ok " + ref + "\n", true
		}
		return "ng " + ref + " " + r.refusal() + "\n", true
	case strings.HasPrefix(s, "option "):
		return s + "\n", true
	}
	return "", false
}

func (r *reply) refusal() string {
	if r.out != nil && r.out.Why != "" {
		return r.out.Why
	}
	return whyFailed
}
