//go:build darwin

package run

import (
	"os"
	"syscall"
)

// peakMemory is the process state's ru_maxrss in bytes. macOS reports it in
// bytes already (unlike Linux's KiB), the largest resident set of the
// waited-for process and its waited-for descendants, each taken alone.
func peakMemory(ps *os.ProcessState) *int64 {
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return nil
	}
	b := int64(ru.Maxrss)
	return &b
}
