package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/testutil/fakecodex"
)

func newQuotaCatalog(t *testing.T, bin string) *Catalog {
	t.Helper()
	c := newCatalog(false)
	home := t.TempDir()
	c.hostEnv = newToolEnv(home, map[string]string{"PATH": bin, "HOME": home}, nil)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestUserSharesQuota(t *testing.T) {
	t.Parallel()
	count := filepath.Join(t.TempDir(), "count")
	bin, _ := writeFakeCodex(t, &fakecodex.Behavior{
		RateLimitCountFile: count,
		RateLimits: map[string]any{
			"limitId": "codex", "planType": "Pro",
			"primary": map[string]any{"usedPercent": 79.999, "windowDurationMins": 60},
		},
	})
	c := newQuotaCatalog(t, bin)
	p := ProviderSettings{ID: "test", Command: "oar", API: "oar", Args: "codex", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		q, err := c.CLIQuota(t.Context(), p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(q.Windows) != 1 || q.Windows[0].UsedPercent >= 80 {
			t.Errorf("79.999%% caused a warning or was missing: %+v", q)
		}
	}
	if b, err := os.ReadFile(count); err != nil || string(b) != "x\n" {
		t.Fatalf("expected one account read, got %q (%v)", b, err)
	}
}

func TestUserQuotaFreshnessAndRetry(t *testing.T) {
	t.Parallel()
	count := filepath.Join(t.TempDir(), "count")
	available := fakecodex.Behavior{
		RateLimitCountFile: count,
		RateLimits: map[string]any{
			"limitId": "codex", "planType": "Pro", "rateLimitReachedType": "limit",
			"primary": map[string]any{"usedPercent": 80, "windowDurationMins": 60},
		},
	}
	bin, state := writeFakeCodex(t, &available)
	c := newQuotaCatalog(t, bin)
	p := ProviderSettings{ID: "test", Command: "oar", API: "oar", Args: "codex", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	read := func(mode string, want int, failed bool) CLIQuota {
		t.Helper()
		q, err := c.ReadQuota(t.Context(), p.ID, "", mode)
		if (err != nil) != failed {
			t.Fatalf("%s: %v", mode, err)
		}
		b, _ := os.ReadFile(count)
		if len(b) != want*2 {
			t.Fatalf("%s: %q, want %d", mode, b, want)
		}
		return q
	}
	age := func(d time.Duration) {
		c.mu.Lock()
		defer c.mu.Unlock()
		q := &c.custom[p.ID].quota.snapshot
		q.CheckedAt = time.Now().Add(-d).UnixMilli()
	}
	read("cached", 0, false)
	read("current", 1, false)
	read("refresh", 1, false)
	age(30 * time.Second)
	read("refresh", 2, false)
	age(9 * time.Minute)
	read("current", 2, false)
	age(10 * time.Minute)
	read("other", 2, false)
	read("current", 3, false)
	age(30 * time.Minute)
	if q := read("other", 4, false); !q.RateLimited || q.Windows[0].UsedPercent != 80 {
		t.Fatal(q)
	}

	// A rejected credential preserves the last reading and slows automatic retries.
	rewriteFakeCodexBehavior(t, state, fakecodex.Behavior{
		RateLimitCountFile: count,
		RateLimitsError:    &fakecodex.RPCError{Message: "authentication required"},
	})
	for i, minutes := range []int64{10, 20, 40, 60, 60} {
		age(time.Hour)
		c.mu.Lock()
		snapshot := &c.custom[p.ID].quota.snapshot
		snapshot.FailedAt = 0
		snapshot.RetryAt = 0
		c.mu.Unlock()
		read("current", 5+i, true)
		q := read("cached", 5+i, false)
		if q.RetryAt-q.FailedAt != minutes*60000 || q.CheckedAt == 0 || len(q.Windows) != 1 {
			t.Fatal(q)
		}
		read("current", 5+i, true)
	}
	rewriteFakeCodexBehavior(t, state, available)
	c.mu.Lock()
	c.custom[p.ID].quota.snapshot.FailedAt -= 31000
	c.mu.Unlock()
	if q := read("refresh", 10, false); q.FailedAt != 0 || q.RetryAt != 0 {
		t.Fatal(q)
	}
}
