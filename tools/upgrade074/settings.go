package main

// What of the settings stops applying: settings.db holds only what the person
// changed from 0.7.3's defaults, by dotted name, and it is only read here.

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
)

// stored is what the person set.
type stored struct {
	values       map[string]json.RawMessage
	instructions *string
}

// readSettings reads the settings.db at path. None is a person who set nothing.
func readSettings(path string) (stored, error) {
	var s stored
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	db, err := queue.OpenFile(path, true)
	if err != nil {
		return s, err
	}
	defer db.Close()
	read := func(name string, to any) error {
		var raw string
		err := db.QueryRow(`SELECT value FROM settings WHERE name = ?`, name).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if json.Unmarshal([]byte(raw), to) != nil {
			return fmt.Errorf("the stored %s cannot be read", name)
		}
		return nil
	}
	if err := read("permissions", &s.values); err != nil {
		return s, err
	}
	var text struct{ Text *string }
	err = read("instructions", &text)
	s.instructions = text.Text
	return s, err
}

// changed is the value the person gave name, as JSON, and whether it is another
// than 0.7.3's default was.
func (s stored) changed(name, was string) (string, bool) {
	v, ok := s.values[name]
	var b bytes.Buffer
	if !ok || json.Compact(&b, v) != nil {
		return "", false
	}
	return b.String(), b.String() != was && b.String() != "null"
}

// say is what stops applying and what to do instead, and what stays, for what
// the person set alone. A text of theirs may hold a secret: what looks like one
// is hidden.
func (s stored) say() string {
	var gone, kept strings.Builder
	line := func(b *strings.Builder, name, was, text string) {
		if v, ok := s.changed(name, was); ok {
			b.WriteString("- " + fmt.Sprintf(text, redact.String(v)) + "\n")
		}
	}
	line(&gone, "limits.max_cost_usd_per_tree", "0", "Your cost cap of %s USD. No cost stops work now. GET /api/v0/costs says what work cost, and you stop a turn yourself.")
	line(&gone, "workspaces.archive_idle_days", "0", "Your %s idle days. No session is archived by itself now. Archive one yourself when you are done with it.")
	line(&gone, "limits.max_minutes_per_agent_turn", "180", "Your limit of %s minutes for a turn an agent or AgentBus starts (0 was none). It is 180 now. A request can name its own, up to 240, in timeout_minutes.")
	n := gone.Len()
	line(&gone, "allow", `["*","tool:*"]`, "Your allow rules: %s.")
	line(&gone, "ask", `[]`, "Your ask rules: %s.")
	line(&gone, "forbid", `[]`, "Your forbid rules: %s.")
	if gone.Len() > n {
		gone.WriteString("  No rule reads a command now, and no call waits for you. The box limits what an agent writes. Lines on its key say what it may do, such as " +
			`{"forbid":[{"action":"startTurn","on":"Agent::**"}]}` + ". To see something before it goes out, let the agent end its turn with a draft.\n")
	}
	if t := s.instructions; t != nil {
		gone.WriteString("- Your instructions text. No turn is told it now. Put what an agent should know in its description, or in your folder's AGENTS.md. ")
		if strings.TrimSpace(*t) == "" {
			gone.WriteString("Yours was empty.\n")
		} else {
			gone.WriteString("This is all of it:\n\n" + strings.TrimRight(redact.String(*t), "\n") + "\n\n(The text ends here.)\n")
		}
	}
	line(&kept, "home_files", `[]`, "The home files: %s.")
	line(&kept, "context.history_budget", "0.4", "The history budget: %s.")
	line(&kept, "workspaces.put_away_after_minutes", "30", "The minutes before a copy is put away: %s.")
	out := ""
	if gone.Len() > 0 {
		out += "\nThese stop applying:\n" + gone.String()
	}
	if kept.Len() > 0 {
		out += "\nThese keep the value you set. No screen and no route shows or changes them any more:\n" + kept.String()
	}
	return out
}
