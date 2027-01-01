package queue

// Who may change a machine is asked once, here (mayChangeTx), in the transaction that
// writes the change: a machine changes hands when it joins again, so an answer the API's
// door read before may be over by then. Every write a caller asks for on a machine is the
// body of changeMachine, and a join asks by mayTakeTx. TestEveryWriteOfAMachineAsks finds
// a write that does neither.

import (
	"database/sql"
	"errors"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// ErrMachineRefused: the caller may not do that to the machine, as it is when the write
// runs: it is another key's, or a line refuses the act. The API's door says which.
var ErrMachineRefused = errors.New("queue: the caller may not change the machine")

// changeMachine runs write, which changes machine as action of the vocabulary, for by, in
// one transaction with the check that by still may: it is live (askerLive) and the machine
// is its to change (mayChangeTx). row is the runners row that stands for the machine. It
// answers a KeyEnded, ErrMachineRefused or ErrNotFound, and then writes nothing. A nil by
// is AgentBus itself, which always may.
func (q *Queue) changeMachine(team, machine, action string, by *By, write func(tx *sql.Tx, row string) error) error {
	return q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		if by != nil {
			chain, err := chainFor(tx, team, by.ref())
			if err != nil {
				return err
			}
			known, may, err := mayChangeTx(tx, team, chain, action, ids.MachineID(machine))
			switch {
			case err != nil:
				return err
			case !known:
				return ErrNotFound
			case !may:
				return ErrMachineRefused
			}
		}
		row, err := machineRowTx(tx, team, machine)
		if err != nil {
			return err
		}
		return write(tx, row)
	})
}

// mayChangeTx says whether control knows machine, a removed one too, and whether who acts
// by chain may do action to it: whose it is now (machineMade), and then the lines.
func mayChangeTx(tx *sql.Tx, team string, chain []policy.Link, action string, machine ids.MachineID) (known, may bool, err error) {
	made, keys, err := machineMade(tx, team, machine)
	if err != nil || made == nil {
		return false, false, err
	}
	return true, policy.Decide(chain, policy.Ask{Action: action, On: policy.Named(policy.Machine, string(machine)), Made: made, Keys: keys}).Allow, nil
}

// mayTakeTx says key may let in the machine that calls itself machine: a new one, or
// one that is key's to change, by key's lines as they are now.
func mayTakeTx(tx *sql.Tx, team, key string, machine ids.MachineID) (bool, error) {
	chain, err := chainOf(tx, team, key)
	if err != nil {
		return false, err
	}
	known, may, err := mayChangeTx(tx, team, chain, "approveMachine", machine)
	return err == nil && (!known || may), err
}
