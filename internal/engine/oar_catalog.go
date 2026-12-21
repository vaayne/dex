package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/dexoar"
	"github.com/recally-io/dex/internal/runner"
)

type oarCapabilities struct {
	Images           bool                     `json:"images"`
	Transports       []string                 `json:"mcpTransports"`
	Refused          map[string]string        `json:"refusedSessionOptions"`
	ManualCompaction *dexoar.ManualCompaction `json:"manualCompaction,omitempty"`
}

func (c oarCapabilities) refuses(key string) bool { _, ok := c.Refused[key]; return ok }
func (c oarCapabilities) supportsManualCompaction() bool {
	return c.ManualCompaction != nil && c.ManualCompaction.Kind == "supported"
}

type oarReport struct {
	Runtime      string `json:"runtimeId"`
	Error        string `json:"error"`
	Installation *struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
	} `json:"installation"`
	Capabilities oarCapabilities `json:"capabilities"`
	Models       struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
		Models []struct {
			ID       string    `json:"id"`
			Name     string    `json:"displayName"`
			Default  bool      `json:"default"`
			Disabled *struct{} `json:"disabled"`
			Levels   []string  `json:"effortLevels"`
		} `json:"models"`
	} `json:"models"`
	Usage oarAccount `json:"accountUsage"`
}

func oarProbe(ctx context.Context, b CLIBinding, args ...string) (oarReport, error) {
	args = append(args, "--json")
	proc, err := b.start(ctx, args)
	if err != nil {
		if ctx.Err() != nil {
			return oarReport{}, context.Cause(ctx)
		}
		message := "cannot start the CLI executable; check that it runs on the host"
		if b.remote != nil {
			message = remoteCLIStartFailure(err)
		}
		return oarReport{}, &privateError{message: message, cause: err}
	}
	raw, err := io.ReadAll(io.LimitReader(proc.stdout, 4<<20))
	result := proc.stop(true)
	if ctx.Err() != nil {
		return oarReport{}, context.Cause(ctx)
	}
	if err != nil || !result.GroupGone {
		return oarReport{}, &privateError{message: oarError("OAR "+args[0]+" failed", result.Stderr, b), cause: err}
	}
	var rows []oarReport
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 || rows[0].Runtime != b.Runtime {
		if result.ExitCode != 0 {
			return oarReport{}, errors.New(oarError("OAR "+args[0]+" failed", result.Stderr, b))
		}
		return oarReport{}, &privateError{message: "Invalid OAR " + args[0] + " report.", cause: err}
	}
	row := rows[0]
	if row.Error != "" || result.ExitCode != 0 {
		return row, errors.New(oarError("OAR "+args[0]+" failed", cmp.Or(row.Error, result.Stderr), b))
	}
	if inst := row.Installation; inst != nil && inst.Kind != "available" {
		return row, errors.New(oarError("OAR installation "+inst.Kind, inst.Reason, b))
	}
	return row, nil
}

func oarInstallation(ctx context.Context, b CLIBinding, r *providerRegistration) (oarCapabilities, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	row, err := oarProbe(ctx, b, "installation", b.Runtime)
	if err != nil {
		return oarCapabilities{}, err
	}
	if row.Installation == nil {
		return oarCapabilities{}, errors.New("OAR reported no installation")
	}
	if r != nil {
		r.oar.Store(&row.Capabilities)
	}
	return row.Capabilities, nil
}

func (c *Catalog) oarCapabilities(ctx context.Context, b CLIBinding, providerID string) (oarCapabilities, error) {
	c.mu.Lock()
	r := c.custom[providerID]
	c.mu.Unlock()
	if r != nil {
		p := r.settings
		if p.API != "oar" || p.Command != b.Command || p.Args != b.Runtime || cmp.Or(p.RunnerID, runner.LocalID) != cmp.Or(b.RunnerID, runner.LocalID) {
			return oarCapabilities{}, errors.New("the OAR provider changed before launch")
		}
		if caps := r.oar.Load(); caps != nil {
			return *caps, nil
		}
	}
	if usesDexOAR(b.Command) {
		return c.dexOARInstallation(ctx, b, r)
	}
	return oarInstallation(ctx, b, r)
}

func (c *Catalog) fetchOARModels(ctx context.Context, p ProviderSettings, r *providerRegistration) ([]*ai.Model, error) {
	if usesDexOAR(p.Command) {
		return c.fetchDexOARModels(ctx, p, r)
	}
	var models []*ai.Model
	err := c.withCLIProbe(ctx, p, "model discovery", func(ctx context.Context, b CLIBinding) error {
		caps, err := oarInstallation(ctx, b, r)
		if err != nil {
			return err
		}
		row, err := oarProbe(ctx, b, "models", b.Runtime, "--cwd", b.Cwd, "--timeout", "30000")
		if err != nil {
			return err
		}
		switch row.Models.Kind {
		case "ok":
		case "unauthenticated":
			return errors.New(cliLoginMessage(b.remote != nil))
		default:
			return errors.New(oarError("OAR cannot list models", row.Models.Reason, b))
		}
		for _, item := range row.Models.Models {
			if item.Disabled != nil || item.ID == "" {
				continue
			}
			m := cliBaseModel(p, item.ID)
			m.DisplayName = cmp.Or(item.Name, item.ID)
			if caps.Images {
				m.Input = append(m.Input, ai.ModelInputImage)
				m.Capabilities.SupportsImages = true
			}
			if len(item.Levels) > 0 {
				levels := ai.ThinkingLevelMap{ai.ThinkingOff: nil, ai.ThinkingMinimal: nil, ai.ThinkingLow: nil, ai.ThinkingMedium: nil, ai.ThinkingHigh: nil, ai.ThinkingXHigh: nil, ai.ThinkingMax: nil}
				for _, level := range item.Levels {
					key := ai.ModelThinkingLevel(level)
					if _, ok := levels[key]; ok {
						levels[key] = new(level)
						m.ProviderMeta.Reasoning = true
						m.ThinkingLevelMap = levels
					}
				}
			}
			if item.Default {
				models = slices.Insert(models, 0, m)
			} else {
				models = append(models, m)
			}
		}
		if len(models) == 0 {
			return fmt.Errorf("OAR reported no enabled models for %s", p.Args)
		}
		return nil
	})
	return models, err
}
