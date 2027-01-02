package runner

// The load section of the runner's report (queue.LoadReport): how much memory
// the machine has left, and how busy its CPUs are. The probe loop measures it
// once a probe (measureLoad), and every beat sends the last reading.
//
// A number that cannot be read is left out, never 0 and never worked out from
// something else. What a system gives:
//   - Linux: all of it, where the kernel keeps its pressure files (PSI).
//     Under a cgroup v2 memory limit, memory and stalls are the cgroup's, but
//     no more is available than each limit above it, and the machine itself,
//     has left.
//   - macOS: memory and CPU (load_darwin.go). It keeps no stall time.
//
// The Linux readings are parsed here, from a reader of files, so their tests
// run on every system.

import (
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/queue"
)

// machineReading is the machine at one moment. Memory is as it stands; the
// CPU and the stalls are counters, which mean something only between two
// readings (loadBetween). Nil is a number this system does not give.
type machineReading struct {
	at               time.Time
	scope            string
	limit, available *int64
	cpu              *cpuTicks
	// memStalled and cpuStalled are microseconds since the counters began.
	memStalled, cpuStalled *int64
	// group is the cgroup the stalls are of, "" for the machine's: two
	// counters of different groups say nothing together.
	group string
}

// cpuTicks is the time all CPUs spent busy and idle, in the system's ticks.
// macOS counts in 32 bits and starts again at 0 when they are full, so both
// systems' ticks are kept in 32 and read by their difference alone.
type cpuTicks struct{ busy, idle uint32 }

// measureLoad reads the machine and makes the load since the last reading the
// one every beat sends. Only the probe loop calls it.
func (r *Runner) measureLoad() {
	now := readMachine()
	load := loadBetween(r.lastReading, now)
	r.lastReading = now
	r.probeMu.Lock()
	r.load = load
	r.probeMu.Unlock()
}

// loadBetween is the load at now, with its shares over the time since was.
func loadBetween(was, now machineReading) *queue.LoadReport {
	l := &queue.LoadReport{Scope: now.scope, MemoryLimit: now.limit, MemoryAvailable: now.available}
	if was.cpu != nil && now.cpu != nil {
		// Signed: a counter that went back is no reading.
		busy, idle := int32(now.cpu.busy-was.cpu.busy), int32(now.cpu.idle-was.cpu.idle)
		if busy >= 0 && idle >= 0 && (busy > 0 || idle > 0) {
			share := float64(busy) / (float64(busy) + float64(idle))
			l.CPUUtilization = &share
		}
	}
	if was.scope == now.scope && was.group == now.group {
		over := now.at.Sub(was.at)
		l.MemoryStalled = stalledShare(was.memStalled, now.memStalled, over)
		l.CPUStalled = stalledShare(was.cpuStalled, now.cpuStalled, over)
	}
	if *l == (queue.LoadReport{Scope: now.scope}) {
		return nil
	}
	return l
}

// stalledShare is the share of over that the counter from was to now adds up
// to, at most 1: the clock and the counter are read a moment apart.
func stalledShare(was, now *int64, over time.Duration) *float64 {
	if was == nil || now == nil || *now < *was || over <= 0 {
		return nil
	}
	share := min(float64(*now-*was)/(float64(over)/float64(time.Microsecond)), 1)
	return &share
}

// readLinux is a Linux machine's reading at at, from the files read gives.
func readLinux(at time.Time, read func(name string) (string, bool)) machineReading {
	m := machineReading{at: at, scope: queue.LoadHost}
	if s, ok := read("/proc/stat"); ok {
		m.cpu = statTicks(s)
	}
	meminfo, _ := read("/proc/meminfo")
	m.limit, m.available = kilobytes(meminfo, "MemTotal:"), kilobytes(meminfo, "MemAvailable:")
	limits := memoryLimits(read)
	var least memoryLimit
	for _, l := range limits {
		if least.dir == "" || l.bytes < least.bytes {
			least = l
		}
	}
	// A limit of all the machine's memory or more limits nothing.
	if least.dir == "" || (m.limit != nil && least.bytes >= *m.limit) {
		m.memStalled, m.cpuStalled = stalledIn(read, "/proc/pressure/memory"), stalledIn(read, "/proc/pressure/cpu")
		return m
	}
	host := m.available
	m.scope, m.group, m.limit, m.available = queue.LoadCgroup, least.dir, &least.bytes, least.left(read)
	if m.available != nil {
		// The limit promises nothing the machine no longer has, nor a cgroup
		// above it with a larger limit and more in use. One that does not say
		// what it has left changes nothing.
		left := *m.available
		if host != nil {
			left = min(left, *host)
		}
		for _, l := range limits {
			if n := l.left(read); n != nil {
				left = min(left, *n)
			}
		}
		m.available = &left
	}
	m.memStalled, m.cpuStalled = stalledIn(read, least.dir+"/memory.pressure"), stalledIn(read, least.dir+"/cpu.pressure")
	return m
}

