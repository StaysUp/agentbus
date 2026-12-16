//go:build !linux

package isolation

import "testing"

// asReader runs fn: off Linux the test does not give up root's reads, and
// a root test skips when the file can still be read.
func asReader(_ *testing.T, fn func()) { fn() }
