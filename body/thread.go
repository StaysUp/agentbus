package body

import (
	"encoding/json"
	"strings"
)

// The main-thread rule. A turn's main thread is the agent's own loop, not a
// sub-agent, a hook or a plugin that calls the model in the same turn. Its
// identity is the system prompt of the turn's oldest request in the main
// layout. Own replay (replay/) uses it to pick the requests it rewrites, and
// the store to pick the call whose reply is the turn's reply (#104). It
// lives here, where both can reach it, so the two never disagree.

// ClaudeIdentity names an Anthropic system prompt from its pieces, as the
// request carried them (one per block, or the string as one). A system
// string is named whole; a list by its blocks after the first, without
// cache_control.
func ClaudeIdentity(system []json.RawMessage) string {
	if len(system) == 1 && IsString(system[0]) {
		return string(system[0])
	}
	var b strings.Builder
	for i, e := range system {
		if i == 0 {
			continue
		}
		if s, err := StripCache(e); err == nil {
			b.Write(s)
		} else {
			b.Write(e)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// ChatIdentity names a Chat Completions request's system prompt: its system
// and developer messages, joined.
func ChatIdentity(msgs []json.RawMessage) string {
	var b []byte
	for _, m := range msgs {
		b = append(b, m...)
		b = append(b, '\n')
	}
	return string(b)
}

// ClaudeMainLayout reports whether a stored Claude Code request has the main
// thread's layout: a user message carries the turn's prompt, and a
// role-system message is present or a user message holds one of Claude
// Code's reminder blocks (its reminder layout carries them there). It looks
// at the whole request, not where a fresh one puts the prompt: a stored
// request of a replayed turn has the earlier turns in front of it. It fixes
// the main thread's identity (the oldest such request); it never decides on
// its own whether a call is the main thread's: its identity does.
func ClaudeMainLayout(msgs []json.RawMessage, prompt string) bool {
	if !HasPrompt(msgs, prompt) {
		return false
	}
	for _, m := range msgs {
		switch Label(m, "role") {
		case "system":
			return true
		case "user":
			blocks, _ := Elements(Value(m, "content"))
			for _, b := range blocks {
				if IsReminder(b) {
					return true
				}
			}
		}
	}
	return false
}

// ReminderMark opens each of Claude Code's own context blocks.
const ReminderMark = "<system-reminder>"

// IsReminder reports whether a content block is one of Claude Code's
// reminder blocks: a text block whose text opens with ReminderMark.
func IsReminder(b json.RawMessage) bool {
	if Label(b, "type") != "text" {
		return false
	}
	var s string
	return json.Unmarshal(Value(b, "text"), &s) == nil && strings.HasPrefix(s, ReminderMark)
}

// SamePrompt compares two prompts, leading and trailing space ignored.
func SamePrompt(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) }

// HasPrompt reports whether a user message carries the turn's prompt: its
// content as a string, or one of its text blocks.
func HasPrompt(msgs []json.RawMessage, prompt string) bool {
	if strings.TrimSpace(prompt) == "" {
		return false
	}
	for _, m := range msgs {
		if Label(m, "role") != "user" {
			continue
		}
		c := Value(m, "content")
		var s string
		if json.Unmarshal(c, &s) == nil {
			if SamePrompt(s, prompt) {
				return true
			}
			continue
		}
		blocks, _ := Elements(c)
		for _, b := range blocks {
			if Label(b, "type") == "text" && json.Unmarshal(Value(b, "text"), &s) == nil && SamePrompt(s, prompt) {
				return true
			}
		}
	}
	return false
}

// StripCache removes cache_control from a content block, and from the blocks
// of a tool_result's content.
func StripCache(b json.RawMessage) (json.RawMessage, error) {
	bf, err := Fields(b)
	if err != nil {
		return nil, err
	}
	toolResult := Label(b, "type") == "tool_result"
	out := bf[:0]
	for _, f := range bf {
		if f.Key == "cache_control" {
			continue
		}
		if toolResult && f.Key == "content" {
			if inner, ok := Elements(f.Value); ok {
				for k, ib := range inner {
					if inner[k], err = StripCache(ib); err != nil {
						return nil, err
					}
				}
				f.Value = Array(inner)
			}
		}
		out = append(out, f)
	}
	return Object(out), nil
}

// Value reads one top-level field of a JSON object; nil when absent.
func Value(raw json.RawMessage, key string) json.RawMessage {
	fs, err := Fields(raw)
	if err != nil {
		return nil
	}
	for _, f := range fs {
		if f.Key == key {
			return f.Value
		}
	}
	return nil
}

// Array writes elements back as one JSON array, in order.
func Array(els []json.RawMessage) json.RawMessage {
	var b strings.Builder
	b.WriteByte('[')
	for i, e := range els {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(e)
	}
	b.WriteByte(']')
	return json.RawMessage(b.String())
}
