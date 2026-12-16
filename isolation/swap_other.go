//go:build !darwin && !linux

package isolation

import (
	"errors"
	"os"
)

// No swap on this system: a running turn's update is refused (ErrNoSwap).
func renameSwap(*os.File, string, *os.File, string) error  { return errors.ErrUnsupported }
func renamePlace(*os.File, string, *os.File, string) error { return errors.ErrUnsupported }
func diskOf(string) (uint64, error)                        { return 0, errors.ErrUnsupported }
