//go:build darwin || linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
)

func peakRSS() int64 {
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) != nil {
		return -1
	}
	if runtime.GOOS == "linux" {
		return usage.Maxrss * 1024
	}
	return usage.Maxrss
}

func hardware() (string, int64) {
	cpu, ram := "unknown", int64(-1)
	if runtime.GOOS == "darwin" {
		if b, err := exec.Command("/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil {
			cpu = strings.TrimSpace(string(b))
		}
		if b, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output(); err == nil {
			fmt.Sscan(string(b), &ram)
		}
	} else {
		info, _ := os.ReadFile("/proc/cpuinfo")
		for _, line := range strings.Split(string(info), "\n") {
			if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == "model name" {
				cpu = strings.TrimSpace(value)
				break
			}
		}
		info, _ = os.ReadFile("/proc/meminfo")
		var kb int64
		if n, _ := fmt.Sscanf(string(info), "MemTotal: %d", &kb); n == 1 {
			ram = kb * 1024
		}
	}
	return cpu, ram
}
