//go:build integration && linux

package isolation

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/testwait"
	"github.com/staysup/agentbus/workspace"
	"golang.org/x/sys/unix"
)

// The overlay round trip in a user and mount namespace, as a runner that is
// not root makes its copies: the mount options must be taken there, and a
// folder removed and made again is marked opaque under user.
func TestOverlayInUserNamespace(t *testing.T) {
	if os.Getenv("AGENTBUS_TEST_USERNS") == "1" {
		t.Skip("already in the namespace")
	}
	if os.Geteuid() == 0 {
		t.Skip("root mounts without a namespace")
	}
	var u unix.Utsname
	unix.Uname(&u)
	var major, minor int
	for i, f := range strings.SplitN(unix.ByteSliceToString(u.Release[:]), ".", 3)[:2] {
		n := 0
		for _, c := range f {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		if i == 0 {
			major = n
		} else {
			minor = n
		}
	}
	if major < 5 || (major == 5 && minor < 11) {
		t.Skip("overlay in a user namespace needs Linux 5.11")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^(TestOverlayRoundTrip|TestForkOfAnOverlayIsFrozenAtTheCall|TestOverlayWorktreeHasItsOwnRepo|TestOverlayWorktreeSubmoduleGetsNoRepo|TestOverlayNestedWorktreeLeavesThePersonsRepo|TestOverlayTurnGitBelowTheTopStaysOut|TestForkOfAnOverlayKeepsNestedRules|TestOverlayOldCopyCleanedOnLoad|TestOverlayOfACloneHasItsOwnRepo|TestOverlayForkRebuildsAFrozenTop)$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), "AGENTBUS_TEST_USERNS=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Skipf("no user namespace here: %v", err)
	}
	if err == nil && strings.Contains(string(out), overlayRefused) {
		// Made, but the namespace cannot mount an overlay: AppArmor's
		// restriction, as on Ubuntu 24.04 without a profile for this binary.
		// The child's own probe said so; its reason is in out.
		t.Skipf("the user namespace here cannot mount an overlay:\n%s", out)
	}
	if err != nil || !strings.Contains(string(out), "--- PASS: TestOverlayRoundTrip") ||
		!strings.Contains(string(out), "--- PASS: TestForkOfAnOverlayIsFrozenAtTheCall") {
		t.Fatalf("the round trip and the frozen fork in a user namespace: %v\n%s", err, out)
	}
}

// TestLazyBaseDiffAndApply on the overlay. age cannot set a file's change
// time back, and the overlay's changeset holds no Base hash for big.bin (big,
// and its size changed), so Apply sees by its stat, change time too, that it
// is as the Base saw it. Wait until the change times are past
// workspace.Racy, as a project's files are (#259).
func TestLazyBaseDiffAndApplyOnOverlay(t *testing.T) {
	overlayOK(t)
	src := lazyBaseSource(t)
	testwait.Until(t, "the fixture's change times past workspace.Racy", func() bool {
		es, _ := os.ReadDir(src)
		for _, e := range es {
			info, err := e.Info()
			if err != nil || !workspace.Keeps(workspace.File{Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime().UnixNano()}, info, time.Now().UnixNano()) {
				return false
			}
		}
		return true
	})
	lazyBaseDiffAndApply(t, Overlay, src)
}
