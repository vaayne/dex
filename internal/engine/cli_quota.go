package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/runner"
)

// CLIQuota reports the account limit separately from each usage window.
type CLIQuota struct {
	CheckedAt   int64            `json:"checkedAt,omitzero"`
	FailedAt    int64            `json:"failedAt,omitzero"`
	RetryAt     int64            `json:"retryAt,omitzero"`
	Supported   bool             `json:"supported"`
	Plan        string           `json:"plan,omitempty"`
	RateLimited bool             `json:"rateLimited"`
	Windows     []CLIQuotaWindow `json:"windows"`
}

type CLIQuotaWindow struct {
	Label       string  `json:"label,omitempty"`
	UsedPercent float64 `json:"usedPercent"`
	DurationMs  int64   `json:"durationMs,omitzero"`
	ResetsAt    string  `json:"resetsAt,omitempty"`
}

type oarAccount struct {
	Kind    string `json:"kind"`
	Plan    string `json:"plan"`
	Limited bool   `json:"rateLimited"`
	Windows []struct {
		ID       string  `json:"id"`
		Label    string  `json:"label"`
		Ratio    float64 `json:"usedRatio"`
		Reset    string  `json:"resetsAt"`
		Duration int64   `json:"durationMs"`
	} `json:"windows"`
}

// ErrNoCLIProvider means that no saved CLI provider has the requested ID.
var ErrNoCLIProvider = errors.New("no saved CLI provider has this ID")

// The workspace has one Owner. Keep usage on its registration so replacement
// also discards failures, cooldowns and in-flight results.
type quotaCache struct {
	snapshot CLIQuota
	err      error
	failures int
	job      *quotaJob
}

type quotaJob struct {
	generation   string
	registration *providerRegistration
	runner       string
	ctx          context.Context
	done         chan struct{}
	manual       bool
	subscribers  int
	result       CLIQuota
	err          error
}

func (c *Catalog) QuotaGeneration(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.custom[id]; r != nil {
		return r.generation
	}
	return ""
}

const currentQuotaTTL = 10 * time.Minute

func (q *quotaCache) fresh(now int64, mode string) bool {
	s := q.snapshot
	last := max(s.CheckedAt, s.FailedAt)
	if last == 0 {
		return false
	}
	if now-last < 30000 || (s.CheckedAt != 0 && !s.Supported) {
		return true
	}
	if mode == "refresh" {
		return false
	}
	if s.FailedAt != 0 {
		return now < s.RetryAt
	}
	for _, w := range s.Windows {
		if reset, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && reset.UnixMilli() > last && reset.UnixMilli() <= now {
			return false
		}
	}
	ttl := 30 * time.Minute
	if mode == "current" {
		ttl = currentQuotaTTL
	}
	return now-last < ttl.Milliseconds()
}

// Blocked reports why a recent usage snapshot excludes a provider.
func (q CLIQuota) Blocked(now time.Time, threshold int) string {
	if !q.Supported || q.CheckedAt == 0 || now.Sub(time.UnixMilli(q.CheckedAt)) >= currentQuotaTTL {
		return ""
	}
	limited := q.RateLimited
	for _, w := range q.Windows {
		if reset, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && !reset.After(now) {
			// After a window resets, the account flag may describe the old limit.
			limited = false
			continue
		}
		if w.UsedPercent >= float64(threshold) {
			return fmt.Sprintf("%s quota is %.1f%% used (threshold %d%%)", cmp.Or(w.Label, "Account"), w.UsedPercent, threshold)
		}
	}
	if limited {
		return "account quota is exhausted"
	}
	return ""
}

func (c *Catalog) CLIQuota(ctx context.Context, id string) (CLIQuota, error) {
	return c.ReadQuota(ctx, id, "", "other")
}

