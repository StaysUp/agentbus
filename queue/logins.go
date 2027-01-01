package queue

// A machine signing in (agentbus login) and a machine removed. A sign-in is a
// row of logins until the person decides it: no runner row exists for it, so
// nothing of it is listed, routed to or trusted. Approving it makes the
// runner, with the token the machine was given when it asked, so the machine
// holds a working token only from the moment it was approved. Removing a
// runner marks it removed: its token stops working and it leaves the list,
// and its jobs, attempts and sessions stay as they were.

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/policy"
)

const loginsSchema = `
CREATE TABLE IF NOT EXISTS logins (
	id         TEXT PRIMARY KEY,
	team       TEXT NOT NULL REFERENCES teams(id),
	code       TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	name       TEXT NOT NULL,
	labels     TEXT NOT NULL,
	capacity   INTEGER NOT NULL,
	caps       TEXT,
	created    INTEGER NOT NULL,
	expires    INTEGER NOT NULL,
	state      TEXT NOT NULL,
	runner     TEXT,
	decided    INTEGER
);
CREATE INDEX IF NOT EXISTS logins_pending ON logins(expires) WHERE state = 'pending';
`

// The states of a sign-in.
const (
	LoginPending  = "pending"
	LoginApproved = "approved"
	LoginRefused  = "refused"
	// LoginWithdrawn: the machine stopped waiting (DELETE
	// /api/v0/runner/login, as agentbus join does on Ctrl-C).
	LoginWithdrawn = "withdrawn"
	// LoginExpired is a pending sign-in past its expiry. A pending row reads
	// as expired once its time is past, and control's sweep stores it so
	// (ExpireLogins), which is when the record is told (due.go).
	LoginExpired = "expired"
)

// LoginTTL is how long a sign-in waits for the person.
const LoginTTL = 15 * time.Minute

// MaxPendingLogins bounds the sign-ins waiting at once, so a caller who may
// ask (anyone who reaches control) cannot fill the Machines page.
const MaxPendingLogins = 20

var (
	// ErrTooManyLogins: MaxPendingLogins are waiting.
	ErrTooManyLogins = errors.New("queue: too many sign-ins waiting")
	// ErrWrongCode: the code is not the one the machine shows.
	ErrWrongCode = errors.New("queue: the code does not match")
	// ErrRunnerOnline: an online runner is not removed.
	ErrRunnerOnline = errors.New("queue: the runner is online")
	// ErrMayNotApprove: the maker of a join code may approve no machine now.
	ErrMayNotApprove = errors.New("queue: the code's maker may not approve a machine")
	// ErrMachineKnown: control knows the machine, and the code was not made
	// for it.
	ErrMachineKnown = errors.New("queue: the machine is no new one")
	// ErrOtherMachine: the code was made for another machine.
	ErrOtherMachine = errors.New("queue: the code is another machine's")
)

// Login is one machine's sign-in.
type Login struct {
	ID      string
	Team    string
	Name    string
	Labels  []string
	Caps    *Capabilities
	Created time.Time
	Expires time.Time
	// State is LoginPending, LoginApproved, LoginRefused or LoginExpired.
	State string
	// Runner is the runner approval made.
	Runner string
}

