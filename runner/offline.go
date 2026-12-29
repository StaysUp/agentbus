package runner

// What the copy-and-swap rewrite of a runner's record (agentbus record
// compact) needs of the runner while it is stopped: the turns its trim
// would pass over, and its id on control. Both read the runner's own files
// as the running runner reads them.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// WaitingTurns are the turns an outbox entry in outbox or a kept end in
// finishes names: those the trim keeps whatever control holds (trim,
// waitingTurns). unreadable counts what the rewrite cannot be sure of: an
// entry or kept end that cannot be read, or that names no session or no
// turn, and each of the two folders that is there and cannot be listed. The
// rewrite refuses then, where the trim goes on.
func WaitingTurns(outbox, finishes string) (turns map[store.TurnRef]bool, unreadable int) {
	return waitingTurnsIn(outbox, finishes, os.ReadDir)
}

// waitingTurnsIn is WaitingTurns listing folders with readDir. Each folder
// is listed once, and the turns come from that same listing: a second
// listing that failed would have hidden a turn the first one counted as
// read (CodeRabbit on the landing, 2026-12-16).
func waitingTurnsIn(outbox, finishes string, readDir func(string) ([]os.DirEntry, error)) (map[store.TurnRef]bool, int) {
	turns := map[store.TurnRef]bool{}
	unreadable := 0
	r := &Runner{cfg: Config{Outbox: outbox, Finishes: finishes, Logf: func(string, ...any) {}}}
	list := func(d string) []os.DirEntry {
		if d == "" {
			return nil
		}
		entries, err := readDir(d)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			// A folder that is there and cannot be listed hides every
			// entry in it.
			unreadable++
		}
		return entries
	}
	// name records a turn, or counts it unreadable when it names no session
	// or no turn: an empty turn would protect nothing (CodeRabbit on the
	// landing).
	name := func(session, turn string) {
		if session == "" || turn == "" {
			unreadable++
			return
		}
		turns[store.TurnRef{Session: session, Turn: turn}] = true
	}
	for _, d := range list(outbox) {
		if !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		e, ok := r.readEntry(r.own(), d)
		if !ok {
			unreadable++
			continue
		}
		name(e.Session, e.Turn)
	}
	for _, d := range list(finishes) {
		id, ok := strings.CutSuffix(d.Name(), ".json")
		if !ok {
			continue
		}
		k, ok := r.readKept(id)
		if !ok {
			unreadable++
			continue
		}
		// Every job kind keeps its end until control has it; only a turn's
		// names a turn to protect. An apply's or another folder job's end
		// names none and holds nothing of the record (Fable
		// t_122a796713dfe039 P3: it read as "cannot be read"). An end that
		// names no kind is still read as a turn's: passing it over could
		// leave a turn unprotected.
		if k.Job.Kind != "" && k.Job.Kind != queue.KindTurn {
			continue
		}
		s := k.Session
		if s == "" {
			s = k.Job.Session
		}
		name(s, k.Job.Turn)
	}
	return turns, unreadable
}

// StateRunner is the runner's id on control, read from its StateFile at
// path. Nothing else of the file leaves this function.
func StateRunner(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("the runner's identity file cannot be read")
	}
	var st state
	if json.Unmarshal(b, &st) != nil || st.Runner == "" {
		return "", errors.New("the runner's identity file names no runner")
	}
	return st.Runner, nil
}
