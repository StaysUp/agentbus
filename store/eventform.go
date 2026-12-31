package store

// How an event is held. data is the event's JSON, which SQL reads and the
// indexes spell. Four of its fields can be large and no SQL reads them: what a
// tool gave back, what it was given, the changes of a turn, and those of an
// older preview. Each of these is cut out of data when it is long, a
// placeholder left in its place (body.CutFields), and kept in beside, a
// column of the same row after data, so what reads data alone never reads it.
//
// This file is the one place that writes and reads the form. An event reads
// back byte for byte as it was stored.
//
// beside is how the rest holds its bytes (form, one byte), how long those are
// raw (a uvarint), then the bytes (pack). Raw, they are, for each field cut,
// its placeholder's offset in data as the gap from the one before it, its
// length (both uvarints), and its value.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"

	"github.com/staysup/agentbus/body"
)

// besideFields are the fields kept beside an event, and besideMin the length
// from which one is.
var besideFields = []string{"tool_output", "tool_input", "changes", "previewed"}

const besideMin = 128

// eventForm is an event as its row holds it: scan data and beside into it.
type eventForm struct {
	data   string
	beside []byte // nil: data is whole
}

// cutEvent is the form of an event's JSON. One that would be no smaller in
// two parts stays whole.
func cutEvent(data []byte) eventForm {
	none := eventForm{data: string(data)}
	if !hasBeside(data) {
		return none
	}
	skeleton, ps := body.CutFields(data, besideMin, besideFields...)
	if len(ps) == 0 {
		return none
	}
	var raw []byte
	prev := 0
	for _, p := range ps {
		raw = binary.AppendUvarint(raw, uint64(p.At-prev))
		raw = binary.AppendUvarint(raw, uint64(len(p.JSON)))
		raw = append(raw, p.JSON...)
		prev = p.At
	}
	f, kept := pack(raw)
	beside := append(binary.AppendUvarint([]byte{byte(f)}, uint64(len(raw))), kept...)
	if len(skeleton)+len(beside) >= len(data) {
		return none
	}
	return eventForm{string(skeleton), beside}
}

// hasBeside says data may have a field to cut: most events have none, and
// are not parsed to find out.
func hasBeside(data []byte) bool {
	if len(data) < besideMin {
		return false
	}
	for _, f := range besideFields {
		if bytes.Contains(data, []byte(`"`+f+`"`)) {
			return true
		}
	}
	return false
}

// whole is the event's JSON as it was stored.
func (e eventForm) whole() ([]byte, error) {
	if e.beside == nil {
		return []byte(e.data), nil
	}
	if len(e.beside) == 0 {
		return nil, errHeld
	}
	size, w := binary.Uvarint(e.beside[1:])
	if w <= 0 {
		return nil, errHeld
	}
	raw, err := unpack(form(e.beside[0]), int64(size), e.beside[1+w:])
	if err != nil {
		return nil, err
	}
	var at []int
	var ps [][]byte
	prev := 0
	for len(raw) > 0 {
		gap, w := binary.Uvarint(raw)
		if w <= 0 || gap > uint64(len(e.data)) {
			return nil, errHeld
		}
		n, w2 := binary.Uvarint(raw[w:])
		if w2 <= 0 || n > uint64(len(raw)-w-w2) {
			return nil, errHeld
		}
		raw = raw[w+w2:]
		prev += int(gap)
		at, ps = append(at, prev), append(ps, raw[:n])
		raw = raw[n:]
	}
	data, err := body.JoinTop([]byte(e.data), at, ps)
	if err != nil {
		return nil, errHeld
	}
	return data, nil
}

// decode reads the whole event into v.
func (e eventForm) decode(v any) error {
	data, err := e.whole()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
