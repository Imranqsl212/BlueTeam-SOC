//go:build darwin || linux

package main

import (
	"runtime"
	"syscall"
)

func availableBytes() int64 {
	var fs syscall.Statfs_t
	if syscall.Statfs("/tmp", &fs) != nil {
		return -1
	}
	return int64(fs.Bavail) * int64(fs.Bsize)
}

func process() (cpuNS, peakBytes int64) {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return -1, -1
	}
	peakBytes = u.Maxrss
	if runtime.GOOS == "linux" {
		peakBytes *= 1024
	}
	return u.Utime.Nano() + u.Stime.Nano(), peakBytes
}
