// Windows companion for bluesoc-agent. No network client, service or system
// process enumeration. A single requested PID is pinned to its original handle.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"unsafe"

	"bluesoc/internal/wincollector"
	"golang.org/x/sys/windows"
)

type host struct{}
type selected struct {
	handle  windows.Handle
	process wincollector.Process
}

func (p *selected) Close() { windows.CloseHandle(p.handle) }
func (p *selected) Poll() (*wincollector.Process, error) {
	status, err := windows.WaitForSingleObject(p.handle, 0)
	if err != nil {
		return nil, err
	}
	switch status {
	case windows.WAIT_OBJECT_0:
		return nil, nil
	case uint32(windows.WAIT_TIMEOUT):
		return &p.process, nil
	}
	return nil, errors.New("process status unavailable")
}
func (host) Open(pid uint32) (wincollector.Probe, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return nil, err
	}
	var start, exit, kernel, user windows.Filetime
	var path [32768]uint16
	size := uint32(len(path))
	if windows.GetProcessTimes(h, &start, &exit, &kernel, &user) != nil || windows.QueryFullProcessImageName(h, 0, &path[0], &size) != nil || size == 0 || size > uint32(len(path)) {
		windows.CloseHandle(h)
		return nil, errors.New("cannot identify selected process")
	}
	return &selected{h, wincollector.Process{PID: pid, StartedMicros: start.Nanoseconds() / 1000, Name: filepath.Base(windows.UTF16ToString(path[:size]))}}, nil
}

var (
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	cpuTimes      = kernel32.NewProc("GetSystemTimes")
	memoryStatus  = kernel32.NewProc("GlobalMemoryStatusEx")
	processMemory = kernel32.NewProc("K32GetProcessMemoryInfo")
)

func ticks(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
func (host) Metrics(system bool, dir string) wincollector.Metrics {
	var m wincollector.Metrics
	var start, exit, kernel, user windows.Filetime
	self := windows.CurrentProcess()
	// PROCESS_MEMORY_COUNTERS has two DWORDs followed by eight SIZE_T fields.
	var pm struct {
		Size, Faults uint32
		Peak         uintptr
		Rest         [7]uintptr
	}
	pm.Size = uint32(unsafe.Sizeof(pm))
	if windows.GetProcessTimes(self, &start, &exit, &kernel, &user) == nil {
		if ok, _, _ := processMemory.Call(uintptr(self), uintptr(unsafe.Pointer(&pm)), uintptr(pm.Size)); ok != 0 {
			m.UserMS = ticks(user) / 10000
			m.KernelMS = ticks(kernel) / 10000
			m.PeakBytes = uint64(pm.Peak)
		}
	}
	if !system {
		return m
	}
	var idle windows.Filetime
	if ok, _, _ := cpuTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		m.TotalTicks = ticks(kernel) + ticks(user)
		m.IdleTicks = ticks(idle)
	}
	// MEMORYSTATUSEX includes five more 64-bit fields after available RAM.
	var mem struct {
		Size, Load       uint32
		Total, Available uint64
		Rest             [5]uint64
	}
	mem.Size = uint32(unsafe.Sizeof(mem))
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&mem))); ok != 0 {
		m.RAM = mem.Total
		m.AvailableRAM = mem.Available
	}
	if name, err := windows.UTF16PtrFromString(dir); err == nil {
		var free, total, all uint64
		if windows.GetDiskFreeSpaceEx(name, &free, &total, &all) == nil {
			m.Disk = total
			m.AvailableDisk = free
		}
	}
	return m
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if slices.Contains(os.Args[1:], "--run") {
		// The transport keeps this pipe open while it owns the collector.
		// It never carries commands or telemetry.
		go func() { var b [1]byte; _, _ = os.Stdin.Read(b[:]); cancel() }()
	}
	if err := wincollector.Run(ctx, os.Args[1:], host{}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
