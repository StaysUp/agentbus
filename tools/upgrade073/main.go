// Command upgrade073 gives a data folder of agentbus 0.7.1 or 0.7.2 the shape
// 0.7.3 reads. It comes with the 0.7.3 release. A person runs it once, with
// agentbus stopped, on the data folder:
//
//	upgrade073 ~/.local/share/agentbus
//
// What it does, all in jobs.db and in one transaction:
//
//   - the agents move there from settings.db, and each gets a key of its own;
//     a default agent that was only worked out before (codex, say) is stored;
//   - the first key becomes the root. Every other key stays below the key that
//     made it; one that no key made goes below the root, and one an agent's
//     turn made goes below that agent's key, or below the root when that agent
//     was removed. What a cockpit sign-in made, a key or an on, goes below the
//     key the sign-in holds, so it does not end with the browser's sign-in;
//   - each key gets its policy, which changes nothing it may do: the root holds
//     every level, and every other key, an agent's too, narrows nothing. A copy
//     or sandbox agent's mode still takes permissions from its turns;
//   - every turn still waiting or running, and every turn whose on is still
//     live, gets its agent's key;
//   - a message or another job that still waited though a key above it had been
//     revoked is ended: 0.7.2 refused it, and it does not run now either;
//   - an on whose maker, a key or a turn, came from a revoked key is turned off:
//     0.7.2 refused what it delivered;
//   - the integrations a build of main before 0.7.3 kept in integrations.json
//     move there too (integrations.go). No release wrote that file. A folder
//     that has the shape of 0.7.3 already gets this alone.
//
// It removes no file. The home of an agent removed before stays where it is.
//
// A stop at any point leaves jobs.db as it was, so it is safe to run again. A
// second run changes nothing. It copies jobs.db beside itself first: to go back,
// stop agentbus, put that copy in the place of jobs.db and start the older
// version. settings.db is only read: its agents stay there, and nothing reads
// them any more. It prints ids, names and counts, never a key's value: control
// keeps none.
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
		fmt.Fprintln(os.Stderr, "usage: upgrade073 DATA-FOLDER\n\nThe data folder of agentbus up or agentbus server, such as ~/.local/share/agentbus. Stop agentbus first.")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade073: "+err.Error())
		os.Exit(1)
	}
}

func run(home string, out io.Writer) error {
	return (&upgrade{home: home, out: out, clock: clock.Now}).run()
}
