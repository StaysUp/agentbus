package event

import "testing"

// An error that quotes the command it ran keeps no value of a secret flag
// (#631), whichever field carries it.
func TestRedactedHidesAFlagsValueInAQuotedCommand(t *testing.T) {
	const in = `Command '['mysql', '--password', 'FAKEvalue']' failed`
	const want = `Command '['mysql', '--password', [hidden]`
	e := Event{Error: in, ErrorTail: in, Changes: &TurnChanges{Error: in}}.Redacted()
	for name, got := range map[string]string{"error": e.Error, "error_tail": e.ErrorTail, "changes.error": e.Changes.Error} {
		if got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}
