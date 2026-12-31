package harness

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserResumeStartsOneScheduler(t *testing.T) {
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := OpenHarness(ctx, store, Options{Registry: CreateRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close(ctx) }()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { h.Resume() })
	}
	wg.Wait()
	h.Resume()
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	if got := strings.Count(string(buf[:n]), "harness.(*harness).schedule"); got != 1 {
		t.Fatalf("scheduler goroutines = %d, want 1", got)
	}
}
