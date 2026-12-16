package isolation

import (
	"os"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// secbitNoRoot is SECBIT_NOROOT (linux/securebits.h), which x/sys/unix
// does not name.
const secbitNoRoot = 1 << 0

// asReader runs fn as a runner that cannot read past a file's mode. Root
// reads every file, so a root test gives up, on every thread, the two
// capabilities that let it (CAP_DAC_OVERRIDE, CAP_DAC_READ_SEARCH), and
// marks a program it starts, such as git, to gain none on start
// (SECBIT_NOROOT); both are given back when fn ends. They cannot be taken
// away before the test: an overlay mount needs them, as the kernel makes
// the mount's work folder with mode 0.
func asReader(t *testing.T, fn func()) {
	t.Helper()
	if os.Geteuid() != 0 {
		fn()
		return
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var was [2]unix.CapUserData
	if err := unix.Capget(&hdr, &was[0]); err != nil {
		t.Fatalf("capget: %v", err)
	}
	bits, err := unix.PrctlRetInt(unix.PR_GET_SECUREBITS, 0, 0, 0, 0)
	if err != nil {
		t.Fatalf("securebits: %v", err)
	}
	set := func(caps [2]unix.CapUserData, secure int) syscall.Errno {
		h := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
		if _, _, e := syscall.AllThreadsSyscall(unix.SYS_PRCTL, unix.PR_SET_SECUREBITS, uintptr(secure), 0); e != 0 {
			return e
		}
		_, _, e := syscall.AllThreadsSyscall(unix.SYS_CAPSET, uintptr(unsafe.Pointer(&h)), uintptr(unsafe.Pointer(&caps[0])), 0)
		return e
	}
	less := was
	less[0].Effective &^= 1<<unix.CAP_DAC_OVERRIDE | 1<<unix.CAP_DAC_READ_SEARCH
	if e := set(less, bits|secbitNoRoot); e == syscall.ENOTSUP {
		t.Skip("root reads every file, and a cgo build cannot give that up on every thread: build with CGO_ENABLED=0")
	} else if e != 0 {
		set(was, bits)
		t.Fatalf("giving up reading past file modes: %v", e)
	}
	defer func() {
		if e := set(was, bits); e != 0 {
			t.Fatalf("taking back the capabilities: %v", e)
		}
	}()
	fn()
}
