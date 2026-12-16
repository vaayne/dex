package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/recally-io/dex/internal/runner/outbound"
)

// ACPQuota is the account quota that an ACP CLI reports. It keeps the shape of
// the ACP quota/status response. Supported is false when the CLI has no quota
// source; Pools is then empty.
type ACPQuota struct {
	Supported bool           `json:"supported"`
	Pools     []ACPQuotaPool `json:"pools"`
}

// ACPQuotaPool is one allowance, such as a plan or a credit balance.
type ACPQuotaPool struct {
	PoolID      string          `json:"poolId"`
	Label       string          `json:"label,omitempty"`
	Description string          `json:"description,omitempty"`
	State       string          `json:"state,omitempty"`
	Meters      []ACPQuotaMeter `json:"meters"`
}

// ACPQuotaMeter is one measurement of a pool. Window is an ISO 8601 duration
// and ResetsAt is an RFC 3339 time. The CLI omits values that it does not know.
type ACPQuotaMeter struct {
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

// ErrNoAcpProvider means that no saved ACP provider has the requested ID.
var ErrNoAcpProvider = errors.New("no saved CLI provider has this ID")

// ACPQuota starts the CLI of a saved ACP provider on its Runner and reads the
// account quota. Each call starts a new process; the caller decides how often.
func (c *Catalog) ACPQuota(ctx context.Context, providerID string) (ACPQuota, error) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r == nil || !IsCLIAPI(r.settings.API) {
		return ACPQuota{}, ErrNoAcpProvider
	}
	var quota ACPQuota
	err := c.withAcpProbe(ctx, r.settings, "quota check", func(ctx context.Context, launcher acpLauncher, binding AcpBinding, remote bool) (err error) {
		switch {
		case binding.API == "oar":
			quota, err = readOARQuota(ctx, launcher, binding)
		case isAntigravityCLI(binding.Command):
			// Antigravity has no ACP quota method. Its CLI prints the same data.
			quota, err = readAntigravityQuota(ctx, launcher, binding, remote)
		default:
			quota, err = readAcpQuota(ctx, launcher, binding, remote)
		}
		return err
	})
	if err != nil {
		return ACPQuota{}, err
	}
	if quota.Pools == nil {
		quota.Pools = []ACPQuotaPool{}
	}
	for i := range quota.Pools {
		if quota.Pools[i].Meters == nil {
			quota.Pools[i].Meters = []ACPQuotaMeter{}
		}
	}
	return quota, nil
}

func readAcpQuota(ctx context.Context, launcher acpLauncher, binding AcpBinding, remote bool) (ACPQuota, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	proc, err := launcher.start(ctx, binding)
	if err != nil {
		return ACPQuota{}, acpQuotaStartError(ctx, err, remote)
	}
	defer proc.stop(false)
	p := acpRPC{ctx: ctx, out: proc.stdin, in: bufio.NewReader(proc.stdout), cancel: cancel}
	if err := p.initialize(); err != nil {
		return ACPQuota{}, acpQuotaError(ctx, err, remote)
	}
	if !p.quota {
		return ACPQuota{}, nil
	}
	// Claude Code reads the usage through a live session and reports no pools
	// without one. The session has no prompt, so the CLI keeps no history.
	if err := p.callSession(2, "session/new", map[string]any{"cwd": binding.Cwd, "mcpServers": []any{}}); err != nil {
		return ACPQuota{}, acpQuotaError(ctx, err, remote)
	}
	var quota ACPQuota
	if err := p.call(3, "quota/status", map[string]any{}, &quota); err != nil {
		return ACPQuota{}, acpQuotaError(ctx, err, remote)
	}
	quota.Supported = true
	return quota, nil
}

// readAntigravityQuota reads `agy usage --json` (Antigravity 1.5.22 or later).
// Each model group becomes a pool, and each bucket becomes a meter.
func readAntigravityQuota(ctx context.Context, launcher acpLauncher, binding AcpBinding, remote bool) (ACPQuota, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	binding.Args = "usage --json"
	proc, err := launcher.start(ctx, binding)
	if err != nil {
		return ACPQuota{}, acpQuotaStartError(ctx, err, remote)
	}
	// Keep stdin open until stdout reaches EOF. Closing stdin before reading
	// makes remote serve_spawn stop the process group after a 250 ms grace period.
	raw, readErr := io.ReadAll(io.LimitReader(proc.stdout, 1<<20))
	proc.stop(false)
	if ctx.Err() != nil {
		return ACPQuota{}, context.Cause(ctx)
	}
	var usage struct {
		Status  string `json:"status"`
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID        string   `json:"id"`
						Name      string   `json:"name"`
						Window    string   `json:"window"`
						Disabled  bool     `json:"disabled"`
						Remaining *float64 `json:"remaining_fraction"`
						ResetTime string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if readErr != nil || json.Unmarshal(bytes.TrimSpace(raw), &usage) != nil || usage.Status != "SUCCESS" {
		host := "the Dex host"
		if remote {
			host = "the Runner"
		}
		return ACPQuota{}, &privateError{message: "Antigravity did not report its quota. Antigravity 1.5.22 or later is required. Run agy usage on " + host + " for details.", cause: readErr}
	}
	quota := ACPQuota{Supported: true}
	windows := map[string]string{"5h": "PT5H", "weekly": "P7D"}
	for _, group := range usage.Command.Data.Groups {
		pool := ACPQuotaPool{PoolID: group.Name, Label: group.Name, State: "available"}
		for _, bucket := range group.Buckets {
			// A disabled bucket does not apply now, for example while the weekly limit is used up.
			if bucket.Disabled || bucket.Remaining == nil {
				continue
			}
			used := math.Round((1-min(max(*bucket.Remaining, 0), 1))*10000) / 100
			meter := ACPQuotaMeter{
				MeterID: cmp.Or(bucket.ID, bucket.Name), Label: strings.TrimSuffix(bucket.Name, " Remaining"),
				UsedPercent: &used, Window: windows[bucket.Window], ResetsAt: bucket.ResetTime, Status: "ok",
			}
			if used >= 100 {
				meter.Status, pool.State = "exceeded", "exhausted"
			}
			pool.Meters = append(pool.Meters, meter)
		}
		if len(pool.Meters) > 0 {
			quota.Pools = append(quota.Pools, pool)
		}
	}
	return quota, nil
}

func acpQuotaStartError(ctx context.Context, err error, remote bool) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	message := "cannot start the ACP executable; check that it runs on the host"
	if remote {
		message = remoteAcpStartFailure(err)
	}
	return &privateError{message: message, cause: err}
}

func acpQuotaError(ctx context.Context, err error, remote bool) error {
	host := "the Dex host"
	if remote {
		host = "the Runner"
	}
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case acpErrorCode(err) == -32000:
		return &privateError{message: acpLoginMessage(remote), cause: err}
	case remote && errors.Is(err, outbound.ErrUnknown):
		return &privateError{message: "The Runner connection ended during the ACP quota check.", cause: err}
	}
	message := acpFailure(err, "The CLI could not report its quota. Check the CLI on "+host+".")
	if rpc, ok := errors.AsType[acpRPCError](err); ok && rpc.message != "" {
		message = fmt.Sprintf("%s (%s)", message, rpc.message)
	}
	return &privateError{message: message, cause: err}
}
