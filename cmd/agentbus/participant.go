package main

// agentbus participant: operator CLI for managing external participants, their
// credentials, and their allowed session scopes.
//
// Operates directly on the data directory alongside a running server: control's
// record is opened read-only without a lock (store.OpenReadOnly) to resolve the
// owner, and the queue DB is opened using SQLite WAL mode and busy timeouts.
// Provisioning is CLI-only and never exposed over the HTTP API.
//
// Credentials are shown once on add or rotate; only the SHA-256 hash is stored
// (queue/participants.go). The abx_ prefix hides a credential by its shape in
// logs and records (redact.ownShape); the server pins the value of each one it
// admits (api.authorized), so one glued to other text is hidden too.
//
// Refuses to run inside a turn (AGENTBUS_TOKEN set) so credentials cannot leak
// into turn output or the event record.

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
	// participantReadFailed is what list says when the roster cannot be read.
	participantReadFailed = "agentbus participant: control's queue could not be read"
	// participantNotShownFormat is what add and rotate say when the credential
	// they saved could not be written out. Its two verbs are the participant's
	// id.
	participantNotShownFormat = "agentbus participant: %s was saved, but its credential could not be shown; run agentbus participant rotate %s to get a usable one\n"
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
	_, err = fmt.Fprintf(stdout, "\nParticipant %s (%s) made.\n\nIts credential, shown this once:\n\n    %s\n\n"+
		"Keep it where you keep secrets: a password manager, the Keychain, an\n"+
		"environment variable. Only its hash is kept; rotate makes a new one and\n"+
		"the old one is dead at once.\n", p.ID, p.Name, cred)
	if err != nil {
		return participantNotShown(stderr, p.ID)
	}
	return 0
}

// participantNotShown says, in fixed words, that a participant's credential
// was saved and could not be written to the operator's output, and what to do
// about it. It never holds the credential. It returns the exit status.
func participantNotShown(stderr io.Writer, id string) int {
	fmt.Fprintf(stderr, participantNotShownFormat, id, id)
	return 1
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
	_, err = fmt.Fprintf(stdout, "\nParticipant %s (%s) rotated.\n\nIts new credential, shown this once:\n\n    %s\n\n"+
		"The old credential is dead.\n", p.ID, p.Name, cred)
	if err != nil {
		return participantNotShown(stderr, p.ID)
	}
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
		fmt.Fprintln(stderr, participantReadFailed)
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

// participantScope implements `allow` and `withdraw`, the only writers of a
// participant's scope. Parsed manually rather than with Go's flag package
// because the command syntax puts the participant ID before --session, and
// flag.FlagSet stops parsing flags at the first positional argument.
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
	var p queue.Participant
	if add {
		p, err = q.AllowParticipantSession(queue.DefaultTeam, id, session)
	} else {
		p, err = q.WithdrawParticipantSession(queue.DefaultTeam, id, session)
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
