package credentials

import (
	"errors"
	"time"

	"github.com/staysup/agentbus/clock"
)

// Trial is a store of one secret not kept yet: its value came with a request
// that is to keep it only if the service it is for takes it. It is in memory
// alone, a call takes it as it takes a kept one, and Files.Set keeps it at the
// version it was tried at (Write.Version).
type Trial struct {
	name    Name
	value   Value
	version string
	at      time.Time
}

// errTrial: a trial is changed by no one.
var errTrial = errors.New("credentials: a trial holds one value and takes no change")

// Try is a trial of v as name's secret.
func Try(name Name, v Value) (*Trial, error) {
	if !name.ok() {
		return nil, ErrBadName
	}
	if v.s == "" {
		return nil, ErrBadValue
	}
	version, err := newVersion()
	if err != nil {
		return nil, errors.New("credentials: the secret could not be tried")
	}
	return &Trial{name: name, value: v, version: version, at: clock.Now().UTC()}, nil
}

// Status is name's status: set, for the trial's own.
func (t *Trial) Status(name Name) (Status, error) {
	if name != t.name {
		return Status{Name: name}, nil
	}
	return Status{Name: name, Set: true, SetAt: t.at, Source: SourceControl, Version: t.version}, nil
}

// List is the one status.
func (t *Trial) List() ([]Status, error) {
	s, err := t.Status(t.name)
	return []Status{s}, err
}

// Use puts the value on a call, as Files.Use does.
func (t *Trial) Use(name Name, into Sink) error {
	c, err := callOf(into)
	if err != nil {
		return err
	}
	if name != t.name || c.Version != "" && c.Version != t.version {
		return notSent(&Missing{Why: NotBound})
	}
	return c.send(t.value.s)
}

func (*Trial) Set(Name, Value, Write) (Status, error) { return Status{}, errTrial }
func (*Trial) Remove(Name, Write) error               { return errTrial }
