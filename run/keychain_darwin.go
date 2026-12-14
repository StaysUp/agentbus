package run

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

// machineHomeLinks are folders of the person's home that every session home
// of a harness whose HOME moves in a wall (harness.Info.WallHome) links to on
// a turn on its tool's own login, whatever the harness (linkHome): on macOS
// the login Keychain's folder. The Security framework looks for the login
// keychain under $HOME/Library/Keychains. With HOME at the session's home and
// no link, a tool that keeps its login in the Keychain finds none: agy 1.5.29
// printed a Google sign-in link and waited about 60 s (measured 2026-12-11,
// macOS 13). The link is to the folder, not to its files: the Security
// framework replaces a keychain file by writing a new one beside it, so a
// link per file could leave a second keychain in the session's home. Through
// the folder link every write lands on the person's folder, which the wall
// refuses, as it does with HOME at the real home (the person's home is on no
// list). A walled turn with the real HOME already reads the folder: the wall
// keeps it readable.
var machineHomeLinks = []string{"Library/Keychains"}

// KeychainHas says whether a Keychain item named item (a generic password's
// service) is in the keychains a program with HOME at home finds. It reads
// the exit code of /usr/bin/security find-generic-password -s item: 0 found,
// 44 not found. Its output, the item's attributes, is never read, and
// without -g or -w it prints no password. known is false for any other end,
// a timeout included: then nothing is said of the login.
func KeychainHas(home, item string) (found, known bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", item)
	cmd.Env = []string{"HOME=" + home}
	err := cmd.Run()
	if err == nil {
		return true, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 44 && ctx.Err() == nil {
		return false, true
	}
	return false, false
}
