// Command upgrade075 gives a data folder of agentbus 0.7.4 the shape 0.7.5
// reads. It comes with the 0.7.5 release. A person runs it once, with agentbus
// stopped, on the data folder:
//
//	upgrade075 ~/.local/share/agentbus
//
// In 0.7.5 a session says itself where it works, and it is removed for good:
// archive is gone. So this program, in events.db, only by adding to it:
//
//   - tells the working folder and the machine of each session that has one
//     folder (session.folder). One in several folders gets none;
//   - records each session whose files an archive removed as removed
//     (session.removed), at the archive's time. Nothing brings one back after
//     this, so it first lists them, changes nothing and stops: the person runs
//     it again with -archived-are-removed. One archived before 0.7.2 lost no
//     file, and is an ordinary session again.
//
// And in jobs.db, in one transaction: each agent's key loses removeSession,
// which no turn could do before.
//
// It refuses while agentbus runs on the folder, and while a turn has started
// and not ended. It removes nothing. A stop at any point is finished by running
// it again, and a run after that changes nothing. It copies jobs.db beside
// itself first: that is the way back, since 0.7.4 passes over what is added to
// events.db. It prints ids, names and counts, never a key's value: control
// keeps none.
//
// Nothing else in AgentBus knows the older shape.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/staysup/agentbus/clock"
)

func main() {
	f := flag.NewFlagSet("upgrade075", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	archived := f.Bool("archived-are-removed", false, "")
	if err := f.Parse(os.Args[1:]); err != nil || f.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: upgrade075 [-archived-are-removed] DATA-FOLDER\n\nThe data folder of agentbus up or agentbus server, such as ~/.local/share/agentbus. Stop agentbus first.\n-archived-are-removed: go on when sessions are archived. They are removed for good. Without it, the program lists them and stops.")
		os.Exit(2)
	}
	if err := run(f.Arg(0), *archived, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade075: "+err.Error())
		os.Exit(1)
	}
}

func run(home string, archived bool, out io.Writer) error {
	return (&upgrade{home: home, archived: archived, out: out, clock: clock.Now}).run()
}
