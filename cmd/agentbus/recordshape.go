package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// recordsUpgraded refuses to go on when a record in one of folders is not of
// the shape this release reads. It writes nothing. The sentence names the
// program that upgrades one, upgrade080, which ships with this release
// (tools/upgrade080), and every folder that needs it, so one run does them all.
func recordsUpgraded(folders ...string) error {
	var old []string
	for _, f := range folders {
		switch err := store.CheckShape(filepath.Join(f, "events.db")); {
		case errors.Is(err, store.ErrOldShape):
			old = append(old, shellQuote(f))
		case errors.Is(err, store.ErrOtherShape):
			return fmt.Errorf("the record in %s is of a release this one does not know, such as a later one: start the release that wrote it", f)
		case err != nil:
			return err
		}
	}
	if len(old) == 0 {
		return nil
	}
	return fmt.Errorf("the record in %s is from before agentbus 0.8.0: stop agentbus, run upgrade080, which comes with this release (%s %s), then start again",
		strings.Join(old, " and "), upgradeProgram("upgrade080", self()), strings.Join(old, " "))
}

// agentTextsMoved refuses to go on when an agent in the data folder home still has
// the texts of its memory in its row, as 0.7.8 to 0.8.2 kept them. It writes
// nothing. It is asked last, of a folder whose shapes are this release's, and names
// upgrade083 (tools/upgrade083). A folder with no such text needs no step.
func agentTextsMoved(home string) error {
	path := filepath.Join(home, "jobs.db")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if old, err := queue.HoldsMemory(path); err != nil || !old {
		return err
	}
	return fmt.Errorf("the data folder %s has agents whose memory files are kept as before agentbus 0.8.3: stop agentbus, run upgrade083, which comes with this release (%s %s), then start again",
		home, upgradeProgram("upgrade083", self()), shellQuote(home))
}

// upgradeProgram is the upgrade program name as the person can run it: by its path
// when it is beside the program bin, as every install puts it, since that folder is
// often not on PATH. It is quoted for a shell, as every folder in the command is.
func upgradeProgram(name, bin string) string {
	path := filepath.Join(filepath.Dir(bin), name)
	if info, err := os.Stat(path); bin == "" || err != nil || !info.Mode().IsRegular() {
		return name
	}
	return shellQuote(path)
}