// StartLogin keeps a machine's sign-in until the person decides it. code is
// what the machine shows, and tokenHash the hash of the runner token the
// machine holds; neither is read back by a list.
func (q *Queue) StartLogin(team, name string, labels []string, tokenHash, code string, caps *Capabilities) (Login, error) {
	now := q.now().UTC()
	l := newLogin(team, name, labels, caps, now)
	err := q.tx(func(tx *sql.Tx) error {
		// A withdrawn sign-in counts until its expiry, as if it still
		// waited: so a caller who may ask, anyone who reaches control, asks
		// at most MaxPendingLogins times in LoginTTL, and puts no more than
		// that in the record (runner.asked, runner.declined).
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM logins WHERE team = ? AND state IN (?, ?) AND expires > ?`,
			team, LoginPending, LoginWithdrawn, nanos(now)).Scan(&n); err != nil {
			return fmt.Errorf("queue: read sign-ins: %w", err)
		}
		if n >= MaxPendingLogins {
			return ErrTooManyLogins
		}
		return keepLoginTx(tx, l, tokenHash, code, nil)
	})
	if err == nil {
		q.tell()
	}
	return l, err
}

// newLogin is a machine's sign-in that waits, asked at now.
func newLogin(team, name string, labels []string, caps *Capabilities, now time.Time) Login {
	if labels == nil {
		labels = []string{}
	}
	return Login{ID: NewID("lgn_"), Team: team, Name: name, Labels: labels, Caps: caps,
		Created: now, Expires: now.Add(LoginTTL), State: LoginPending}
}

// keepLoginTx writes l's row. actor is who made the code it joins with, as the
// record's by; none for one that waits for the person.
func keepLoginTx(tx *sql.Tx, l Login, tokenHash, code string, actor json.RawMessage) error {
	lb, _ := json.Marshal(l.Labels)
	var cb any
	if l.Caps != nil {
		b, _ := json.Marshal(l.Caps)
		cb = string(b)
	}
	if _, err := tx.Exec(`INSERT INTO logins(id, team, code, token_hash, name, labels, capacity, caps, created, expires, state, actor)
		VALUES(?,?,?,?,?,?,0,?,?,?,?,?)`, l.ID, l.Team, code, tokenHash, l.Name, string(lb), cb,
		nanos(l.Created), nanos(l.Expires), l.State, string(actor)); err != nil {
		return fmt.Errorf("queue: keep sign-in: %w", err)
	}
	return nil
}

// JoinLogin lets a machine in at once, by a code that by made ahead: its
// sign-in and its approval, in one transaction, so nothing of it ever waits.
// by must be live and may approve a machine now (mayApproveTx). only is the
// machine the code was made for: the request must name it (ErrOtherMachine).
// With no only, a machine control has known is refused (ErrMachineKnown): the
// machine is what caps names, nobody sees it before it is in, and the row and
// the sessions of the one it names would be its own. actor is by, as the
// record's by.
func (q *Queue) JoinLogin(team, name string, labels []string, tokenHash string, caps Capabilities, by *By, only string, actor json.RawMessage) (Login, Runner, error) {
	now := q.now().UTC()
	l := newLogin(team, name, labels, &caps, now)
	var rn Runner
	err := q.tx(func(tx *sql.Tx) error {
		key, err := q.mayApproveTx(tx, team, by)
		if err != nil {
			return err
		}
		if only != "" && only != caps.Machine {
			return ErrOtherMachine
		}
		if only == "" {
			known, err := machineKnown(tx, team, caps.Machine)
			if err != nil {
				return err
			}
			if known {
				return ErrMachineKnown
			}
		}
		if err := keepLoginTx(tx, l, tokenHash, "", actor); err != nil {
			return err
		}
		rn, err = letInTx(tx, team, l.ID, l, tokenHash, key, now)
		return err
	})
	if err != nil {
		return Login{}, Runner{}, err
	}
	l.State, l.Runner = LoginApproved, rn.ID
	q.tell()
	return l, rn, nil
}

// mayApproveTx is the key by acts with, which may approve a machine as it is now: ErrMakerRevoked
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

// MachineKnown says control has a runner's row of machine, a removed one
// included: its sessions are the machine's still.
func (q *Queue) MachineKnown(team, machine string) (bool, error) {
	return machineKnown(q.rd, team, machine)
}

func machineKnown(db rowReader, team, machine string) (bool, error) {
	var known bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM runners WHERE team = ? AND `+machineCol+` = ?)`, team, machine).Scan(&known); err != nil {
		return false, fmt.Errorf("queue: read runners: %w", err)
	}
	return known, nil
}

// WithdrawLogin ends the waiting sign-in of the token a machine was given:
// the machine stopped waiting. It answers ErrNotFound for no such sign-in and
// ErrBadState for one decided or expired.
func (q *Queue) WithdrawLogin(tokenHash string) error {
	err := q.tx(func(tx *sql.Tx) error {
		var id, state string
		var expires int64
		err := tx.QueryRow(`SELECT id, state, expires FROM logins WHERE token_hash = ?`, tokenHash).Scan(&id, &state, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read sign-in: %w", err)
		}
		now := q.now()
		if state != LoginPending || !now.Before(fromNanos(expires)) {
			return ErrBadState
		}
		if _, err := tx.Exec(`UPDATE logins SET state = ?, decided = ? WHERE id = ?`, LoginWithdrawn, nanos(now), id); err != nil {
			return fmt.Errorf("queue: write sign-in: %w", err)
		}
		return nil
	})
	if err == nil {
		q.tell()
	}
	return err
}

// ExpireLogins stores each sign-in that waited past its expiry as expired,
// decided at its expiry, and says how many. Control's sweep calls it, so
// the record is told (runner.declined) without anyone asking.
func (q *Queue) ExpireLogins() (int, error) {
	res, err := q.db.Exec(`UPDATE logins SET state = ?, decided = expires WHERE state = ? AND expires <= ?`,
		LoginExpired, LoginPending, nanos(q.now()))
	if err != nil {
		return 0, fmt.Errorf("queue: expire sign-ins: %w", err)
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		q.tell()
	}
	return int(n), nil
}

const loginCols = `id, team, name, labels, caps, created, expires, state, COALESCE(runner, '')`

func (q *Queue) scanLogin(s scanner) (Login, error) {
	var l Login
	var labels string
	var caps sql.NullString
	var created, expires int64
	if err := s.Scan(&l.ID, &l.Team, &l.Name, &labels, &caps, &created, &expires, &l.State, &l.Runner); err != nil {
		return l, err
	}
	_ = json.Unmarshal([]byte(labels), &l.Labels)
	if caps.Valid {
		var c Capabilities
		if json.Unmarshal([]byte(caps.String), &c) == nil {
			l.Caps = &c
		}
	}
	l.Created, l.Expires = fromNanos(created), fromNanos(expires)
	if l.State == LoginPending && !q.now().Before(l.Expires) {
		l.State = LoginExpired
	}
	return l, nil
}

// LoginByToken is the sign-in of the token a machine was given.
func (q *Queue) LoginByToken(tokenHash string) (Login, error) {
	l, err := q.scanLogin(q.db.QueryRow(`SELECT `+loginCols+` FROM logins WHERE token_hash = ?`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, fmt.Errorf("queue: read sign-in: %w", err)
	}
	return l, nil
}

// PendingLogins is every sign-in of team still waiting, oldest first.
func (q *Queue) PendingLogins(team string) ([]Login, error) {
	rows, err := q.db.Query(`SELECT `+loginCols+` FROM logins WHERE team = ? AND state = ? AND expires > ? ORDER BY created, id`,
		team, LoginPending, nanos(q.now()))
	if err != nil {
		return nil, fmt.Errorf("queue: read sign-ins: %w", err)
	}
	defer rows.Close()
	out := []Login{}
	for rows.Next() {
		l, err := q.scanLogin(rows)
		if err != nil {
			return nil, fmt.Errorf("queue: read sign-ins: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ApproveLogin makes the runner of a waiting sign-in, when code is the one
// its machine shows. It answers ErrNotFound for no such sign-in of team,
// ErrBadState for one decided or expired, and ErrWrongCode.
func (q *Queue) ApproveLogin(team, id, code string) (Runner, error) {
	return q.ApproveLoginBy(team, id, code, nil)
}

// ApproveLoginBy is ApproveLogin asked by by:
// checked in the same transaction as the approval, so a caller of whom a key
// was revoked first gets ErrTreeRevoked and approves nothing.
func (q *Queue) ApproveLoginBy(team, id, code string, by *By) (Runner, error) {
	var rn Runner
	err := q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		l, want, hash, err := q.pendingLogin(tx, team, id)
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) != 1 {
			return ErrWrongCode
		}
		key, err := actingKey(tx, team, by.ref())
		if err != nil {
			return err
		}
		rn, err = letInTx(tx, team, id, l, hash, key, q.now().UTC())
		return err
	})
	if err == nil {
		q.tell()
	}
	return rn, err
}

// letInTx makes the runner of sign-in id, l, whose token's hash is hash, and
// marks the sign-in approved. key is the one it is born with (Runner.Key).
func letInTx(tx *sql.Tx, team, id string, l Login, hash, key string, now time.Time) (Runner, error) {
	// Its turns at once is its machine's default until someone sets it.
	rn := Runner{ID: NewID("run_"), Team: team, Name: l.Name, Labels: l.Labels, Capacity: turnsAtOnce(sql.NullInt64{}, l.Caps), Created: now, Seen: now, Caps: l.Caps}
	lb, _ := json.Marshal(l.Labels)
	var cb any
	if l.Caps != nil {
		b, _ := json.Marshal(l.Caps)
		cb = string(b)
	}
	if _, err := tx.Exec(`INSERT INTO runners(id, team, name, labels, capacity, token_hash, created, seen, caps, key) VALUES(?,?,?,?,0,?,?,?,?,?)`,
		rn.ID, team, l.Name, string(lb), hash, nanos(now), nanos(now), cb, key); err != nil {
		return Runner{}, fmt.Errorf("queue: register runner: %w", err)
	}
	if _, err := tx.Exec(`UPDATE logins SET state = ?, runner = ?, decided = ? WHERE id = ?`, LoginApproved, rn.ID, nanos(now), id); err != nil {
		return Runner{}, fmt.Errorf("queue: write sign-in: %w", err)
	}
	// The person approved this sign-in as its machine (the pending list
	// names it): a machine that had a sign-in moves to this one.
	stranded := 0
	if l.Caps != nil {
		var err error
		if stranded, err = adoptMachineTx(tx, team, rn.ID, l.Caps.Machine, nanos(now)); err != nil {
			return Runner{}, err
		}
	}
	rn, err := scanRunner(tx.QueryRow(`SELECT `+runnerCols+` FROM runners WHERE id = ?`, rn.ID))
	if err != nil {
		return Runner{}, fmt.Errorf("queue: read runner: %w", err)
	}
	rn.Stranded = stranded
	return rn, nil
}

// RefuseLogin refuses a waiting sign-in: its token never becomes a runner's.
func (q *Queue) RefuseLogin(team, id string) error {
	return q.RefuseLoginBy(team, id, nil)
}

// RefuseLoginBy is RefuseLogin asked by by:
// checked in the same transaction as the refusal, so a caller of whom a key was
// revoked first gets ErrTreeRevoked and refuses nothing.
func (q *Queue) RefuseLoginBy(team, id string, by *By) error {
	err := q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		if _, _, _, err := q.pendingLogin(tx, team, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE logins SET state = ?, decided = ? WHERE id = ?`, LoginRefused, nanos(q.now()), id); err != nil {
			return fmt.Errorf("queue: write sign-in: %w", err)
		}
		return nil
	})
	if err == nil {
		q.tell()
	}
	return err
}

// pendingLogin reads a sign-in of team that is still waiting, with its code
// and its token's hash.
func (q *Queue) pendingLogin(tx *sql.Tx, team, id string) (Login, string, string, error) {
	var code, hash string
	var l Login
	var labels string
	var caps sql.NullString
	var expires int64
	err := tx.QueryRow(`SELECT name, labels, caps, expires, state, code, token_hash FROM logins WHERE id = ? AND team = ?`, id, team).
		Scan(&l.Name, &labels, &caps, &expires, &l.State, &code, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return l, "", "", ErrNotFound
	}
	if err != nil {
		return l, "", "", fmt.Errorf("queue: read sign-in: %w", err)
	}
	if l.State != LoginPending || !q.now().Before(fromNanos(expires)) {
		return l, "", "", ErrBadState
	}
	_ = json.Unmarshal([]byte(labels), &l.Labels)
	if caps.Valid {
		var c Capabilities
		if json.Unmarshal([]byte(caps.String), &c) == nil {
			l.Caps = &c
		}
	}
	return l, code, hash, nil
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
