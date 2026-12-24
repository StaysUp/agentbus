package queue

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// The queue's one write connection goes to its callers in the order they
// asked for it. database/sql alone gives a freed connection to a random
// waiter, so under load a runner's take or start could lose every draw to
// takes that came back at once (CI run 49503855349, 2026-12-15). Here a
// transaction holds the connection while callers line up one by one, by
// every way the queue reaches it (a transaction, Exec, QueryRow, Query);
// once it lets go they run in the order they came.
func TestWriterServesCallersInOrder(t *testing.T) {
	q := keysQueue(t)
	if _, err := q.db.Exec(`CREATE TABLE served(n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	waitsBefore := q.db.db.Stats().WaitCount
	release, holding := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- q.tx(func(*sql.Tx) error {
			close(holding)
			<-release
			return nil
		})
	}()
	testwait.Recv(t, "the held transaction", holding)
	ways := []func(n int) error{
		func(n int) error {
			return q.tx(func(tx *sql.Tx) error { _, err := tx.Exec(`INSERT INTO served(n) VALUES(?)`, n); return err })
		},
		func(n int) error { _, err := q.db.Exec(`INSERT INTO served(n) VALUES(?)`, n); return err },
		func(n int) error {
			var got int
			return q.db.QueryRow(`INSERT INTO served(n) VALUES(?) RETURNING n`, n).Scan(&got)
		},
		func(n int) error {
			rows, err := q.db.Query(`INSERT INTO served(n) VALUES(?) RETURNING n`, n)
			if err != nil {
				return err
			}
			for rows.Next() {
			}
			return closeRows(rows)
		},
	}
	const callers = 12
	done := make(chan error, callers)
	for n := range callers {
		go func() { done <- ways[n%len(ways)](n) }()
		// Caller n waits before the next one asks: the first in the pool,
		// every later one at the gate.
		testwait.Until(t, fmt.Sprintf("caller %d in line", n), func() bool {
			return int(q.db.db.Stats().WaitCount-waitsBefore)+q.db.gate.queued() == n+1
		})
	}
	close(release)
	if err := testwait.Recv(t, "the held transaction's end", held); err != nil {
		t.Fatal(err)
	}
	for range callers {
		if err := testwait.Recv(t, "a caller", done); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := q.db.Query(`SELECT n FROM served ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	var order []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		order = append(order, n)
	}
	if err := closeRows(rows); err != nil {
		t.Fatal(err)
	}
	for i, n := range order {
		if n != i {
			t.Fatalf("callers ran in the order %v, want the order they asked in", order)
		}
	}
	if len(order) != callers {
		t.Fatalf("%d callers ran, want %d", len(order), callers)
	}
}
