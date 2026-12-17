package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestUserSharesQuota(t *testing.T) {
	t.Parallel()
	// Given a saved CLI that counts only account reads.
	c := newCatalog(false)
	defer c.Close()
	command := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(command, []byte(`#!/bin/sh
if [ "$1 $2" = "account usage" ]; then
 echo x >> "$0.count"
 echo '[{"runtimeId":"demo","accountUsage":{"kind":"available","windows":[{"usedRatio":0.79999}]}}]'
else
 echo '[]'
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	p := ProviderSettings{ID: "test", Command: command, API: "oar", Args: "demo", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	// When two views read the same account.
	for range 2 {
		q, err := c.CLIQuota(t.Context(), p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if q.Windows[0].UsedPercent >= 80 {
			t.Errorf("79.999%% caused a warning: %v", q)
		}
	}
	// Then the CLI runs once.
	if b, err := os.ReadFile(command + ".count"); err != nil || string(b) != "x\n" {
		t.Fatalf("expected one account read, got %q (%v)", b, err)
	}
}

func TestUserQuotaFreshnessAndRetry(t *testing.T) {
	t.Parallel()
	// Given a real probe that can require login after a success.
	c := newCatalog(false)
	defer c.Close()
	command := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(command, []byte(`#!/bin/sh
if [ "$1 $2" = "account usage" ]; then
 echo x >> "$0.count"
 kind=available
 if [ -f "$0.failed" ];then kind=reauth_required;fi
 echo '[{"runtimeId":"demo","accountUsage":{"kind":"'$kind'","rateLimited":true,"windows":[{"usedRatio":0.8}]}}]'
else
 echo '[]'
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	p := ProviderSettings{ID: "test", Command: command, API: "oar", Args: "demo", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	read := func(mode string, want int, failed bool) CLIQuota {
		t.Helper()
		q, err := c.ReadQuota(t.Context(), p.ID, "", mode)
		if (err != nil) != failed {
			t.Fatalf("%s: %v", mode, err)
		}
		b, _ := os.ReadFile(command + ".count")
		if len(b) != want*2 {
			t.Fatalf("%s: %q, want %d", mode, b, want)
		}
		t.Logf("%s: %d account usage processes", mode, want)
		return q
	}
	// Set the age of the saved snapshot without waiting for wall time.
	age := func(d time.Duration) {
		c.mu.Lock()
		defer c.mu.Unlock()
		q := &c.custom[p.ID].quota.snapshot
		q.CheckedAt = time.Now().Add(-d).UnixMilli()
	}
	// When the Owner switches views or refreshes during cooldown.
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
	// Then a failed check preserves the last reading and slows automatic retries.
	if err := os.WriteFile(command+".failed", nil, 0600); err != nil {
		t.Fatal(err)
	}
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
	if err := os.Remove(command + ".failed"); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.custom[p.ID].quota.snapshot.FailedAt -= 31000
	c.mu.Unlock()
	if q := read("refresh", 10, false); q.FailedAt != 0 || q.RetryAt != 0 {
		t.Fatal(q)
	}
}

func TestUserQueuesQuotaByRunner(t *testing.T) {
	t.Parallel()
	// Given two Runners and a CLI that holds a probe until released.
	c := newCatalog(false)
	c.cliRunners = newCLIRunner(t).Runners()
	defer c.Close()
	command := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(command, []byte(`#!/bin/sh
if [ "$1 $2" != "account usage" ]; then echo '[]';exit;fi
echo "$3" >> "$0.log"
case "$3" in
a|remote) while [ ! -f "$0.go" ];do sleep 0.02;done;;
esac
echo '[{"runtimeId":"'$3'","accountUsage":{"kind":"available"}}]'
`), 0700); err != nil {
		t.Fatal(err)
	}
	var providers []ProviderSettings
	for _, id := range []string{"a", "b", "c", "d", "remote"} {
		p := ProviderSettings{ID: id, Command: command, API: "oar", Args: id, Models: []string{"m"}}
		if id == "remote" {
			p.RunnerID = id
		}
		providers = append(providers, p)
	}
	if _, err := c.ConfigureAsync(t.Context(), providers); err != nil {
		t.Fatal(err)
	}
	release := func() {
		if err := os.WriteFile(command+".go", nil, 0600); err != nil {
			t.Error(err)
		}
	}
	defer release()
	log := func() string { b, _ := os.ReadFile(command + ".log"); return string(b) }
	wait := func(ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("timeout: %q", log())
			}
			runtime.Gosched()
		}
	}
	start := func(ctx context.Context, id, mode string, n int) <-chan error {
		t.Helper()
		done := make(chan error, 1)
		go func() { _, err := c.ReadQuota(ctx, id, "", mode); done <- err }()
		wait(func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			j := c.custom[id].quota.job
			return j != nil && j.subscribers == n
		})
		return done
	}
	// When a second client promotes c, a subscriber leaves a and d loses its only subscriber.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := start(ctx, "a", "current", 1)
	wait(func() bool { return log() == "a\n" })
	second := start(t.Context(), "a", "current", 2)
	b := start(t.Context(), "b", "other", 1)
	auto := start(t.Context(), "c", "other", 1)
	manual := start(t.Context(), "c", "refresh", 2)
	d := start(ctx, "d", "other", 1)
	remote := start(t.Context(), "remote", "other", 1)
	wait(func() bool { return log() == "a\nremote\n" })
	cancel()
	for _, done := range []<-chan error{first, d} {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	release()
	// Then both Runners made progress, with one execution per requested CLI.
	for _, done := range []<-chan error{second, b, auto, manual, remote} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if got := log(); got != "a\nremote\nc\nb\n" {
		t.Fatal(got)
	}
	t.Logf("account usage start order %q", log())
}
