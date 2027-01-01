package runner

import (
	"os"

	"github.com/staysup/agentbus/clock"
)

// readMachine reads this machine now (readLinux).
func readMachine() machineReading {
	return readLinux(clock.Now(), func(name string) (string, bool) {
		b, err := os.ReadFile(name)
		return string(b), err == nil
	})
}
