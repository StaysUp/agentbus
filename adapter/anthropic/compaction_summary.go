// Claude Code's compaction summary request.
//
// Before compacting its own conversation, Claude Code asks the model for a
// summary: a user message whose last text block is a no-tools preamble, a task
// template with optional added instructions and a closing reminder. After a
// tool call, the summary text is the last block of the user message that holds
// the tool result: [tool_result, text]. The request is not a person's message,
// and it can offer tools: the cache-sharing fork path sends the parent's tools,
// and the streaming fallback sends its own.
//
// The prompt's wording changes between Claude Code versions: captured 2.1.336,
// 2.1.341 and 2.1.358 requests differ in the no-tools preamble's last bullet,
// the task body and the example. Its envelope is stable: it starts with the
// no-tools preamble's first line, has a line starting with the task's first
// words, and ends with the task's common final sentence. Only that envelope
// marks it, and the reply's summary text is never inspected.
package anthropic

import (
	"encoding/json"
	"strings"
)

const (
	summaryPreambleAnchor = "CRITICAL: Respond with TEXT ONLY. Do NOT call any tools."
	summaryTaskAnchor     = "Your task is to create a detailed summary of"
	summaryEndAnchor      = "Tool calls will be rejected and you will fail the task."
)

// isCompactionPrompt reports whether s is Claude Code's compaction summary
// prompt. It requires the preamble's first line at the start, the task anchor
// at the start of a line and the closing sentence at the end; the
// version-specific middle, including the rest of the preamble, instructions
// and example, is not matched.
func isCompactionPrompt(s string) bool {
	if !strings.HasPrefix(s, summaryPreambleAnchor) ||
		!strings.HasSuffix(strings.TrimSpace(s), summaryEndAnchor) {
		return false
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, summaryTaskAnchor) {
			return true
		}
	}
	return false
}

// isCompactionSummaryContent reports whether a user message's content carries
// the compaction summary prompt. Content is a string, one text block, or after
// a tool call one or more tool result blocks followed by the summary text
// block. Ordinary text before the summary prompt makes the message not a
// summary request.
func isCompactionSummaryContent(raw json.RawMessage) bool {
	bs, err := blocks(raw)
	if err != nil || len(bs) == 0 {
		return false
	}
	last := bs[len(bs)-1]
	if last.Type != "text" || !isCompactionPrompt(last.Text) {
		return false
	}
	for _, b := range bs[:len(bs)-1] {
		if b.Type != "tool_result" {
			return false
		}
	}
	return true
}

// compactionSummary reports whether the last user message of a parsed
// request is Claude Code's compaction summary request.
func compactionSummary(msgs []message) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return isCompactionSummaryContent(msgs[i].Content)
		}
	}
	return false
}

// IsCompactionSummary reports whether msgs' last user message is Claude
// Code's compaction summary request. Own replay reads a stored or incoming
// request's messages the same way the gateway's adapter does.
func IsCompactionSummary(msgs []json.RawMessage) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		var m struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(msgs[i], &m) != nil || m.Role != "user" {
			continue
		}
		return isCompactionSummaryContent(m.Content)
	}
	return false
}
