package cliproc

import (
	"errors"
	"strings"
	"sync"
	"syscall"
	"time"
)

// WaitGroupExit lets the new parent reap children without signaling the group again.
func WaitGroupExit(group int) bool {
	if !GroupExists(group) {
		return true
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			return !GroupExists(group)
		case <-poll.C:
			if !GroupExists(group) {
				return true
			}
		}
	}
}

func GroupExists(group int) bool {
	// A saved group can belong to another process after a restart. Only test for it.
	return !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH)
}

// StderrLimit bounds the retained stderr tail in bytes.
const StderrLimit = 8 << 10

// StderrTail is a thread-safe bounded buffer retaining the last StderrLimit bytes of stderr.
type StderrTail struct {
	mu  sync.Mutex
	buf []byte
}

func (b *StderrTail) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const size = StderrLimit
	n := len(data)
	if n >= size {
		b.buf = append(b.buf[:0], data[n-size:]...)
	} else {
		if extra := len(b.buf) + n - size; extra > 0 {
			b.buf = b.buf[:copy(b.buf, b.buf[extra:])]
		}
		b.buf = append(b.buf, data...)
	}
	return n, nil
}

func (b *StderrTail) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.ToValidUTF8(string(b.buf), "?")
}
