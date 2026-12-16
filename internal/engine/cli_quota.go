package engine

import (
	"context"
	"errors"
)

// CLIQuota is the account quota that an OAR CLI reports. It keeps the shape of
// the CLI quota/status response. Supported is false when the CLI has no quota
// source; Pools is then empty.
type CLIQuota struct {
	Supported bool           `json:"supported"`
	Pools     []CLIQuotaPool `json:"pools"`
}

// CLIQuotaPool is one allowance, such as a plan or a credit balance.
type CLIQuotaPool struct {
	PoolID      string          `json:"poolId"`
	Label       string          `json:"label,omitempty"`
	Description string          `json:"description,omitempty"`
	State       string          `json:"state,omitempty"`
	Meters      []CLIQuotaMeter `json:"meters"`
}

// CLIQuotaMeter is one measurement of a pool. Window is an ISO 8601 duration
// and ResetsAt is an RFC 3339 time. The CLI omits values that it does not know.
type CLIQuotaMeter struct {
	MeterID     string   `json:"meterId"`
	Label       string   `json:"label,omitempty"`
	UsedPercent *float64 `json:"usedPercent,omitempty"`
	Used        *float64 `json:"used,omitempty"`
	Limit       *float64 `json:"limit,omitempty"`
	Remaining   *float64 `json:"remaining,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	Window      string   `json:"window,omitempty"`
	ResetsAt    string   `json:"resetsAt,omitempty"`
	Status      string   `json:"status,omitempty"`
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
	var quota CLIQuota
	err := c.withCLIProbe(ctx, r.settings, "quota check", func(ctx context.Context, launcher cliLauncher, binding CLIBinding, _ bool) (err error) {
		quota, err = readOARQuota(ctx, launcher, binding)
		return err
	})
	if err != nil {
		return CLIQuota{}, err
	}
	if quota.Pools == nil {
		quota.Pools = []CLIQuotaPool{}
	}
	for i := range quota.Pools {
		if quota.Pools[i].Meters == nil {
			quota.Pools[i].Meters = []CLIQuotaMeter{}
		}
	}
	return quota, nil
}

func cliQuotaStartError(ctx context.Context, err error, remote bool) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	message := "cannot start the CLI executable; check that it runs on the host"
	if remote {
		message = remoteCLIStartFailure(err)
	}
	return &privateError{message: message, cause: err}
}
