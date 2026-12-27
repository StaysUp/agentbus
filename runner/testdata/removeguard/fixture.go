// Package removeguard does each shape of a removal that a check reading
// names alone would miss. TestOnlyReclaimRemovesSeesEveryShape reads it.
package removeguard

import (
	stdos "os"
	"syscall"

	"github.com/staysup/agentbus/run"
	"golang.org/x/sys/unix"
)

func rootRemove(r *stdos.Root)    { _ = r.Remove("x") }
func rootRemoveAll(r *stdos.Root) { _ = r.RemoveAll("x") }
func rootRename(r *stdos.Root)    { _ = r.Rename("x", "y") }

func osRename() { _ = stdos.Rename("x", "y") }

func aliasRemove() { _ = stdos.Remove("x") }

func funcValue() func(string) error {
	rm := stdos.RemoveAll
	return rm
}

func syscallUnlink() { _ = syscall.Unlink("x") }

func unixUnlink() { _ = unix.Unlink("x") }

type remover interface{ Remove(string) error }

func viaInterface(r remover) { _ = r.Remove("x") }

func helper()      { _ = stdos.Remove("x") }
func callsHelper() { helper() }

var varHelper = func() { _ = stdos.RemoveAll("x") }

func callsVarHelper() { varHelper() }

func engineRemoveHome(e *run.Engine) { _ = e.RemoveHome("s_0123456789abcdef") }

func engineRemoveAgentHome(e *run.Engine) { _ = e.RemoveAgentHome("a_0123456789abcdef") }

// The runner's own names of the path a decision takes, and a function that
// makes a decision by itself because a home looks idle.
type recorded struct{ event string }

const kindRecorded = "recorded"

func reclaimRecorded(kind string, d *recorded) {}

func idleHome() { reclaimRecorded(kindRecorded, &recorded{event: "made up"}) }

// clean removes nothing: it reads where the homes are.
func clean(e *run.Engine) string {
	s, _ := e.HomeFolders()
	return s
}
