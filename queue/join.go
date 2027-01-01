package queue

// A machine joins (agentbus join), and a machine is removed. A machine joins
// with a code made ahead (jobs.Server.NewJoinCode): whoever made it let the
// machine in, and there is no other way in and nothing that waits. Removing a
// runner marks it removed: its token stops working and it leaves the list, and
// its jobs, attempts and sessions stay as they were.
//
// Before 0.8.1 a machine could ask with no code and wait for a person to approve
// it. Those requests are in a table named logins, which nothing reads or writes
// now. It is kept in a data folder that has it.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

var (
	// ErrRunnerOnline: an online runner is not removed.
	ErrRunnerOnline = errors.New("queue: the runner is online")
	// ErrMayNotApprove: the maker of a join code may let no machine in now, or
	// not the one it made the code for.
	ErrMayNotApprove = errors.New("queue: the code's maker may not approve a machine")
	// ErrMachineTaken: a code made for no machine does not let in one by that
	// id: one is joined now, or was removed and is not the maker's. It is one
	// error for both, so nobody is told which.
	ErrMachineTaken = errors.New("queue: the code lets in no machine by that id")
	// ErrOtherMachine: the code was made for another machine.
	ErrOtherMachine = errors.New("queue: the code is another machine's")
)

// Join is a machine that joins with a code.
type Join struct {
	Name      string
	Labels    []string
	TokenHash string // of the runner's token it gets
	// Caps is what it says of itself: Machine names it.
	Caps Capabilities
	// By made the code. It must be live and may approve a machine now
	// (mayApproveTx). Actor is By, as the record's by.
	By    *By
	Actor json.RawMessage
	// Only is the machine the code was made for: Caps must name it
	// (ErrOtherMachine), and it must be By's to change still (mayTakeTx). With
	// none, the machine must be new to control, or removed and By's to change
	// (ErrMachineTaken): what Caps names is only what the caller says it is, and
	// the sessions of the machine it names become its own.
	Only string
	// Server is the address the machine reached control at (ServerOK), "" for
	// none.
	Server string
}

// Join lets j in: its runner, made in one transaction with the check of who let
// it in, and with what the record is owed of it (runner.named, due.go).
func (q *Queue) Join(team string, j Join) (Runner, error) {
	now := q.now().UTC()
	if j.Labels == nil {
		j.Labels = []string{}
	}
	var rn Runner
	err := q.tx(func(tx *sql.Tx) error {
		key, err := q.mayApproveTx(tx, team, j.By)
		if err != nil {
			return err
		}
		if j.Only != "" && j.Only != j.Caps.Machine {
			return ErrOtherMachine
		}
		may, err := mayTakeTx(tx, team, key, ids.MachineID(j.Caps.Machine))
		if err != nil {
			return err
		}
		if j.Only != "" && !may {
			return ErrMayNotApprove
		}
		if j.Only == "" {
			// One that is joined stays as it is, whoever made the code.
			_, err := machineRowTx(tx, team, j.Caps.Machine)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			if err == nil || !may {
				return ErrMachineTaken
			}
		}
		labels, _ := json.Marshal(j.Labels)
		caps, _ := json.Marshal(j.Caps)
		id := NewID("run_")
		// It is seen once its runner asks for work: a join is no such ask (Never).
		// Its turns at once is its machine's default until someone sets it.
		if _, err := tx.Exec(`INSERT INTO runners(id, team, name, labels, capacity, token_hash, created, seen, caps, key, actor, server, named, named_due)
			VALUES(?,?,?,?,0,?,?,0,?,?,?,?,?,`+nextDue+`)`,
			id, team, j.Name, string(labels), j.TokenHash, nanos(now), string(caps), key, string(j.Actor), j.Server, nanos(now)); err != nil {
			return fmt.Errorf("queue: register runner: %w", err)
		}
		// A machine that had a sign-in moves to this one.
		stranded, err := adoptMachineTx(tx, team, id, j.Caps.Machine, nanos(now))
		if err != nil {
			return err
		}
		if rn, err = scanRunner(tx.QueryRow(`SELECT `+runnerCols+` FROM runners WHERE id = ?`, id)); err != nil {
			return fmt.Errorf("queue: read runner: %w", err)
		}
		rn.Stranded = stranded
		return nil
	})
	if err != nil {
		return Runner{}, err
	}
	q.tell()
	return rn, nil
}

