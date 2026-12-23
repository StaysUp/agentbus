package main

import (
	"errors"
	"net"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/staysup/agentbus/proctag"
)

// The child reads the processes through its parent (userns_procs_linux.go):
// each ask gets the parent's own List, start time and tag as read there; an
// unread List comes back as an error, never as no process; and once the
// parent is gone, every read fails.
func TestProcsThroughTheParent(t *testing.T) {
	child, parent := net.Pipe()
	t.Cleanup(func() { child.Close() })
	want := []proctag.Proc{{PID: 4242, Start: 99, Turn: "t_0123456789abcdef", Workspace: "ws_1", Within: []string{"t_outer"}, Args: []string{"sleep", "60"}}}
	var fail bool
	served := make(chan struct{})
	go func() {
		defer close(served)
		serveProcs(parent, func() ([]proctag.Proc, error) {
			if fail {
				return want, errors.New("unread")
			}
			return want, nil
		})
	}()
	read := procsThrough(child)
	for range 2 { // one ask after another on the same pair
		ps, err := read()
		if err != nil || len(ps) != 1 || ps[0].PID != 4242 || ps[0].Start != 99 || ps[0].Turn != want[0].Turn ||
			ps[0].Workspace != "ws_1" || !slices.Equal(ps[0].Within, want[0].Within) || !slices.Equal(ps[0].Args, want[0].Args) {
			t.Fatalf("read through the parent = %+v, %v; want %+v", ps, err, want)
		}
	}
	fail = true
	if ps, err := read(); !errors.Is(err, errProcsUnread) || ps != nil {
		t.Fatalf("a List the parent could not read came back as %+v, %v; want errProcsUnread", ps, err)
	}
	// The parent stops serving on anything but an ask; its end closes.
	if _, err := child.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	<-served
	if _, err := read(); !errors.Is(err, errProcsUnread) {
		t.Fatalf("a read with the parent gone: %v, want errProcsUnread", err)
	}
	if _, err := read(); !errors.Is(err, errProcsUnread) {
		t.Fatalf("a read after the parent went: %v, want errProcsUnread", err)
	}
}

// The pair is close-on-exec on both ends here: exec.Cmd hands the child's
// end on as procsFD, and nothing else this process starts inherits either.
func TestProcsPairIsCloseOnExec(t *testing.T) {
	p, c, err := procsPair()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	defer c.Close()
	for _, f := range []interface{ Fd() uintptr }{p, c} {
		flags, err := unixFcntlGetfd(int(f.Fd()))
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Fatalf("fd %d flags %#x, %v: want close-on-exec", f.Fd(), flags, err)
		}
	}
}

func unixFcntlGetfd(fd int) (int, error) { return unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0) }
