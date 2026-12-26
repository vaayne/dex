package resources

import (
	"bufio"
	"iter"
	"os"
	"strconv"
	"strings"
)

// Each file is optional. Stop reading large per-core files after the first match.
func lines(file *os.File, err error) iter.Seq[string] {
	return func(yield func(string) bool) {
		if err != nil {
			return
		}
		defer file.Close()
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			if !yield(scanner.Text()) {
				return
			}
		}
	}
}

func collect(s *Snapshot) {
	for line := range lines(os.Open("/etc/os-release")) {
		if name, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			s.System = strings.Trim(name, "\"'")
			break
		}
	}
	for line := range lines(os.Open("/proc/cpuinfo")) {
		k, v, _ := strings.Cut(line, ":")
		switch strings.TrimSpace(k) {
		case "model name", "Hardware", "Processor":
			s.Processor = strings.TrimSpace(v)
		}
		if s.Processor != "" {
			break
		}
	}
	for line := range lines(os.Open("/proc/stat")) {
		s.BusyTicks, s.TotalTicks = cpuTicks(strings.Fields(line))
		break
	}
	var available *uint64
	for line := range lines(os.Open("/proc/meminfo")) {
		f := strings.Fields(line)
		if len(f) != 3 || f[2] != "kB" {
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			s.MemoryTotal = new(n * 1024)
		case "MemAvailable:":
			available = new(n * 1024)
		}
		if available != nil && s.MemoryTotal != nil {
			break
		}
	}
	if available != nil && s.MemoryTotal != nil && *available <= *s.MemoryTotal {
		s.MemoryUsed = new(*s.MemoryTotal - *available)
	}
	for line := range lines(os.Open("/proc/net/dev")) {
		name, data, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "lo" {
			continue
		}
		f := strings.Fields(data)
		if len(f) < 9 {
			continue
		}
		rx, e1 := strconv.ParseUint(f[0], 10, 64)
		tx, e2 := strconv.ParseUint(f[8], 10, 64)
		if e1 == nil && e2 == nil {
			s.addTraffic(rx, tx)
		}
	}
}

func cpuTicks(f []string) (busy, total *uint64) {
	if len(f) < 9 || f[0] != "cpu" {
		return nil, nil
	}
	// Guest time is already in user and nice. Count I/O wait as idle.
	var sum, idle uint64
	for i, v := range f[1:9] {
		ticks, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return nil, nil
		}
		sum += ticks
		if i == 3 || i == 4 {
			idle += ticks
		}
	}
	return new(sum - idle), new(sum)
}
