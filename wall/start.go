package wall

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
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
// given back to the command as they were set (CommandEnv).
func Start(args []string) {
	os.Exit(start(args, os.Environ(), takeOutput, syscall.Exec))
}

// takeOutput puts the runner's stdout and stderr (outFD, errFD) on 1 and 2,
// closes the spare ones, and tells the launcher so (statusFD). It fails when
// the starter was not handed them: then nothing was said, and the launcher
// says its fixed line.
func takeOutput() error {
	if err := dup(outFD, 1); err != nil {
		return err
	}
	if err := dup(errFD, 2); err != nil {
		return err
	}
	syscall.Close(outFD)
	syscall.Close(errFD)
	_, err := syscall.Write(statusFD, []byte{1})
	syscall.Close(statusFD)
	return err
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
	err := execve(path, args, CommandEnv(env))
	os.Stderr.WriteString(notStarted)
	if errors.Is(err, syscall.ENOENT) {
		return 127
	}
	return 126
}
