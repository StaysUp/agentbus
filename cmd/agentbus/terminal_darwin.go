package main

import "golang.org/x/sys/unix"

// termiosGet is the ioctl that reads a terminal's settings: it fails on
// anything that is not a terminal, /dev/null included.
const termiosGet = unix.TIOCGETA
