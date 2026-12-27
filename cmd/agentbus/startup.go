package main

import (
	"sync"
	"time"

	"github.com/staysup/agentbus/store"
)

// startClock times the steps of a start, so the service log says where a
// slow start spent its time (0.7.0: on 12-08 up took 35 s before it
// listened, with nothing logged between the process start and service.start).
// A step's line is fixed wording: its name from a fixed list in start, and
// its milliseconds. No path, no header and no error text goes in one.
//
// The log opens only after the store, the queue and the migrations, which
// are the steps most likely to be slow, so the steps before it wait here and
// go to the log once it opens (to). Each line says how long the step took,
// so its own time in the log does not matter.
type startClock struct {
	mu    sync.Mutex
	now   func() time.Time
	last  time.Time
	held  []startStep
	logf  func(string, ...any)
	begin time.Time
}

type startStep struct {
	name string
	took time.Duration
}

func newStartClock(now func() time.Time) *startClock {
	t := now()
	return &startClock{now: now, last: t, begin: t}
}

// step ends the step named name: the time since the last step ended, never
// below zero (a wall clock set back during the start reads as no time).
func (c *startClock) step(name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.now()
	c.add(startStep{name, max(0, t.Sub(c.last))})
	c.last = t
}

// store adds the store's own steps of its open (store.Store.OpenSteps), as
// parts of the step that opened it: they are not counted again in total.
func (c *startClock) store(steps []store.OpenStep) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range steps {
		c.add(startStep{"store." + s.Name, s.Took})
	}
}

func (c *startClock) add(s startStep) {
	if c.logf == nil {
		c.held = append(c.held, s)
		return
	}
	c.write(s)
}

func (c *startClock) write(s startStep) {
	c.logf("startup.step step=%s ms=%d", s.name, s.took.Milliseconds())
}

// to sends the steps held so far to logf, and every later one as it ends.
func (c *startClock) to(logf func(string, ...any)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logf = logf
	for _, s := range c.held {
		c.write(s)
	}
	c.held = nil
}

// done logs the whole start, from the clock's making to now, never below
// zero.
func (c *startClock) done() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logf != nil {
		c.logf("startup.done ms=%d", max(0, c.now().Sub(c.begin)).Milliseconds())
	}
}
