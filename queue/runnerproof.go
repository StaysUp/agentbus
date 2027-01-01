package queue

import (
	"crypto/subtle"
	"fmt"
)

// RunnerProof is what shows that a runner's token is held, to the control whose id is
// control and to no other: a hash of both. tokenHash is the token's (HashToken), which
// is what control keeps.
func RunnerProof(control, tokenHash string) string {
	return HashToken("agentbus runner proof\x00" + control + "\x00" + tokenHash)
}

// Proves says proof (RunnerProof) is of the token of a runner that control, this one,
// let in, a removed one's too.
func (q *Queue) Proves(team, control, proof string) (bool, error) {
	rows, err := q.rd.Query(`SELECT token_hash FROM runners WHERE team = ?`, team)
	if err != nil {
		return false, fmt.Errorf("queue: read runners: %w", err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return false, fmt.Errorf("queue: read runners: %w", err)
		}
		found = subtle.ConstantTimeCompare([]byte(RunnerProof(control, hash)), []byte(proof)) == 1 || found
	}
	return found, rows.Err()
}
