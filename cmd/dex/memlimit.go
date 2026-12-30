package main

import (
	"bytes"
	"log/slog"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

const (
	autoMemLimitMaxHost = 2 << 30
	autoMemLimitMin     = 128 << 20
	autoMemLimitMax     = 512 << 20
)

func autoMemoryLimit(totalBytes int64) int64 {
	if totalBytes <= 0 || totalBytes > autoMemLimitMaxHost {
		return 0
	}
	return min(max(totalBytes*30/100, autoMemLimitMin), autoMemLimitMax)
}

func parseMeminfoTotal(data []byte) int64 {
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		rest, ok := bytes.CutPrefix(line, []byte("MemTotal:"))
		if !ok {
			continue
		}
		fields := strings.Fields(string(rest))
		if len(fields) == 0 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || kb <= 0 {
			return 0
		}
		return kb * 1024
	}
	return 0
}

func parseCgroupMemoryMax(data []byte) int64 {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "max" {
		return 0
	}
	v, err := strconv.ParseInt(text, 10, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func configureMemoryLimit() {
	if os.Getenv("GOMEMLIMIT") != "" || debug.SetMemoryLimit(-1) != math.MaxInt64 {
		return
	}
	limit := autoMemoryLimit(hostMemoryBytes())
	if limit <= 0 {
		return
	}
	debug.SetMemoryLimit(limit)
	slog.Info("configured automatic Go memory limit", "limit_mb", limit/(1<<20))
}
