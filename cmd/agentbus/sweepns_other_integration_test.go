//go:build integration && !linux

package main

import "testing"

// leftInNamespace: a user namespace is Linux's, so no runner left a process
// in one here.
func leftInNamespace(*testing.T, []string) int { return 0 }
