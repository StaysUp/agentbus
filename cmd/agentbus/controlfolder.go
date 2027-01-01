package main

// Each control a machine joins has a runner folder of its own, chosen here
// from the control's own id (jobs.ControlID), the same way for agentbus join
// and agentbus runner. AGENTBUS_RUNNER_HOME, when set, is the folder, and
// nothing here is asked.
//
// The machine's first folder (runnerFolder) is the one of agentbus up, and of a
// machine that joined before 0.8.1. It stays where it is. A control joined since
// has the folder beside it named with its id: agentbus-runner-<16 hex digits>.
//
// Control is asked who it is, so one control reached by two addresses has one
// folder, and two controls that answer at one address over time have two. While
// control is away, the folder is the one that last reached a control at that
// address (controlMark). The mark is written as the runner enrolls.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner"
)

// controlFile is, in a runner's state folder, which control the folder is for.
// No turn may edit it (settings' runnerFiles).
const controlFile = "control.json"

// askLimit is how long control may take to say who it is.
const askLimit = 15 * time.Second

// askClient asks control who it is, and to join it.
func askClient() *http.Client { return &http.Client{Timeout: askLimit} }

// controlMark is what controlFile holds: the control's id, and each address it
// was reached by, with when.
type controlMark struct {
	Control string               `json:"control"`
	Reached map[string]time.Time `json:"reached"`
}

// readMark is the mark in the state folder state. false for none that can be read,
// as in a folder no runner of 0.8.1 or later has used.
func readMark(state string) (controlMark, bool) {
	var m controlMark
	b, err := os.ReadFile(filepath.Join(state, controlFile))
	return m, err == nil && json.Unmarshal(b, &m) == nil && jobs.ControlShape.MatchString(m.Control)
}

// markControl writes in the state folder state that control was reached at
// server now. A control that does not say its id marks nothing.
func markControl(state, control, server string) error {
	if !jobs.ControlShape.MatchString(control) {
		return nil
	}
	m, ok := readMark(state)
	if !ok || m.Control != control || m.Reached == nil {
		m = controlMark{Control: control, Reached: map[string]time.Time{}}
	}
	m.Reached[addressKey(server)] = clock.Now().UTC()
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(state, controlFile), string(b)+"\n")
}

// addressKey is server as a mark names it, so that two spellings of one address
// are one. A name and password in it are left out.
func addressKey(server string) string {
	u, err := url.Parse(server)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme+"://"+u.Host) + strings.TrimRight(u.Path, "/")
}

// What asking a control who it is can end as.
var (
	errControlAway = errors.New("control did not answer")
	errNoControl   = errors.New("no control of this release answers there")
)

// askControl asks the control at server who it is.
func askControl(ctx context.Context, c *http.Client, server, query string) (jobs.ControlAnswer, error) {
	u := strings.TrimRight(server, "/") + "/api/v0/runner/join" + query
	var is jobs.ControlAnswer
	status, _, err := loginCall(ctx, c, "GET", u, "", nil, &is)
	switch {
	case err != nil || status >= 500:
		return is, errControlAway
	case status != http.StatusOK || !jobs.ControlShape.MatchString(is.Control): // it names a folder
		return is, errNoControl
	}
	return is, nil
}

// letIn says the control is, at server, let in the runner whose token is in the state
// folder state. The token is never sent, since this may be another control: what is
// sent is a proof for this one alone (queue.RunnerProof).
func letIn(ctx context.Context, c *http.Client, server, control, state string) (bool, error) {
	_, token, ok := runner.SavedIdentity(filepath.Join(state, runnerState))
	if !ok {
		return false, nil
	}
	is, err := askControl(ctx, c, server, "?proof="+queue.RunnerProof(control, queue.HashToken(token)))
	return is.Known && is.Control == control, err
}

// chosenFolder is what to do when no folder this program knows has joined, and the one
// that did was chosen by hand: nothing here can find it.
const chosenFolder = "If it joined with " + runnerHomeEnv + " or XDG_DATA_HOME set, set it to the same folder and run this again: agentbus join printed the whole command"

// errNotJoinedHere is runner.ErrNotSignedIn of a machine whose own folders hold no join.
var errNotJoinedHere = fmt.Errorf("%w. %s", runner.ErrNotSignedIn, chosenFolder)

// controlFolder is the runner folder for the control at server. first is the
// machine's first folder. joining takes a folder that is not there yet, and needs
// control's answer: errControlAway or errNoControl without one. A runner starts
// only from a folder that joined, and without an answer from the one last used for
// that address.
func controlFolder(ctx context.Context, c *http.Client, first, server string, joining bool) (string, error) {
	mark, marked := readMark(stateOf(first))
	// From before 0.8.1, the first folder does not say whose it is.
	unmarked := !marked && signedIn(stateOf(first))
	is, err := askControl(ctx, c, server, "")
	its := marked && mark.Control == is.Control
	if err == nil && unmarked {
		its, err = letIn(ctx, c, server, is.Control, stateOf(first))
	}
	switch {
	case err != nil && joining:
		return "", err
	case err != nil:
		if at := lastFolder(first, addressKey(server)); at != "" {
			return at, nil
		}
		if unmarked {
			return first, nil
		}
		return "", errors.New("control at " + addressKey(server) + " did not say which control it is, and this machine has joined none at that address. " +
			"Start the runner again once control answers, or join it with agentbus join. " + chosenFolder)
	}
	root := first + "-" + strings.TrimPrefix(is.Control, "ctl_")
	if its {
		root = first
	}
	if !joining && !signedIn(stateOf(root)) {
		return "", errNotJoinedHere
	}
	return root, nil
}

// lastFolder is the folder, first or one beside it, whose runner was the last to
// reach a control at address. "" for none.
func lastFolder(first, address string) string {
	roots := []string{first}
	beside, _ := os.ReadDir(filepath.Dir(first))
	for _, e := range beside {
		if id, ok := strings.CutPrefix(e.Name(), filepath.Base(first)+"-"); ok && jobs.ControlShape.MatchString("ctl_"+id) {
			roots = append(roots, filepath.Join(filepath.Dir(first), e.Name()))
		}
	}
	at, last := "", time.Time{}
	for _, root := range roots {
		m, ok := readMark(stateOf(root))
		if when, here := m.Reached[address]; ok && here && signedIn(stateOf(root)) && (at == "" || when.After(last)) {
			at, last = root, when
		}
	}
	return at
}
