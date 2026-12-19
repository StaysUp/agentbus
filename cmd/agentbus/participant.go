package main

// agentbus participant: the operator's CLI for external participants:
// their credentials, and the sessions each may address.
//
// It works on the data folder directly, beside a running service: control's
// record is read for its owner, read-only and with no lock (store's
// OpenReadOnly), and the queue is opened for the write as its WAL and busy
// timeout take a second process. Nothing goes through the API: provisioning
// a participant is the operator's act, never a key's or a turn's.
//
// A credential is shown once, at add or rotate: only its hash is kept
// (queue/participants.go). Its abx_ prefix redacts the value wherever it
// appears (redact's ownShape), so a paste into a log or a turn's output
// hides it; no pin is needed, as firstkey.go does for a key made before
// prefixes.
//
// Like open, it refuses to run inside a turn (AGENTBUS_TOKEN set, as every
// agent's CLI has it): provisioning is the operator's, and a turn's output
// goes into the record.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// Fixed wording.
const (
	// participantInTurn is the refusal inside a turn.
	participantInTurn = "agentbus participant: not inside a turn: a credential would reach the turn's output and the record. Run it in your own terminal"
	// participantUsage is what the command prints with no verb, and after
	// an unknown one.
	participantUsage = `usage: agentbus participant add NAME                          (make a participant; shows its credential once)
       agentbus participant rotate ID                         (a new credential for ID; the old one is dead at once)
       agentbus participant revoke ID                         (stop ID's credential from working)
       agentbus participant list                              (the participants, their scope and last use)
       agentbus participant allow ID --session SESSION        (grant one session's reference to ID's scope)
       agentbus participant withdraw ID --session SESSION     (take that reference back)`
)

func runParticipant(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, participantUsage)
		return 2
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "add":
		return participantAdd(rest, home, getenv, stdout, stderr)
	case "rotate":
		return participantRotate(rest, home, getenv, stdout, stderr)
	case "revoke":
		return participantRevoke(rest, home, getenv, stdout, stderr)
	case "list":
		return participantList(rest, home, stdout, stderr)
	case "allow":
		return participantScope(rest, true, home, getenv, stdout, stderr)
	case "withdraw":
		return participantScope(rest, false, home, getenv, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "agentbus participant: unknown command %q\n\n%s\n", verb, participantUsage)
		return 2
	}
}

// participantAdd makes a participant by name and shows its new credential
// once: only its hash is kept, so the value exists nowhere else.
func participantAdd(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("participant add", flag.ContinueOnError)
	fl.SetOutput(stderr)
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() != 1 {
		fmt.Fprintln(stderr, "agentbus participant add: one argument: the participant's name")
		return 2
	}
	if getenv(harness.ToolsKeyEnv) != "" {
		fmt.Fprintln(stderr, participantInTurn)
		return 2
	}
	q, err := participantQueue(home)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer q.Close()
	cred, err := api.NewParticipantKey()
	if err != nil {
		fmt.Fprintln(stderr, "agentbus participant: the credential could not be made")
		return 1
	}
	p, err := q.CreateParticipant(queue.DefaultTeam, fl.Arg(0), api.HashOf(cred), time.Now())
	if err != nil {
		fmt.Fprintln(stderr, participantError(err, ""))
		return 1
	}
	fmt.Fprintf(stdout, "\nParticipant %s (%s) made.\n\nIts credential, shown this once:\n\n    %s\n\n"+
		"Keep it where you keep secrets: a password manager, the Keychain, an\n"+
		"environment variable. Only its hash is kept; rotate makes a new one and\n"+
		"the old one is dead at once.\n", p.ID, p.Name, cred)
	return 0
}