// memoryLimit is a cgroup v2 memory limit, and the folder of its cgroup.
type memoryLimit struct {
	dir   string
	bytes int64
}

// left is what a new process can still get under the limit: the limit less the
// working set, which is what is used less the file cache the kernel gives back
// first. Kubernetes counts a container's memory the same way. Nil when the
// cgroup does not say.
func (l memoryLimit) left(read func(name string) (string, bool)) *int64 {
	current, _ := read(l.dir + "/memory.current")
	stat, _ := read(l.dir + "/memory.stat")
	used, cache := number(current), field(stat, "inactive_file")
	if used == nil || cache == nil {
		return nil
	}
	left := max(l.bytes-max(*used-*cache, 0), 0)
	return &left
}

// memoryLimits are the cgroup v2 memory limits this process is under, its own
// cgroup's first and then each one above it: the kernel holds it to all of
// them. A machine on cgroup v1 has no such file, so it reads as none.
func memoryLimits(read func(name string) (string, bool)) (limits []memoryLimit) {
	const root = "/sys/fs/cgroup"
	self, _ := read("/proc/self/cgroup")
	own := ""
	for _, line := range strings.Split(self, "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			own = p
		}
	}
	// A cgroup outside this process's own view reads "/../..." and names no
	// folder under root.
	if !strings.HasPrefix(own, "/") || strings.Contains(own, "/..") {
		return nil
	}
	for p := path.Clean(own); ; p = path.Dir(p) {
		at := path.Join(root, p)
		s, _ := read(at + "/memory.max")
		// "max", no limit, is no number.
		if n := number(s); n != nil {
			limits = append(limits, memoryLimit{at, *n})
		}
		if p == "/" {
			return limits
		}
	}
}

// statTicks reads the first line of /proc/stat: user, nice, system, idle,
// iowait, irq, softirq, steal. What follows is counted in user and nice
// already. A CPU that waits for a disk is idle; one the machine's own host
// gave to another (steal) was not there to use, so it counts as busy.
func statTicks(s string) *cpuTicks {
	line, _, _ := strings.Cut(s, "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return nil
	}
	var t cpuTicks
	for i, v := range f[1:9] {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return nil
		}
		if i == 3 || i == 4 {
			t.idle += uint32(n)
		} else {
			t.busy += uint32(n)
		}
	}
	return &t
}

// stalledIn is the total of a pressure file's some line: the microseconds in
// which at least one process waited. Nil where the kernel keeps none.
func stalledIn(read func(name string) (string, bool), name string) *int64 {
	s, _ := read(name)
	for _, line := range strings.Split(s, "\n") {
		if rest, ok := strings.CutPrefix(line, "some "); ok {
			_, total, ok := strings.Cut(rest, "total=")
			if !ok {
				return nil
			}
			return number(total)
		}
	}
	return nil
}

// kilobytes is the field of /proc/meminfo named name, in bytes.
func kilobytes(s, name string) *int64 {
	n := field(s, name)
	if n == nil || *n > math.MaxInt64/1024 {
		return nil
	}
	b := *n * 1024
	return &b
}

// field is the number after name on the line of s that starts with it.
func field(s, name string) *int64 {
	for _, line := range strings.Split(s, "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == name {
			return number(f[1])
		}
	}
	return nil
}

// number is s as a count, or nil when it is none.
func number(s string) *int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}
