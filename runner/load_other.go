//go:build !darwin && !linux

package runner

import "time"

// readMachine reads nothing here, so the runner reports no load.
func readMachine() machineReading { return machineReading{at: time.Now()} }
