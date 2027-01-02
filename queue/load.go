package queue

// The load section of a runner's report: the machine's memory and CPU, so a
// person can see whether the machine is too small. The runner measures it and
// control only reads it: it keeps the newest in place of the last, adds
// nothing to the record, and decides nothing of it. The meanings are
// OpenTelemetry's (system.memory.limit, system.memory.usage in the state
// available, system.cpu.utilization), and the working set is Kubernetes's.

// What a LoadReport's memory and stalls are of (LoadReport.Scope).
const (
	LoadHost   = "host"
	LoadCgroup = "cgroup"
)

// LoadReport is a machine's memory and CPU, as its runner last measured them.
// Nil is a number its system does not give.
type LoadReport struct {
	Scope           string   `json:"scope" doc:"What the memory and stall numbers are of. host: the whole machine. cgroup: the cgroup (version 2) with the smallest memory limit the runner is under, as in a container with a limit. Under a cgroup version 1 limit it is host, and the numbers are the whole machine's. memory_available_bytes is never more than the whole machine has available, and cpu_utilization is the whole machine's in both."`
	MemoryLimit     *int64   `json:"memory_limit_bytes,omitempty" doc:"The memory the runner and its turns may use, in bytes: all the machine's memory, or the smallest cgroup limit it is under."`
	MemoryAvailable *int64   `json:"memory_available_bytes,omitempty" doc:"The memory a new process can still get, in bytes. It is more than the free memory, since the system takes back what it only keeps for speed. On Linux it is the kernel's own estimate (MemAvailable). In a cgroup it is the least left under any limit on the way up from the runner's own cgroup, each being the limit less the memory in use there, where file cache not used lately does not count as in use; or what the whole machine has available when that is less. It is absent when the use under one of those limits cannot be read. macOS gives no such number, so there it is an estimate: the free, inactive, purgeable and speculative pages."`
	CPUUtilization  *float64 `json:"cpu_utilization,omitempty" doc:"The share of all the machine's CPUs that was busy, 0 to 1, since the probe before. On a virtual machine, time its host gave to others counts as busy."`
	MemoryStalled   *float64 `json:"memory_stalled,omitempty" doc:"The share of the time since the probe before in which at least one process waited for memory, 0 to 1. A machine that never waits is not short of memory, however little is available. Absent on macOS, which does not measure it, and on a Linux whose kernel does not."`
	CPUStalled      *float64 `json:"cpu_stalled,omitempty" doc:"The share of the time since the probe before in which at least one process waited for a CPU, 0 to 1. Absent where memory_stalled is."`
}

// check says what is wrong with a load report, or "". Nil is fine.
func (l *LoadReport) check() string {
	if l == nil {
		return ""
	}
	if l.Scope != LoadHost && l.Scope != LoadCgroup {
		return "capabilities.load scope is host or cgroup"
	}
	for _, n := range []*int64{l.MemoryLimit, l.MemoryAvailable} {
		if n != nil && *n < 0 {
			return "capabilities.load counts no negative bytes"
		}
	}
	for _, s := range []*float64{l.CPUUtilization, l.MemoryStalled, l.CPUStalled} {
		if s != nil && (*s < 0 || *s > 1) {
			return "capabilities.load shares are 0 to 1"
		}
	}
	return ""
}
