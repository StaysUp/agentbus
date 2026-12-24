//go:build !darwin && !linux

package proctag

import "syscall"

// list cannot read processes on this system: nothing is found, and nothing
// is stopped by tag.
func list() ([]Proc, error) { return nil, ErrUnsupported }

// signalAt signals nothing: no process is read here, so none has a start
// time to check.
func signalAt(int, int64, syscall.Signal) error { return ErrUnsupported }