func (c *Catalog) ReadQuota(ctx context.Context, id, generation, mode string) (CLIQuota, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.custom[id]
	if c.closed || r == nil || r.generation == "" || generation != "" && generation != r.generation {
		return CLIQuota{}, ErrNoCLIProvider
	}
	q := &r.quota
	if mode == "cached" {
		snapshot := q.snapshot
		if snapshot.Windows == nil {
			snapshot.Windows = []CLIQuotaWindow{}
		}
		return snapshot, nil
	}
	if err := ctx.Err(); err != nil {
		return CLIQuota{}, err
	}
	select {
	case <-r.discovery.done:
		if msg := r.discovery.failures[id]; msg != "" {
			return CLIQuota{}, errors.New(msg)
		}
	default:
	}
	j := q.job
	if j == nil {
		if q.fresh(time.Now().UnixMilli(), mode) {
			return q.snapshot, q.err
		}
		j = &quotaJob{generation: r.generation, registration: r, runner: cmp.Or(r.settings.RunnerID, runner.LocalID), ctx: context.WithoutCancel(ctx), done: make(chan struct{})}
		q.job = j
		c.quotaQueue = append(c.quotaQueue, j)
	}
	j.subscribers++
	j.manual = j.manual || mode == "refresh"
	c.startQuota()
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		c.mu.Lock()
		j.subscribers--
		if j.subscribers == 0 && !j.manual && q.job == j {
			if i := slices.Index(c.quotaQueue, j); i >= 0 {
				c.quotaQueue = slices.Delete(c.quotaQueue, i, i+1)
				q.job = nil
			}
		}
		return CLIQuota{}, context.Cause(ctx)
	case <-j.done:
		c.mu.Lock()
		if c.custom[id] != r || r.generation != j.generation {
			return CLIQuota{}, ErrNoCLIProvider
		}
		return j.result, j.err
	}
}

// Caller holds c.mu. A busy Runner must not block other Runners.
func (c *Catalog) startQuota() {
	if c.quotaBusy == nil {
		c.quotaBusy = map[string]bool{}
	}
	for len(c.quotaBusy) < 2 {
		next := -1
		for i, j := range c.quotaQueue {
			if c.quotaBusy[j.runner] {
				continue
			}
			if next < 0 || j.manual {
				next = i
			}
			if j.manual {
				break
			}
		}
		if next < 0 {
			return
		}
		j := c.quotaQueue[next]
		c.quotaQueue = slices.Delete(c.quotaQueue, next, next+1)
		r := j.registration
		if c.closed || c.custom[r.settings.ID] != r || r.generation != j.generation {
			j.err = ErrNoCLIProvider
			close(j.done)
			continue
		}
		c.quotaBusy[j.runner] = true
		c.work.Go(func() {
			result, err := c.probeQuota(j.ctx, r)
			c.mu.Lock()
			defer c.mu.Unlock()
			delete(c.quotaBusy, j.runner)
			if c.custom[r.settings.ID] == r && r.generation == j.generation {
				r.quota.record(result, err, time.Now().UnixMilli())
				j.result, j.err = r.quota.snapshot, err
			} else {
				j.err = ErrNoCLIProvider
			}
			close(j.done)
			c.startQuota()
		})
	}
}

func (q *quotaCache) record(result CLIQuota, err error, now int64) {
	q.job = nil
	q.err = err
	if err != nil {
		q.snapshot.FailedAt = now
		q.snapshot.RetryAt = now + int64(min(60, 10<<min(q.failures, 3)))*int64(time.Minute/time.Millisecond)
		q.failures++
		return
	}
	q.failures = 0
	result.CheckedAt = now
	q.snapshot = result
}

func parseOARQuota(u oarAccount, remote bool) (CLIQuota, error) {
	quota := CLIQuota{Windows: []CLIQuotaWindow{}}
	switch u.Kind {
	case "unsupported":
		return quota, nil
	case "reauth_required":
		return CLIQuota{}, errors.New(cliLoginMessage(remote))
	case "available":
		quota.Supported, quota.Plan, quota.RateLimited = true, u.Plan, u.Limited
		for _, w := range u.Windows {
			quota.Windows = append(quota.Windows, CLIQuotaWindow{
				Label: cmp.Or(w.Label, w.ID), UsedPercent: w.Ratio * 100,
				DurationMs: max(0, w.Duration), ResetsAt: w.Reset,
			})
		}
		return quota, nil
	default:
		return CLIQuota{}, errors.New("OAR could not read account usage")
	}
}

func (c *Catalog) probeQuota(ctx context.Context, r *providerRegistration) (CLIQuota, error) {
	return c.probeDexOARQuota(ctx, r)
}

// ResetRunnerQuota invalidates an enrollment even when its Runner ID is reused.
func (c *Catalog) ResetRunnerQuota(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := false
	for _, r := range c.custom {
		if r.settings.remoteCLI() && r.settings.RunnerID == id {
			r.generation = uuid.NewV4().String()
			r.quota = quotaCache{}
			changed = true
		}
	}
	return changed
}
