package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/dexoar"
)

func writeQuotaHelper(t *testing.T, body string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "quota-helper.mjs")
	src := `
import fs from "node:fs";
import readline from "node:readline";
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  if (req.method === "runtime.installation") {
    send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available" }, capabilities: {} }] });
    return;
  }
  if (req.method === "runtime.accountUsage") {
` + body + `
    return;
  }
  send({ jsonrpc: "2.0", id: req.id, error: { code: -32601, message: "unknown method: " + req.method } });
});
rl.on("close", () => process.exit(0));
`
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return script
}

func writeFakeNodeBin(t *testing.T, script string) string {
	t.Helper()
	realNode, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node not available: %v", err)
	}
	binDir := t.TempDir()
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	wrapper := fmt.Sprintf("#!/bin/sh\nif [ \"${1:-}\" = \"--version\" ]; then\n  echo v24.14.1\n  exit 0\nfi\nexec %s %s\n", quote(realNode), quote(script))
	if err := os.WriteFile(filepath.Join(binDir, "node"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func TestUserSharesQuota(t *testing.T) {
	t.Parallel()
	// Given a saved CLI that counts only account reads.
	c := newCatalog(false)
	defer c.Close()
	countFile := filepath.Join(t.TempDir(), "count")
	script := writeQuotaHelper(t, fmt.Sprintf(`
    fs.appendFileSync(%q, "x\n");
    send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: p.runtimeId, accountUsage: { kind: "available", windows: [{ usedRatio: 0.79999 }] } } });
`, countFile))
	c.SetDexOARConfig(dexoar.Config{ScriptPath: script})
	p := ProviderSettings{ID: "test", Command: "dex-oar", API: "oar", Args: "demo", Models: []string{"m"}}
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
	// Then the probe runs once.
	if b, err := os.ReadFile(countFile); err != nil || string(b) != "x\n" {
		t.Fatalf("expected one account read, got %q (%v)", b, err)
	}
}

func TestUserQuotaFreshnessAndRetry(t *testing.T) {
	t.Parallel()
	// Given a probe that can require login after a success.
	c := newCatalog(false)
	defer c.Close()
	dir := t.TempDir()
	countFile := filepath.Join(dir, "count")
	failFile := filepath.Join(dir, "failed")
	script := writeQuotaHelper(t, fmt.Sprintf(`
    fs.appendFileSync(%q, "x\n");
    const kind = fs.existsSync(%q) ? "reauth_required" : "available";
    send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: p.runtimeId, accountUsage: { kind, rateLimited: true, windows: [{ usedRatio: 0.8 }] } } });
`, countFile, failFile))
	c.SetDexOARConfig(dexoar.Config{ScriptPath: script})
	p := ProviderSettings{ID: "test", Command: "dex-oar", API: "oar", Args: "demo", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	read := func(mode string, want int, failed bool) CLIQuota {
		t.Helper()
		q, err := c.ReadQuota(t.Context(), p.ID, "", mode)
		if (err != nil) != failed {
			t.Fatalf("%s: %v", mode, err)
		}
		b, _ := os.ReadFile(countFile)
		if len(b) != want*2 {
			t.Fatalf("%s: %q, want %d", mode, b, want)
		}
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
	if err := os.WriteFile(failFile, nil, 0o600); err != nil {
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
	if err := os.Remove(failFile); err != nil {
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
	// Given two Runners and a daemon that holds a probe until released.
	dir := t.TempDir()
	logFile := filepath.Join(dir, "log")
	goFile := filepath.Join(dir, "go")
	script := writeQuotaHelper(t, fmt.Sprintf(`
    fs.appendFileSync(%q, p.runtimeId + "\n");
    const done = () => send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: p.runtimeId, accountUsage: { kind: "available" } } });
    if (p.runtimeId === "a" || p.runtimeId === "remote") {
      const timer = setInterval(() => {
        if (fs.existsSync(%q)) {
          clearInterval(timer);
          done();
        }
      }, 20);
      return;
    }
    done();
`, logFile, goFile))
	c := newCatalog(false)
	c.cliRunners = newCLIRunner(t, writeFakeNodeBin(t, script)).Runners()
	defer c.Close()
	c.SetDexOARConfig(dexoar.Config{ScriptPath: script})
	var providers []ProviderSettings
	for _, id := range []string{"a", "b", "c", "d", "remote"} {
		p := ProviderSettings{ID: id, Command: "dex-oar", API: "oar", Args: id, Models: []string{"m"}}
		if id == "remote" {
			p.RunnerID = id
		}
		providers = append(providers, p)
	}
	if _, err := c.ConfigureAsync(t.Context(), providers); err != nil {
		t.Fatal(err)
	}
	release := func() {
		if err := os.WriteFile(goFile, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	defer release()
	log := func() string { b, _ := os.ReadFile(logFile); return string(b) }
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
}
