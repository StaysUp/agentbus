package gateway

// What a model call waited for before the gateway sent it on (#1033): the
// call's steps on its model.requested, and its time in the service log's
// request line (prepare_ms).

import (
	"context"
	"net/http"
	"sync/atomic"
)

// Meter counts the reads of control's record made for one call's preparing,
// and their bytes. The gateway puts one in the context it hands its
// rewriter (ContextRewriter); a runner's reader of control adds each read it
// makes under that context (MeterOf). It is safe for concurrent use.
type Meter struct{ reads, bytes atomic.Int64 }

// Read counts one read of n bytes.
func (m *Meter) Read(n int64) {
	m.reads.Add(1)
	m.bytes.Add(n)
}

// Add counts reads reads of bytes bytes in all, as of a build a call
// waited for (replay's shared build).
func (m *Meter) Add(reads, bytes int64) {
	m.reads.Add(reads)
	m.bytes.Add(bytes)
}

// Reads is the reads counted and their bytes.
func (m *Meter) Reads() (reads, bytes int64) { return m.reads.Load(), m.bytes.Load() }

type meterKey struct{}

// WithMeter is ctx carrying m.
func WithMeter(ctx context.Context, m *Meter) context.Context {
	return context.WithValue(ctx, meterKey{}, m)
}

// MeterOf is the Meter ctx carries, or nil.
func MeterOf(ctx context.Context) *Meter {
	m, _ := ctx.Value(meterKey{}).(*Meter)
	return m
}

// Prepared is how long the gateway took with a model call before it sent it
// on, for the service log's request line. Set says it was sent on: a call
// refused or left before that has none.
type Prepared struct {
	Set bool
	MS  int64
}

type preparedKey struct{}

// NotePrepared is r with a Prepared the gateway fills for a model call it
// sends on, and that Prepared.
func NotePrepared(r *http.Request) (*http.Request, *Prepared) {
	p := &Prepared{}
	return r.WithContext(context.WithValue(r.Context(), preparedKey{}, p)), p
}

// notePrepared fills r's Prepared, if it has one.
func notePrepared(r *http.Request, ms int64) {
	if p, ok := r.Context().Value(preparedKey{}).(*Prepared); ok {
		p.Set, p.MS = true, max(0, ms)
	}
}
