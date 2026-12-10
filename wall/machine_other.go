//go:build !darwin

package wall

// machineWrites are the paths every walled turn writes on this machine,
// whatever its agent: none off macOS. A test sets it.
var machineWrites = func() []Rooted { return nil }
