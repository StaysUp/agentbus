package proctag

import (
	"encoding/binary"
	"slices"
	"testing"
)

// A KERN_PROCARGS2 buffer as macOS lays it out: argc, the executable's path,
// NUL padding to a word, the arguments, the environment, then more NULs and
// the kernel's own strings, which are not read.
func TestProcArgsEnv(t *testing.T) {
	b := binary.LittleEndian.AppendUint32(nil, 2)
	b = append(b, "/bin/sleep\x00\x00\x00\x00\x00"...)
	b = append(b, "sleep\x00100\x00"...)
	b = append(b, "HOME=/h\x00AGENTBUS_TURN=t_1\x00\x00\x00ptr_munge=\x00"...)
	if got := procArgsEnv(b); !slices.Equal(got, []string{"HOME=/h", "AGENTBUS_TURN=t_1"}) {
		t.Fatalf("procArgsEnv = %q", got)
	}
	if args, _ := procArgs(b); !slices.Equal(args, []string{"sleep", "100"}) {
		t.Fatalf("procArgs' arguments = %q, want sleep 100", args)
	}
	for _, short := range [][]byte{nil, b[:3], b[:8], b[:20]} {
		if got := procArgsEnv(short); got != nil {
			t.Fatalf("procArgsEnv(%q) = %q, want nothing", short, got)
		}
	}
}
