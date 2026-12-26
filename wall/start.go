package wall

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// StartArg is the first argument that makes a program the wall's starter:
// agentbus started as "agentbus wall-start <command> [args...]" runs Start.
// Inside the wall the launcher's shell starts it, and it starts the turn's
// command.
const StartArg = "wall-start"

// notStarted is the starter's one line when the command cannot be started.
const notStarted = "agentbus wall: the command could not start in the wall\n"

// The descriptors the launcher (launch.mjs) starts the starter with, beside
// its stdout and stderr, which go nowhere: the runner's own stdout and
// stderr, and a pipe the starter writes one byte to when it has them.
const (
	outFD    = 3
	errFD    = 4
	statusFD = 5
)

// self is the program that is the starter: this one, as it was started. Read
// once, so a binary replaced on disk since keeps its path.
var self, selfErr = os.Executable()

// Start is the wall's starter: with args the command, it puts the runner's
// stdout and stderr on its own and becomes the command, by execve and
// nothing else. It does not return.
//
// Everything the wall prints as it starts (sandbox-exec, bwrap, the wall's
// shell and its start-up files) goes nowhere: those words can name paths.
// The command's own output goes straight to the runner, through no process
// of the wall's. So what starts the command must never print words of its
// own when the command cannot be started, and must start nothing in its
// place. A shell does both: it prints its own message, naming the command's
// path, and it runs a file execve refuses (ENOEXEC) as a script of its own.
// So does every program that starts a command through the C library's
// execvp, Node.js among them: on Linux, glibc's execvp hands such a file to
// /bin/sh, whose words then reach the record (seen live 2026-11-29, Ubuntu
// 22.04: "…/harness: 1: …: not found" from a file that is not a program,
// started by Node's spawn). No Node.js before 22.15 has a plain execve, so
// the starter is this program: whatever execve refuses is one fixed line,
// and nothing runs.
//
// The variables held while the wall's own Node.js started (Environ) are
// given back to the command as they were set (CommandEnv). On Linux git is
// told to ignore the names the wall itself put in the folder (ignoreInGit).
func Start(args []string) {
	os.Exit(start(args, os.Environ(), takeOutput, syscall.Exec))
}

// takeOutput puts the runner's stdout and stderr (outFD, errFD) on 1 and 2,
// closes the spare ones, and tells the launcher so (statusFD). It fails when
// the starter was not handed them: then nothing was said, and the launcher
// says its fixed line.
func takeOutput() error {
	return moveOutput(outFD, errFD, statusFD, 1, 2)
}

// errNotHanded is moveOutput's answer when a descriptor did not come through
// the exec that started this program.
var errNotHanded = errors.New("not handed")

// moveOutput puts out and errOut on stdout and stderr, closes them, and
// writes one byte to status. It touches nothing unless all three were
// handed (handed). An open number alone proves nothing: Go's runtime may
// already hold 3 and 4 when main starts. Its poller opens them on the first
// timer, which the garbage collector can set during package init. Taking
// those put the poller's epoll and eventfd on 1 and 2 and closed the
// poller's own numbers. The runtime then stopped with exit 2, and its words
// went into the eventfd (seen once on Linux CI, 2026-12-09).
func moveOutput(out, errOut, status, stdout, stderr int) error {
	for _, fd := range []int{out, errOut, status} {
		if !handed(fd) {
			return errNotHanded
		}
	}
	if err := dup(out, stdout); err != nil {
		return err
	}
	if err := dup(errOut, stderr); err != nil {
		return err
	}
	syscall.Close(out)
	syscall.Close(errOut)
	_, err := syscall.Write(status, []byte{1})
	syscall.Close(status)
	return err
}

// handed reports whether fd came through the exec that started this
// program: it is open and not close-on-exec. Every descriptor Go opens
// itself is close-on-exec, the runtime's poller among them, so none of
// this program's own can pass for one the launcher handed.
func handed(fd int) bool {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return err == nil && flags&unix.FD_CLOEXEC == 0
}

func start(args, env []string, take func() error, execve func(string, []string, []string) error) int {
	if len(args) < 1 {
		return 126
	}
	if take() != nil {
		return 126
	}
	command := args[0]
	path := command
	if !strings.Contains(command, "/") {
		found, err := exec.LookPath(command)
		if err != nil {
			os.Stderr.WriteString(notStarted)
			return 127
		}
		path = found
	}
	env = CommandEnv(env)
	if dir, err := os.Getwd(); err == nil {
		env = ignoreInGit(env, dir, placeholders(dir))
	}
	err := execve(path, args, env)
	os.Stderr.WriteString(notStarted)
	if errors.Is(err, syscall.ENOENT) {
		return 127
	}
	return 126
}
