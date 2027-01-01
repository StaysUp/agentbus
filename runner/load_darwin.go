package runner

// macOS gives a program its memory pages and its CPU time through one call,
// host_statistics64, which vm_stat and top read too. sysctl has the machine's
// memory and some of the pages, but neither the inactive ones nor the CPU
// time (macOS 13.0.1, 2027-01-01). The call is in libSystem, and is made here
// as golang.org/x/sys/unix makes its own: no cgo, and no child process.

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/queue"
)

// The flavors of host_statistics64 (mach/host_info.h).
const (
	hostCPULoadInfo = 3
	hostVMInfo64    = 4
)

// hostCPULoad is host_cpu_load_info (mach/host_info.h), in ticks.
type hostCPULoad struct{ user, system, idle, nice uint32 }

// vmStatistics64 is vm_statistics64 (mach/vm_statistics.h), in pages.
type vmStatistics64 struct {
	free, active, inactive, wired                     uint32 // free counts the speculative ones too
	_                                                 [9]uint64
	purgeable, speculative                            uint32
	_                                                 [4]uint64
	compressor, throttled, fileBacked, anonymousPages uint32
	_                                                 uint64
}

// readMachine reads this Mac now. It has no stall time to give.
func readMachine() machineReading {
	m := machineReading{at: clock.Now(), scope: queue.LoadHost}
	if n, err := unix.SysctlUint64("hw.memsize"); err == nil {
		limit := int64(n)
		m.limit = &limit
	}
	var vm vmStatistics64
	if page, err := unix.SysctlUint32("vm.pagesize"); err == nil && hostStatistics(hostVMInfo64, unsafe.Pointer(&vm), unsafe.Sizeof(vm)) {
		available := availablePages(vm) * int64(page)
		m.available = &available
	}
	var cpu hostCPULoad
	if hostStatistics(hostCPULoadInfo, unsafe.Pointer(&cpu), unsafe.Sizeof(cpu)) {
		m.cpu = &cpuTicks{busy: cpu.user + cpu.system + cpu.nice, idle: cpu.idle}
	}
	return m
}

// availablePages estimates what a new process can get: the free pages, the
// speculative ones among them, and the inactive and purgeable ones, which
// macOS takes back when it needs them.
func availablePages(vm vmStatistics64) int64 {
	return int64(vm.free) + int64(vm.inactive) + int64(vm.purgeable)
}

// machHost is this machine's port for hostStatistics, asked for once: each
// mach_host_self adds a reference to it.
var machHost = sync.OnceValue(func() uintptr {
	port, _, _ := syscall6(machHostSelfAddr, 0, 0, 0, 0, 0, 0)
	return port
})

// hostStatistics fills out, of size bytes, with what flavor names, and says
// whether the system gave all of it.
func hostStatistics(flavor uintptr, out unsafe.Pointer, size uintptr) bool {
	want := uint32(size / 4)
	got := want
	r, _, _ := syscall6(hostStatistics64Addr, machHost(), flavor, uintptr(out), uintptr(unsafe.Pointer(&got)), 0, 0)
	return int32(r) == 0 && got == want
}

// The addresses of the two calls, set in load_darwin.s.
var machHostSelfAddr, hostStatistics64Addr uintptr

//go:cgo_import_dynamic libc_mach_host_self mach_host_self "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_host_statistics64 host_statistics64 "/usr/lib/libSystem.B.dylib"

// syscall6 calls a C function with up to six arguments. Go keeps it for
// packages outside its own (go.dev/issue/67401).
//
//go:linkname syscall6 syscall.syscall6
func syscall6(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err unix.Errno)
