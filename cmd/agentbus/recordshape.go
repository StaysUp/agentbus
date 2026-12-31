package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
			old = append(old, strconv.Quote(f))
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
		strings.Join(old, " and "), upgradeProgram(self()), strings.Join(old, " "))
}

// upgradeProgram is upgrade080 as the person can run it: by its path when it is
// beside the program bin, as every install puts it, since that folder is often
// not on PATH.
func upgradeProgram(bin string) string {
	const name = "upgrade080"
	path := filepath.Join(filepath.Dir(bin), name)
	if info, err := os.Stat(path); bin == "" || err != nil || !info.Mode().IsRegular() {
		return name
	}
	return strconv.Quote(path)
}
