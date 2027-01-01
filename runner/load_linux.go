package runner

import (
	"os"
	"time"
)

// readMachine reads this machine now (readLinux).
func readMachine() machineReading {
	return readLinux(time.Now(), func(name string) (string, bool) {
		b, err := os.ReadFile(name)
		return string(b), err == nil
	})
}
