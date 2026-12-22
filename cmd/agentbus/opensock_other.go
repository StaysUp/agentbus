//go:build !darwin && !linux

package main

import "net"

// kernelPeerUID is nil here: with no peer check, no socket is made
// (listenOpenSocket), and up says so. Windows is for later.
var kernelPeerUID func(net.Conn) (int, error)