// participantRotate gives an existing participant a new credential: the id,
// the name, the scope and the record's history of it stay, and the old
// credential is dead as soon as the rotation commits: there is no grace
// window.
func participantRotate(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("participant rotate", flag.ContinueOnError)
	fl.SetOutput(stderr)
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() != 1 {
		fmt.Fprintln(stderr, "agentbus participant rotate: one argument: the participant's id")
		return 2
	}
	if getenv(harness.ToolsKeyEnv) != "" {
		fmt.Fprintln(stderr, participantInTurn)
		return 2
	}
	q, err := participantQueue(home)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer q.Close()
	id := fl.Arg(0)
	cred, err := api.NewParticipantKey()
	if err != nil {
		fmt.Fprintln(stderr, "agentbus participant: the credential could not be made")
		return 1
	}
	p, err := q.RotateParticipant(queue.DefaultTeam, id, api.HashOf(cred), time.Now())
	if err != nil {
		fmt.Fprintln(stderr, participantError(err, id))
		return 1
	}
	fmt.Fprintf(stdout, "\nParticipant %s (%s) rotated.\n\nIts new credential, shown this once:\n\n    %s\n\n"+
		"The old credential is dead.\n", p.ID, p.Name, cred)
	return 0
}

// participantRevoke stops a participant's credential from working. Its row
// stays, as a revoked key's does, and the record keeps its history.
func participantRevoke(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("participant revoke", flag.ContinueOnError)
	fl.SetOutput(stderr)
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() != 1 {
		fmt.Fprintln(stderr, "agentbus participant revoke: one argument: the participant's id")
		return 2
	}
	if getenv(harness.ToolsKeyEnv) != "" {
		fmt.Fprintln(stderr, participantInTurn)
		return 2
	}
	q, err := participantQueue(home)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer q.Close()
	id := fl.Arg(0)
	p, err := q.RevokeParticipant(queue.DefaultTeam, id, time.Now())
	if err != nil {
		fmt.Fprintln(stderr, participantError(err, id))
		return 1
	}
	fmt.Fprintf(stdout, "Participant %s (%s) revoked; its credential no longer works.\n", p.ID, p.Name)
	return 0
}

// participantList prints team's participants: their id, name, when they
// were made and last used, and the sessions each may address.
func participantList(args []string, home string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("participant list", flag.ContinueOnError)
	fl.SetOutput(stderr)
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() > 0 {
		fmt.Fprintf(stderr, "agentbus participant list: unexpected argument %q\n", fl.Arg(0))
		return 2
	}
	q, err := participantQueue(home)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer q.Close()
	ps, err := q.Participants(queue.DefaultTeam)
	if err != nil {
		fmt.Fprintln(stderr, participantError(err, ""))
		return 1
	}
	if len(ps) == 0 {
		fmt.Fprintln(stdout, "No participants. Make one with: agentbus participant add NAME")
		return 0
	}
	for _, p := range ps {
		line := fmt.Sprintf("%s  %s  made %s", p.ID, p.Name, p.Created.Format("2006-01-02"))
		if p.LastUsed == nil {
			line += "; never used"
		} else {
			line += "; last used " + p.LastUsed.Format("2006-01-02 15:04 UTC")
		}
		if len(p.Scope) == 0 {
			line += "; scope: its team's external participants only"
		} else {
			quoted := make([]string, len(p.Scope))
			for i, s := range p.Scope {
				quoted[i] = strconv.Quote(s)
			}
			line += "; scope: " + strings.Join(quoted, ", ")
		}
		fmt.Fprintln(stdout, line)
	}
	return 0
}

