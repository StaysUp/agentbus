// Command upgrade083 makes files of the texts that agents of agentbus 0.7.8 to
// 0.8.2 hold in their memory. It comes with the 0.8.3 release. A person whose
// agents have such texts runs it once, with agentbus stopped, on the data folder:
//
//	upgrade083 ~/.local/share/agentbus
//
// Those releases kept each text in the agent's own row of jobs.db. From 0.8.3 the
// row names each file by its path, hash and size, and the bytes are in control's
// file store, the folder files of the data folder. This program puts each text in
// the store, then names it in the row, as a PUT of the file does: the agent's
// version moves up by one, and the record gets the change.
//
// It looks at every agent before it writes. One text that 0.8.3 cannot name as a
// file stops it there: it says which agent and which path, and the folder is as it
// was, so the release the person had starts on it still. It refuses while agentbus
// runs. It copies jobs.db beside itself first: that is the way back. The
// bytes of every text go in the store first, and then every row changes in one
// transaction. So a stop at any point leaves each row as it was, or has them all
// changed, and a second run starts from the beginning. A stopped run's copy of
// jobs.db stays. It is whole, and the person may remove it. A run with nothing to do
// changes nothing. It prints names, ids, paths and counts,
// never a text. An agent that was removed keeps its texts in its row.
//
// Nothing else in AgentBus knows the older form, but for control's refusal to start
// on it (queue.HoldsMemory).
package main

import (
	"fmt"
	"os"

	"github.com/staysup/agentbus/clock"
)

const usage = "usage: upgrade083 DATA-FOLDER\n\n" +
	"The data folder of agentbus up or agentbus server, such as ~/.local/share/agentbus. Stop agentbus first."

func main() {
	if len(os.Args) != 2 || os.Args[1] == "" || os.Args[1][0] == '-' {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := (&upgrade{home: os.Args[1], out: os.Stdout, now: clock.Now}).run(); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade083: "+err.Error())
		os.Exit(1)
	}
}
