//go:build linux

package run

import (
	"os"
	"syscall"
)

// peakMemory is the process state's ru_maxrss in bytes. Linux reports it in
// KiB, the largest resident set of the waited-for process and its
// waited-for descendants, each taken alone (getrusage(2)).
func peakMemory(ps *os.ProcessState) *int64 {
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return nil
	}
	b := int64(ru.Maxrss) * 1024
	return &b
}