// participantScope is allow and withdraw: the one writer of a participant's
// scope; nothing else writes it. add grants one
// session's reference, withdraw takes it back; a reference not there is not
// an error, the scope ends as it was.
//
// The line is read by hand, not by go's flag package: the plan's usage puts
// the id first and --session after it, and the flag package stops at the
// first positional argument.
func participantScope(args []string, add bool, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	verb := "withdraw"
	if add {
		verb = "allow"
	}
	var id, session string
	idSet, sessionSet := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-session" || a == "--session":
			if sessionSet {
				fmt.Fprintf(stderr, "agentbus participant %s: -session given twice\n", verb)
				return 2
			}
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "agentbus participant %s: -session SESSION is required\n", verb)
				return 2
			}
			session, sessionSet = args[i+1], true
			i++
		case strings.HasPrefix(a, "-session=") || strings.HasPrefix(a, "--session="):
			if sessionSet {
				fmt.Fprintf(stderr, "agentbus participant %s: -session given twice\n", verb)
				return 2
			}
			session, sessionSet = a[strings.Index(a, "=")+1:], true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "agentbus participant %s: unknown argument %q\n", verb, a)
			return 2
		default:
			if idSet {
				fmt.Fprintf(stderr, "agentbus participant %s: one argument: the participant's id\n", verb)
				return 2
			}
			id, idSet = a, true
		}
	}
	if !idSet {
		fmt.Fprintf(stderr, "agentbus participant %s: one argument: the participant's id\n", verb)
		return 2
	}
	if !sessionSet {
		fmt.Fprintf(stderr, "agentbus participant %s: -session SESSION is required\n", verb)
		return 2
	}
	if !queue.ValidSessionRef(session) {
		fmt.Fprintln(stderr, "agentbus participant: a session reference needs 1 to 128 letters, digits, spaces, commas, dots, dashes or underscores")
		return 2
	}
	if getenv(harness.ToolsKeyEnv) != "" {
		fmt.Fprintln(stderr, participantInTurn)
		return 2
	}
	q, err := participantQueue(home)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer q.Close()
	now := time.Now()
	var p queue.Participant
	if add {
		p, err = q.AllowParticipantSession(queue.DefaultTeam, id, session, now)
	} else {
		p, err = q.WithdrawParticipantSession(queue.DefaultTeam, id, session, now)
	}
	if err != nil {
		fmt.Fprintln(stderr, participantError(err, id))
		return 1
	}
	if add {
		fmt.Fprintf(stdout, "Participant %s (%s) may now address session %s.\n", p.ID, p.Name, strconv.Quote(session))
	} else {
		fmt.Fprintf(stdout, "Participant %s (%s) may no longer address session %s.\n", p.ID, p.Name, strconv.Quote(session))
	}
	return 0
}

// participantQueue opens control's queue on the data folder for one of this
// command's writes. The record is read for its owner first: the queue's
// owner is control's fact, and opening the queue gives older jobs theirs.
// Both opens work beside a running service: the record read-only with no
// lock, the queue through its WAL and busy timeout.
func participantQueue(home string) (*queue.Queue, error) {
	ctl, err := store.OpenReadOnly(filepath.Join(home, "events.db"))
	if err != nil {
		return nil, errors.New("agentbus participant: control's record in " + home + " cannot be read; start the service once with agentbus up, or set AGENTBUS_HOME to its data folder")
	}
	owner := ids.OwnerID(ctl.Owner())
	_ = ctl.Close()
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil, owner)
	if err != nil {
		return nil, errors.New("agentbus participant: control's queue in " + home + " cannot be opened")
	}
	return q, nil
}

// participantError is a queue error in this command's fixed wording. A
// participant's id in a not-found is the command's own argument, never a
// credential or a header.
func participantError(err error, id string) string {
	switch {
	case errors.Is(err, queue.ErrParticipantName):
		return "agentbus participant: a name needs 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores"
	case errors.Is(err, queue.ErrTooManyParticipants):
		return "agentbus participant: too many participants; revoke one first"
	case errors.Is(err, queue.ErrSessionRef):
		return "agentbus participant: a session reference needs 1 to 128 letters, digits, spaces, commas, dots, dashes or underscores"
	case errors.Is(err, queue.ErrNotFound):
		if id != "" {
			return "agentbus participant: no participant " + id + " (revoked, or never made)"
		}
		return "agentbus participant: no such participant"
	}
	return "agentbus participant: control's queue could not be written"
}
