//go:build integration

package main

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// When the address file cannot be written, the service says so and nothing
// more: agentbus open asks the service through its socket (opensock.go),
// never the address file, so it still prints a link.
func TestOpenWithoutTheAddressFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// A folder where the file goes, so writeAddress fails.
	if err := os.Mkdir(filepath.Join(home, addressFile), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := agentbusBinary(t)
	cmd := exec.Command(bin, "server", "-listen", "127.0.0.1:0")
	cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		testwait.Recv(t, "the server to stop on SIGTERM", done)
	})
	// The line is logged before the one that says the service listens.
	sc := bufio.NewScanner(stderr)
	var said []string
	for sc.Scan() {
		said = append(said, sc.Text())
		if reListening.MatchString(sc.Text()) {
			break
		}
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	want := "the address file in " + home + " could not be written"
	logged := ""
	for _, l := range said {
		if strings.Contains(l, "the address file in ") {
			logged = l
		}
	}
	if !strings.HasSuffix(logged, want) {
		t.Errorf("the service logged %q, want it to end %q", logged, want)
	}
	code, out, errb := runOpenBin(t, bin, home)
	if code != 0 || !strings.Contains(out, "http://") {
		t.Errorf("agentbus open with no address file: exit %d, %q %q, want a link", code, out, errb)
	}
}
