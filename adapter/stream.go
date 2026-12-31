package adapter

import (
	"bytes"
	"iter"
)

// ByteOrderMark may open a stream, and is no part of it.
const ByteOrderMark = "\ufeff"

// StreamEvent is one server-sent event that carries data.
type StreamEvent struct {
	// Name is the event's "event" field, "" when it has none.
	Name string
	// Data is its data lines, joined by line feeds. It can share body's
	// memory: a reader that keeps it copies it.
	Data []byte
}

// StreamEvents reads body as server-sent events, by the WHATWG rules a
// harness's own client follows
// (html.spec.whatwg.org/multipage/server-sent-events.html, read 2026-12-23):
// a line ends in LF, CR or CRLF; a blank line ends an event; an event's data
// lines are joined; a comment, an unknown field and a leading byte order mark
// are passed over. It is the one reader of an event: what a call is recorded
// as, what own replay keeps and what the guard decides all come from it.
//
// Two things differ from the rules, both on purpose. An event with no data,
// or only blank data, is left out: no vendor's format gives it a meaning. The
// last event is given even when the body ends before its blank line: a reply
// can be cut there, and its adapter says what a cut means.
func StreamEvents(body []byte) iter.Seq[StreamEvent] {
	return func(yield func(StreamEvent) bool) {
		rest := bytes.TrimPrefix(body, []byte(ByteOrderMark))
		for len(rest) > 0 {
			var one []byte
			one, rest = CutStreamEvent(rest)
			ev := ReadStreamEvent(one)
			if len(bytes.TrimSpace(ev.Data)) > 0 && !yield(ev) {
				return
			}
		}
	}
}

// CutStreamEvent splits b after its first event's blank line, or gives all of
// b when it holds none. The gateway's guard passes a reply on event by event,
// so it needs the bytes of each.
func CutStreamEvent(b []byte) (one, rest []byte) {
	rest = b
	for len(rest) > 0 {
		var line []byte
		line, rest = cutLine(rest)
		if len(line) == 0 {
			break
		}
	}
	n := len(b) - len(rest)
	return b[:n:n], rest
}

// ReadStreamEvent reads the fields of one event, as CutStreamEvent gives it.
// A byte order mark is no part of a stream only at its start, so none is
// passed over here: before a field, it makes that field an unknown one.
func ReadStreamEvent(b []byte) StreamEvent {
	var ev StreamEvent
	lines := 0 // the data lines so far
	for len(b) > 0 {
		var line []byte
		line, b = cutLine(b)
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			ev.Name = string(value)
		case "data":
			if lines == 0 {
				// Most events have one data line: no copy. The capped slice
				// makes an append copy, so the body is never written.
				ev.Data = value[:len(value):len(value)]
			} else {
				ev.Data = append(append(ev.Data, '\n'), value...)
			}
			lines++
		}
	}
	return ev
}

// OpensStream says whether body, a reply sent with no Content-Type, starts
// as server-sent events do: with one of the format's fields, or a comment. A
// JSON body starts with none of them.
func OpensStream(body []byte) bool {
	b := bytes.TrimLeft(bytes.TrimPrefix(body, []byte(ByteOrderMark)), " \t\r\n")
	line, _ := cutLine(b)
	field, _, colon := bytes.Cut(line, []byte(":"))
	switch string(field) {
	case "event", "data", "id", "retry": // the format allows them with no colon
		return true
	}
	return colon && len(field) == 0
}

// cutLine splits b after its first line, whose end (LF, CR or CRLF) is in
// neither part.
func cutLine(b []byte) (line, rest []byte) {
	i := bytes.IndexAny(b, "\r\n")
	if i < 0 {
		return b, b[len(b):]
	}
	if b[i] == '\r' && i+1 < len(b) && b[i+1] == '\n' {
		return b[:i], b[i+2:]
	}
	return b[:i], b[i+1:]
}

// StreamDone says data is the "[DONE]" that ends a stream in OpenAI's formats.
func StreamDone(data []byte) bool { return string(bytes.TrimSpace(data)) == "[DONE]" }
