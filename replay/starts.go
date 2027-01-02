package replay

// A session's turns, read at once (#1035). The history budget finds each turn
// of a history by its person's message (segments), which once read two
// values of every turn of the session, one read each: a runner whose control
// is on another machine spent minutes on a session of thousands of turns.
// Now it reads every turn's start in one read, with its prompt's keys in
// place of the prompt, and then the prompts of the few turns whose keys a
// message of the history carries.

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/staysup/agentbus/notice"
)

// Start is one turn of a session as segments reads it: its id, whether it
// got the earlier turns as text, how many bytes of its prompt come before the
// person's own words (wordsOf), and its prompt's keys (PromptKeys).
type Start struct {
	Turn       string   `json:"turn"`
	Transcript bool     `json:"transcript,omitempty"`
	Context    int      `json:"context,omitempty"`
	Keys       []string `json:"keys"`
}

// Starts is a Source that reads a session's turns at once: the runner's
// reader of control's record (runner/history.go), one read for each.
// A Source without it is read a turn at a time, with what Source reads.
type Starts interface {
	// TurnStarts is every turn of the session with a turn.started, in
	// SessionTurns' order.
	TurnStarts(session string) ([]Start, error)
	// TurnPrompts is the prompt of each of turns, as TurnStart reads it, by
	// turn; a turn with no turn.started is not in it.
	TurnPrompts(session string, turns []string) (map[string]string, error)
}

// PromptKeys are the keys of a turn's prompt: a message carries the prompt
// (format.isPrompt) only in a text whose key (promptKey) is one of them. The
// prompt's own, first, that of the block Claude Code sends in place of a prompt
// that runs a command (commandBlock), and that of the prompt without what it
// was told in its first context bytes (notice.ToldIn).
func PromptKeys(prompt string, context int) []string {
	keys := []string{promptKey(prompt)}
	if cmd := commandBlock(prompt); cmd != "" {
		keys = append(keys, promptKey(cmd))
	}
	if told := toldIn(prompt, context); told != "" {
		keys = append(keys, promptKey(prompt[len(told):]))
	}
	return keys
}

// wordsOf is what the person wrote of prompt, whose first context bytes are what
// AgentBus put in front of it.
func wordsOf(prompt string, context int) string {
	return prompt[min(max(context, 0), len(prompt)):]
}

// toldIn is what AgentBus told at the head of prompt (notice.ToldIn), whose
// first context bytes are what it put there.
func toldIn(prompt string, context int) string {
	return notice.ToldIn(prompt[:min(max(context, 0), len(prompt))])
}

// promptKey is the key of a text that may carry a prompt: 16 bytes of the
// SHA-256 of the text without its outer spaces, as samePrompt compares.
// Two texts of one key are still compared whole (isPrompt), so a key only
// says which turns need their prompt read.
func promptKey(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:16])
}

// starts reads the session's turns at once, from a Source that can (Starts),
// or a turn at a time with TurnStart.
func (r *Replayer) starts(session string) ([]Start, error) {
	if s, ok := r.src.(Starts); ok {
		return s.TurnStarts(session)
	}
	turns, err := r.src.SessionTurns(session)
	if err != nil {
		return nil, err
	}
	out := make([]Start, 0, len(turns))
	for _, t := range turns {
		ti, err := r.turn(session, t)
		if err != nil {
			return nil, err
		}
		if !ti.found {
			continue
		}
		out = append(out, Start{Turn: t, Transcript: ti.transcript, Context: len(ti.prompt) - len(ti.words), Keys: PromptKeys(ti.prompt, len(ti.prompt)-len(ti.words))})
	}
	return out, nil
}

// prompts reads the prompts of turns, by turn, from a Source that can read
// them at once (Starts), or a turn at a time.
func (r *Replayer) prompts(session string, turns []string) (map[string]string, error) {
	if len(turns) == 0 {
		return map[string]string{}, nil
	}
	if s, ok := r.src.(Starts); ok {
		return s.TurnPrompts(session, turns)
	}
	out := map[string]string{}
	for _, t := range turns {
		ti, err := r.turn(session, t)
		if err != nil {
			return nil, err
		}
		if !ti.found {
			continue
		}
		out[t] = ti.prompt
	}
	return out, nil
}
