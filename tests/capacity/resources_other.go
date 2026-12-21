//go:build !darwin && !linux

package main

func availableBytes() int64   { return -1 }
func process() (int64, int64) { return -1, -1 }
