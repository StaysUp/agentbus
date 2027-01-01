//go:build !darwin && !linux

package runner

import "github.com/staysup/agentbus/clock"

// readMachine reads nothing here, so the runner reports no load.
func readMachine() machineReading { return machineReading{at: clock.Now()} }
