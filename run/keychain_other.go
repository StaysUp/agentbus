//go:build !darwin

package run

// machineHomeLinks are folders of the person's home that every session home
// of a WallHome harness links to on its own login: none off macOS.
var machineHomeLinks []string

// KeychainHas says nothing off macOS, which has no login Keychain.
func KeychainHas(home, item string) (found, known bool) { return false, false }
