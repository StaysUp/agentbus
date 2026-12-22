//go:build !darwin

package wall

// machineWrites are the paths every walled turn writes on this machine,
// whatever its agent: none off macOS. A test sets it.
var machineWrites = func() []Rooted { return nil }

// MachinePath are the folders a walled turn's PATH holds just ahead of
// /usr/bin on this machine: none off macOS.
func MachinePath() []string { return nil }
