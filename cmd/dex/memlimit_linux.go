//go:build linux

package main

import "os"

func hostMemoryBytes() int64 {
	var total int64
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		total = parseMeminfoTotal(data)
	}
	if data, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if cg := parseCgroupMemoryMax(data); cg > 0 && (total <= 0 || cg < total) {
			total = cg
		}
	}
	return total
}
