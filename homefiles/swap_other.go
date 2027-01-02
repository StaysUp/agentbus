//go:build !linux && !darwin

package homefiles

import "errors"

// swapNames: no such call here, so what is at a place is moved first.
func swapNames(int, string, int, string) error { return errors.ErrUnsupported }
