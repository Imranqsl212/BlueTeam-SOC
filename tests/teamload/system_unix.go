//go:build darwin || linux

package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

// Terminal interrupts stop the driver first. Keep its private database
// available for the final read until cluster.stop signals it directly.
func isolateDatabaseSignals(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func available() int64 {
	var fs syscall.Statfs_t
	if syscall.Statfs("/tmp", &fs) != nil {
		return -1
	}
	return int64(fs.Bavail) * int64(fs.Bsize)
}
func process() (cpu int64, peak int64) {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return -1, -1
	}
	peak = u.Maxrss
	if runtime.GOOS == "linux" {
		peak *= 1024
	}
	return u.Utime.Nano() + u.Stime.Nano(), peak
}
