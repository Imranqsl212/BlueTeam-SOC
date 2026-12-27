//go:build darwin || linux

package serviceinbox

import "syscall"

func availableBytes(dir string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	size := uint64(stat.Bsize)
	if size == 0 || uint64(stat.Bavail) > ^uint64(0)/size {
		return 0, ErrSpaceCheck
	}
	return uint64(stat.Bavail) * size, nil
}
