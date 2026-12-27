//go:build !darwin && !linux && !windows

package app

import "errors"

func serviceFreeBytes(string) (uint64, error) {
	return 0, errors.New("the service input disk check is unavailable on this platform")
}
