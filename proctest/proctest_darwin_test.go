package proctest

import (
	"slices"
	"testing"
)

// A kern.procargs2 buffer: argc, the executable's path, its NUL padding, the
// arguments, then the environment, which is not read. An empty argument
// counts as one. A buffer cut short reads as nothing.
func TestFromProcargs(t *testing.T) {
	b := []byte{3, 0, 0, 0}
	b = append(b, "/bin/cat\x00\x00\x00\x00cat\x00\x00-u\x00A=b\x00\x00"...)
	args, ok := fromProcargs(b)
	if !ok || !slices.Equal(args, []string{"cat", "", "-u"}) {
		t.Fatalf("fromProcargs = %q, %v", args, ok)
	}
	if _, ok := fromProcargs([]byte{2, 0, 0, 0, '/', 'x', 0, 'x', 0}); ok {
		t.Fatal("a buffer with fewer arguments than argc read")
	}
}
