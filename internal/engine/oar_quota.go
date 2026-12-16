package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
)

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

func readOARQuota(ctx context.Context, l cliLauncher, b CLIBinding) (CLIQuota, error) {
	row, err := oarProbe(ctx, l, b, "account", "usage", b.Runtime)
	if err != nil {
		return CLIQuota{}, err
	}
	u := row.Usage
	switch u.Kind {
	case "unsupported":
		return CLIQuota{}, nil
	case "reauth_required":
		return CLIQuota{}, errors.New(cliLoginMessage(b.remote != nil))
	case "available":
	default:
		return CLIQuota{}, errors.New("OAR account usage is unavailable")
	}
	pool := CLIQuotaPool{PoolID: row.Runtime, Label: cmp.Or(u.Plan, row.Runtime), State: "available"}
	if u.Limited {
		pool.State = "exhausted"
	}
	for _, w := range u.Windows {
		used := math.Round(w.Ratio*10000) / 100
		meter := CLIQuotaMeter{MeterID: cmp.Or(w.ID, w.Label), Label: w.Label, UsedPercent: &used, ResetsAt: w.Reset, Status: "ok"}
		if used >= 100 {
			meter.Status = "exceeded"
		}
		if w.Duration > 0 {
			meter.Window = fmt.Sprintf("PT%gS", float64(w.Duration)/1000)
		}
		pool.Meters = append(pool.Meters, meter)
	}
	return CLIQuota{Supported: true, Pools: []CLIQuotaPool{pool}}, nil
}
