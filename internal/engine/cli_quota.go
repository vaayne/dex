package engine

import (
	"cmp"
	"context"
	"errors"
	"math"
)

// CLIQuota reports the account limit separately from each usage window.
type CLIQuota struct {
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

// CLIQuota starts the CLI of a saved CLI provider on its Runner and reads the
// account quota. Each call starts a new process; the caller decides how often.
func (c *Catalog) CLIQuota(ctx context.Context, providerID string) (CLIQuota, error) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r == nil || !IsCLIAPI(r.settings.API) {
		return CLIQuota{}, ErrNoCLIProvider
	}
	quota := CLIQuota{Windows: []CLIQuotaWindow{}}
	err := c.withCLIProbe(ctx, r.settings, "quota check", func(ctx context.Context, l cliLauncher, b CLIBinding) error {
		row, err := oarProbe(ctx, l, b, "account", "usage", b.Runtime)
		if err != nil {
			return err
		}
		u := row.Usage
		switch u.Kind {
		case "unsupported":
			return nil
		case "reauth_required":
			return errors.New(cliLoginMessage(b.remote != nil))
		case "available":
			quota.Supported, quota.Plan, quota.RateLimited = true, u.Plan, u.Limited
			for _, w := range u.Windows {
				quota.Windows = append(quota.Windows, CLIQuotaWindow{
					Label: cmp.Or(w.Label, w.ID), UsedPercent: math.Round(w.Ratio*10000) / 100,
					DurationMs: max(0, w.Duration), ResetsAt: w.Reset,
				})
			}
			return nil
		default:
			return errors.New("OAR account usage is unavailable")
		}
	})
	return quota, err
}
