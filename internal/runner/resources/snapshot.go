// Package resources reads a single host sample without opening a workspace.
package resources

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// Snapshot uses bytes for capacity and cumulative counters for rates. The
// controller supplies Generation independently of the enrollment credential.
type Snapshot struct {
	Generation    string  `json:"generation"`
	SampledAt     int64   `json:"sampledAt"`
	OS            string  `json:"os"`
	Arch          string  `json:"arch"`
	System        string  `json:"system,omitempty"`
	Processor     string  `json:"processor,omitempty"`
	Cores         int     `json:"cores"`
	BusyTicks     *uint64 `json:"busyTicks,omitempty"`
	TotalTicks    *uint64 `json:"totalTicks,omitempty"`
	MemoryUsed    *uint64 `json:"memoryUsed,omitempty"`
	MemoryTotal   *uint64 `json:"memoryTotal,omitempty"`
	DiskFree      *uint64 `json:"diskFree,omitempty"`
	DiskTotal     *uint64 `json:"diskTotal,omitempty"`
	ReceivedBytes *uint64 `json:"receivedBytes,omitempty"`
	SentBytes     *uint64 `json:"sentBytes,omitempty"`
}

func Read(root string) Snapshot {
	s := Snapshot{OS: runtime.GOOS, Arch: runtime.GOARCH, Cores: runtime.NumCPU(), SampledAt: time.Now().UnixMilli()}
	collect(&s)
	if filepath.IsAbs(root) {
		disk(&s, root)
	}
	return s
}

// Validate limits data from a remote Agent before it reaches the browser.
func (s *Snapshot) Validate() error {
	if s.SampledAt <= 0 || s.SampledAt > 253402300799999 || s.Cores <= 0 || s.Cores > 1<<20 {
		return errors.New("invalid machine sample")
	}
	s.OS = label(s.OS)
	s.Arch = label(s.Arch)
	if s.OS == "" || s.Arch == "" {
		return errors.New("invalid machine platform")
	}
	s.System = label(s.System)
	s.Processor = label(s.Processor)
	s.MemoryUsed, s.MemoryTotal = portion(s.MemoryUsed, s.MemoryTotal)
	s.DiskFree, s.DiskTotal = portion(s.DiskFree, s.DiskTotal)
	s.BusyTicks, s.TotalTicks = portion(s.BusyTicks, s.TotalTicks)
	s.ReceivedBytes = counter(s.ReceivedBytes)
	s.SentBytes = counter(s.SentBytes)
	return nil
}

func label(v string) string {
	if len(v) > 256 || strings.ContainsAny(strings.ReplaceAll(v, "GNU/Linux", "Linux"), `/\`) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return ""
	}
	return v
}

// Keep integer counters exact in JavaScript.
func counter(n *uint64) *uint64 {
	if n != nil && *n > 1<<53-1 {
		return nil
	}
	return n
}

func portion(value, total *uint64) (*uint64, *uint64) {
	if counter(total) == nil || *total == 0 {
		return nil, nil
	}
	if value != nil && *value > *total {
		return nil, total
	}
	return value, total
}

func (s *Snapshot) addTraffic(rx, tx uint64) {
	if s.ReceivedBytes == nil {
		s.ReceivedBytes = new(uint64)
		s.SentBytes = new(uint64)
	}
	*s.ReceivedBytes += rx
	*s.SentBytes += tx
}
