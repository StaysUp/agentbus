//go:build !agentbustest

package run

// testBuild is whether this is the binary the cross-process tests build
// (-tags agentbustest): see turnTempRoot.
const testBuild = false
