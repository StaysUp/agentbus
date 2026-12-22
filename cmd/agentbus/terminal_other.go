//go:build !darwin && !linux

package main

import "io"

// terminal says w is a terminal a person reads. Where AgentBus cannot ask
// the system, it says no: the first key is then named by its file, never
// printed into what may be a log.
func terminal(io.Writer) bool { return false }
