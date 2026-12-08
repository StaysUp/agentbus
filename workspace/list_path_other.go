//go:build !linux && !darwin

package workspace

func listPathTooLong(string) bool { return false }
