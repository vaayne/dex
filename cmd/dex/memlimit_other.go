//go:build !linux

package main

func hostMemoryBytes() int64 { return 0 }
