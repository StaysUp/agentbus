//go:build unix

package homefiles

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A copy that stops inside a file leaves what was at its place, and the next turn
// copies all of it (#1084). A limit on a file's size stands in for a full disk.
// It holds for the whole process, so it is well above what go test itself writes.
func TestCopyGrantsCutFile(t *testing.T) {
	const limit = 1 << 20
	p := newCopyHome(t)
	src := filepath.Join(p.user, "token")
	cut := func() {
		t.Helper()
		var was syscall.Rlimit
		must(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was))
		low := was
		low.Cur = limit
		must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &low))
		defer syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was)
		err := p.copy("~/token")
		must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was))
		if err == nil {
			t.Fatal("the copy did not stop")
		}
		if left, err := filepath.Glob(filepath.Join(p.home, ".agentbus-tmp-*")); err != nil || len(left) > 0 {
			t.Errorf("the cut file is still in the home: %v, %v", left, err)
		}
	}
	first, second := strings.Repeat("1", limit+1), strings.Repeat("2", limit+1)
	write(t, src, first)
	age(t, src, 2*time.Hour)
	cut()
	p.gone(t, "token")
	must(t, p.copy("~/token"))
	p.own(t, "token", first)

	write(t, src, second)
	age(t, src, time.Hour)
	cut()
	p.own(t, "token", first)
	must(t, p.copy("~/token"))
	p.own(t, "token", second)
	must(t, p.copy())
	p.gone(t, "token")
}
