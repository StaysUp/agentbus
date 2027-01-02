// Command upgrade080 gives a record of agentbus 0.7.8 the shape 0.8.0 reads. It
// comes with the 0.8.0 release. A person runs it once, with agentbus stopped,
// on the data folder and on the runner's folder:
//
//	upgrade080 ~/.local/share/agentbus ~/.local/share/agentbus-runner
//
// The record is the file events.db. From 0.8.0 a large one takes about half the room:
// a call's lists are kept in runs that calls share, and pieces and the large
// fields of events are compressed. Every hash and every size stays that of the raw
// bytes, and every event, call, reply and piece reads back byte for byte.
//
// This program writes the new record beside the old one, checks every row of it
// against the old one, and only then puts it in place with a rename. The old record
// is never changed: it stays beside the new one as events.db.before-0.8.0,
// for the person to remove. It refuses while agentbus runs, and without room on the disk. A
// stop at any point leaves the old record in place, and a second run starts again.
//
// Nothing else in AgentBus knows the older shape.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/store"
)

const usage = "usage: upgrade080 FOLDER...\n\n" +
	"Each FOLDER holds a record, events.db: the data folder of agentbus up or agentbus server,\n" +
	"such as ~/.local/share/agentbus, or a runner's folder. Stop agentbus first."

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	for _, a := range os.Args[1:] {
		if a == "" || a[0] == '-' {
			fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
	}
	var stop atomic.Bool
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() { <-sigs; stop.Store(true) }()
	u := &upgrade{out: os.Stdout, free: store.DiskFree, now: clock.Now, stop: stop.Load}
	if err := u.run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade080: "+err.Error())
		os.Exit(1)
	}
}

// recordIn is the record in folder: a runner's folder keeps it in state.
func recordIn(folder string) (string, error) {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return "", err
	}
	for _, p := range []string{filepath.Join(abs, "events.db"), filepath.Join(abs, "state", "events.db")} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s holds no record (events.db): name the data folder of agentbus up or agentbus server, or a runner's folder. Nothing was changed", folder)
}

func (u *upgrade) say(format string, args ...any) { fmt.Fprintf(u.out, format+"\n", args...) }
