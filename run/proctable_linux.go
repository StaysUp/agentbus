//go:build linux

package run

import (
	"os"
	"strconv"
	"strings"
)

// readProcs reads Linux's process table from /proc/<pid>/stat. Start times
// are clock ticks after boot. Session ids cost nothing extra here, so every
// process has one; minStart is not needed.
func readProcs(minStart int64) ([]proc, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	out := make([]proc, 0, len(ents))
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue // it exited since the listing
		}
		ppid, sid, start, ok := parseStat(string(b))
		if !ok {
			continue
		}
		out = append(out, proc{pid: pid, ppid: ppid, sid: sid, start: start})
	}
	return out, nil
}

// bootID names this boot of the system, for a saved tree (treefile.go): the
// kernel's random boot id. Start times count from the boot, so a tree saved
// in another boot names other processes.
func bootID() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
}
