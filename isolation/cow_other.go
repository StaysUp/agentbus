//go:build !linux && !darwin

package isolation

// cowFile: this OS's copy makes no copy-on-write copies.
func cowFile(string, string) string { return "this OS makes no copy-on-write copies" }
