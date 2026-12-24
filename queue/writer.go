package queue

// The queue's one write connection, handed out first come, first served.
//
// Every write and every transaction of the queue holds its one connection
// (Open: SetMaxOpenConns(1)). database/sql hands a freed connection to a
// random waiter (connRequestSet.TakeRandom, Go 1.23 on), so a waiter could
// lose every draw: a runner's start or take waited behind takes that each
// came back for the next draw at once, with no bound on how long (CI run
// 49503855349, 2026-12-15: a job never taken in 34 minutes while the
// runner's take loops kept the connection busy). Here every call to the
// connection queues in order first, so only the call at the head waits in
// database/sql's pool, alone: a call waits for the calls that came before
// it, and no others.
//
// Prior art: a single-writer SQLite server puts its writes in one queue,
// served in order.

import (
	"database/sql"
	"sync"
)

// writer is the queue's write connection. Each call takes its turn at the
// gate and lets go of it when it returns, by then holding the connection or
// done with it. A row not yet scanned, rows not yet closed and a transaction
// not yet ended keep the connection; the next call in line waits for it in
// the pool, the only one waiting there.
type writer struct {
	db   *sql.DB
	gate fifo
}

func (w *writer) Exec(query string, args ...any) (sql.Result, error) {
	w.gate.lock()
	defer w.gate.unlock()
	return w.db.Exec(query, args...)
}

func (w *writer) Query(query string, args ...any) (*sql.Rows, error) {
	w.gate.lock()
	defer w.gate.unlock()
	return w.db.Query(query, args...)
}

func (w *writer) QueryRow(query string, args ...any) *sql.Row {
	w.gate.lock()
	defer w.gate.unlock()
	return w.db.QueryRow(query, args...)
}

func (w *writer) Begin() (*sql.Tx, error) {
	w.gate.lock()
	defer w.gate.unlock()
	return w.db.Begin()
}

// Prepare prepares a statement on the connection. Never call it inside a
// transaction: it waits for the connection the transaction holds.
func (w *writer) Prepare(query string) (*sql.Stmt, error) {
	w.gate.lock()
	defer w.gate.unlock()
	return w.db.Prepare(query)
}

func (w *writer) Close() error { return w.db.Close() }

// fifo is a lock granted in the order it was asked for. sync.Mutex is not:
// a goroutine that just let go may take it again before one that waits.
type fifo struct {
	mu      sync.Mutex
	held    bool
	waiting []chan struct{}
}

func (f *fifo) lock() {
	f.mu.Lock()
	if !f.held {
		f.held = true
		f.mu.Unlock()
		return
	}
	c := make(chan struct{})
	f.waiting = append(f.waiting, c)
	f.mu.Unlock()
	<-c // the lock is ours: unlock handed it over without letting go
}

func (f *fifo) unlock() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.waiting) == 0 {
		f.held = false
		return
	}
	c := f.waiting[0]
	f.waiting[0] = nil
	f.waiting = f.waiting[1:]
	close(c)
}

// queued is how many calls wait at the gate now.
func (f *fifo) queued() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.waiting)
}
