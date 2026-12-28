// Command upgrade074 gives a data folder of agentbus 0.7.3 the shape 0.7.4
// reads. It comes with the 0.7.4 release. A person runs it once, with agentbus
// stopped, on the data folder:
//
//	upgrade074 ~/.local/share/agentbus
//
// In 0.7.3 an agent's mode decided part of what it may do. In 0.7.4 its key
// alone decides, and an agent says itself that it runs with no box. So that
// every agent runs as it did, this program does, all in jobs.db and in one
// transaction:
//
//   - each Direct agent asks for no box, and so does each turn of 0.7.3 that
//     still waits, or that a live on delivers for, and that ran with none;
//   - each key above such an agent, its own too, that would not let it keeps
//     its lines and lets the box go (keys.go). A line of the person's that
//     names the box is left, and told;
//   - each Copy agent's key loses what its mode took away: permissions and
//     applyWorkspace. A Sandbox agent is a Copy agent from now on;
//   - what such a key made keeps what it had: it moves up to the key above.
//     When the key had lines of its own it stays, and is told.
//
// It then says what of the settings stops applying, and what an agent may do
// now that it could not (settings.go, say.go).
//
// It refuses while agentbus runs on the folder, and while a turn has started
// and not ended. It removes nothing. A stop at any point leaves jobs.db as it
// was, and a second run changes nothing. It copies jobs.db beside itself first:
// that is the way back. settings.db is only read. It prints ids, names, lines
// and counts, never a key's value: control keeps none.
//
// Nothing else in AgentBus knows the older shape.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/staysup/agentbus/clock"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] == "-h" || os.Args[1] == "--help" {
		fmt.Fprintln(os.Stderr, "usage: upgrade074 DATA-FOLDER\n\nThe data folder of agentbus up or agentbus server, such as ~/.local/share/agentbus. Stop agentbus first.")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade074: "+err.Error())
		os.Exit(1)
	}
}

func run(home string, out io.Writer) error {
	return (&upgrade{home: home, out: out, clock: clock.Now}).run()
}
