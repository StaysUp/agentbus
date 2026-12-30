package main

import (
	"strings"
	"testing"
)

// The usage line for open offers only what open accepts: -listen is retired
// since 0.6.15 and open refuses it, so copying the line must not fail.
func TestUsageOffersNoRetiredOpenFlag(t *testing.T) {
	for _, line := range strings.Split(usage, "\n") {
		if strings.Contains(line, "agentbus open") && strings.Contains(line, "-listen") {
			t.Errorf("usage offers a retired flag of open: %q", line)
		}
	}
}

// When the address file cannot be written, the service log must not point at
// the retired -listen flag of open.
func TestAddressFileFailureAdvice(t *testing.T) {
	if strings.Contains(addressFileFailed, "-listen") {
		t.Errorf("the advice names a retired flag: %q", addressFileFailed)
	}
	// open asks the socket, not the address file, so a failed write must not
	// tell people open cannot find the service.
	if strings.Contains(addressFileFailed, "open") {
		t.Errorf("the line says something about open, which does not read the file: %q", addressFileFailed)
	}
}
