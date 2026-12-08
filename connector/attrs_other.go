//go:build !darwin && !linux

package connector

import "os"

// copyAttrs carries nothing where AgentBus reads no extended attributes.
func copyAttrs(in, out *os.File) bool { return true }
