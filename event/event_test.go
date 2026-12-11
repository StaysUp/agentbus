package event

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// An event that cannot be encoded still leaves a line.
func TestJSONLinesNeverDropsAnEvent(t *testing.T) {
	var out bytes.Buffer
	j := NewJSONLines(&out)
	j.Emit(Event{ID: "e1", Kind: ToolRequested, ToolInput: json.RawMessage(`{"path":`)})
	j.Emit(Event{ID: "e2", Kind: TurnCompleted})
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines: %q", len(lines), out.String())
	}
	var e Event
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil || e.ID != "e1" || e.Error == "" {
		t.Errorf("first line = %q", lines[0])
	}
}

// MessageOfNote reads back who sent a message's note and the message's text,
// blank lines and all, and takes no other text for one.
func TestMessageOfNote(t *testing.T) {
	note := NoteMessage + "from the person" + NoteMessageSent + " (message m_0000000000000004). It is the session's next message.\n\nfirst\n\nsecond"
	if who, text, ok := MessageOfNote(note); !ok || who != "from the person" || text != "first\n\nsecond" {
		t.Fatalf("read %q, %q, %v", who, text, ok)
	}
	for _, s := range []string{"", "first\n\nsecond", NoteMark, NotePrefix + "your folder changed", NoteMessage + "from the person\n\n" + NoteMessageSent} {
		if who, text, ok := MessageOfNote(s); ok {
			t.Errorf("%q read as a message's note: %q, %q", s, who, text)
		}
	}
}
