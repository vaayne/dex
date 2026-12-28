package engine

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestUserConcurrentStopKeepsOneReceiptAfterReopen(t *testing.T) {
	t.Parallel()
	// Given a non-idempotent command and a queued input.
	cfg := Config{DataDir: t.TempDir(), Home: t.TempDir()}
	a := coreEngine(t, cfg)
	ref := coreCreate(t, a, "alpha", coreOptions("bash"))
	const command = "echo once >> actions; touch started; while :; do sleep 1; done"
	active := coreSubmit(t, a, ref, "active", command, "bash")
	dir := filepath.Join(cfg.DataDir, "agents", "alpha", "workspace")
	coreFile(t, filepath.Join(dir, "started"))
	queued := coreSubmit(t, a, ref, "queued", "do not run", "echo")
	// When two callers stop the session concurrently and the process reopens.
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		wg.Go(func() {
			<-start
			if err := a.StopSession(t.Context(), ref); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	first, pending := coreWait(t, active), coreWait(t, queued)
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	b := coreEngine(t, cfg)
	replay := coreSubmit(t, b, ref, "active", command, "bash")
	// Then the settled receipt survives and the external action occurs only once.
	if replay.ID != active.ID {
		t.Fatalf("receipt changed %v -> %v", active.ID, replay.ID)
	}
	got := coreWait(t, replay)
	data, err := os.ReadFile(filepath.Join(dir, "actions"))
	if err != nil || string(data) != "once\n" || !first.Equal(got) || first.Status != "unanswered" || pending.Reason != "aborted" {
		t.Fatalf("active=%+v queued=%+v replay=%+v actions=%q err=%v", first, pending, got, data, err)
	}
	t.Logf("active=%s queued=%s replay=%s actions=%q", first.Status, pending.Reason, got.Status, data)
}
