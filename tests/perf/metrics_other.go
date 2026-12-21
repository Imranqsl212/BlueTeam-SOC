//go:build !darwin && !linux

package main

func peakRSS() int64            { return -1 }
func hardware() (string, int64) { return "unknown", -1 }
