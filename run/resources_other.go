//go:build !darwin && !linux

package run

import "os"

// peakMemory is unknown here: only Linux and macOS give a peak this code
// reads.
func peakMemory(*os.ProcessState) *int64 { return nil }
