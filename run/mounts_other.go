//go:build !darwin && !linux

package run

import "errors"

// farMounts cannot be read here, so no call is marked.
func farMounts() ([]string, error) { return nil, errors.New("run: mounts cannot be read here") }
