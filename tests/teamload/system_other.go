//go:build !darwin && !linux

package main

import "os/exec"

func isolateDatabaseSignals(*exec.Cmd) {}

func available() int64        { return -1 }
func process() (int64, int64) { return -1, -1 }
