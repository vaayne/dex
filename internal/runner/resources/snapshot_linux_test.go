package resources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUserSeesCgroupResourceLimits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, memory, current, quota, usage string
		used, total, busy, capacity         uint64
	}{
		{"limited", "1024", "512", "50000 100000", "usage_usec 2500000\nuser_usec 1", 512, 1024, 2500, 5000},
		{"over memory limit", "1024", "2048", "100000 100000", "usage_usec 0", 1024, 1024, 0, 10000},
		{"unlimited", "max", "512", "max 100000", "usage_usec 1", 768, 1024, 2, 10},
		{"invalid values", "18446744073709551616", "512", "10000 0", "usage_usec 1", 768, 1024, 2, 10},
		{"invalid usage", "1024", "-1", "50000 100000", "usage_usec -1", 768, 1024, 2, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for name, value := range map[string]string{
				"memory.max": tc.memory, "memory.current": tc.current, "cpu.max": tc.quota, "cpu.stat": tc.usage,
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(value+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			s := Snapshot{MemoryUsed: new(uint64(768)), MemoryTotal: new(uint64(1024)), BusyTicks: new(uint64(2)), TotalTicks: new(uint64(10))}
			applyCgroupLimits(&s, os.DirFS(root), 10_000_000)
			if *s.MemoryUsed != tc.used || *s.MemoryTotal != tc.total || *s.BusyTicks != tc.busy || *s.TotalTicks != tc.capacity {
				t.Fatalf("got memory %d/%d and CPU %d/%d, want memory %d/%d and CPU %d/%d", *s.MemoryUsed, *s.MemoryTotal, *s.BusyTicks, *s.TotalTicks, tc.used, tc.total, tc.busy, tc.capacity)
			}
		})
	}
}
