//go:build !darwin && !linux

package proctag

// list cannot read processes on this system: nothing is found, and nothing
// is stopped by tag.
func list() ([]Proc, error) { return nil, ErrUnsupported }