// mayApproveTx is the key by acts with, which may let a machine in as it is now: ErrMakerRevoked
// when the key, or one above it, has ended, and ErrMayNotApprove when a line of
// one refuses it.
func (q *Queue) mayApproveTx(tx *sql.Tx, team string, by *By) (string, error) {
	key, err := q.makerOf(tx, team, by)
	if err != nil {
		return "", err
	}
	chain, err := chainOf(tx, team, key)
	if err != nil {
		return "", err
	}
	if !policy.Decide(chain, policy.Ask{Action: "approveMachine"}).Allow {
		return "", ErrMayNotApprove
	}
	return key, nil
}

// mayTakeTx says key may let in the machine that calls itself machine: a new one, or
// one that is key's to change (machineMade), by key's lines as they are now.
func mayTakeTx(tx *sql.Tx, team, key string, machine ids.MachineID) (bool, error) {
	made, err := machineMade(tx, team, machine)
	if err != nil || made == nil {
		return err == nil, err
	}
	chain, err := chainOf(tx, team, key)
	if err != nil {
		return false, err
	}
	return policy.Decide(chain, policy.Ask{Action: "approveMachine", On: policy.Named(policy.Machine, string(machine)), Made: made}).Allow, nil
}

// MachineKnown says control has a runner's row of machine, a removed one
// included: its sessions are the machine's still.
func (q *Queue) MachineKnown(team, machine string) (bool, error) {
	var known bool
	if err := q.rd.QueryRow(`SELECT EXISTS (SELECT 1 FROM runners WHERE team = ? AND `+machineCol+` = ?)`, team, machine).Scan(&known); err != nil {
		return false, fmt.Errorf("queue: read runners: %w", err)
	}
	return known, nil
}

// RemoveRunner removes machine of team (its id, con_ and 16 hex digits) when
// it is offline: every live row of it is marked removed, so its tokens stop
// working at once and it is no longer listed. Its jobs, attempts and sessions
// stay, but its sessions take no more work: their queued turns and reviews end
// with why (removed.go). It answers ErrNotFound for no such machine (or one
// removed already, or any other shape of id, a runner row's own id among them)
// and ErrRunnerOnline when a row of it was seen within RunnerFresh.
func (q *Queue) RemoveRunner(team, machine string) error {
	return q.RemoveRunnerBy(team, machine, nil)
}

// RemoveRunnerBy is RemoveRunner asked by by:
// checked in the same transaction as the removal, so a caller of whom a key was
// revoked first gets ErrTreeRevoked and removes nothing.
func (q *Queue) RemoveRunnerBy(team, machine string, by *By) error {
	return q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		if _, err := machineRowTx(tx, team, machine); err != nil {
			return err
		}
		now := q.now()
		var online int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM runners WHERE team = ? AND removed IS NULL AND `+machineCol+` = ? AND seen >= ?`,
			team, machine, nanos(now.Add(-RunnerFresh))).Scan(&online); err != nil {
			return fmt.Errorf("queue: read runner: %w", err)
		}
		if online > 0 {
			return ErrRunnerOnline
		}
		if _, err := tx.Exec(`UPDATE runners SET removed = ? WHERE team = ? AND removed IS NULL AND `+machineCol+` = ?`, nanos(now), team, machine); err != nil {
			return fmt.Errorf("queue: remove runner: %w", err)
		}
		return endRemovedTx(tx, now)
	})
}
