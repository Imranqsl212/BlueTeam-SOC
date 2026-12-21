//go:build !darwin && !linux && !windows

package fleet

import "errors"

func publishLegacy(_, _ string) error {
	return errors.New("atomic fleet rollback publication unavailable on this platform")
}
