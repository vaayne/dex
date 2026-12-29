package account

import (
	"context"
	"strings"

	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func (c *Chat) remoteOAR(ctx context.Context, id string) (*outbound.Client, error) {
	if c.machines == nil {
		return nil, runner.ErrUnavailable
	}
	enrollment, err := runner.PersonalEnrollment(ctx, c.q, c.user, id)
	if err != nil {
		return nil, err
	}
	client, err := c.machines.PersonalConnectionAt(ctx, c.user, id, enrollment)
	if err != nil {
		return nil, err
	}
	if !client.Info().HasCapability(outbound.CapDexOAR) {
		return nil, outbound.ErrDexOARUnsupported
	}
	if client.Info().CLIHostKey == "" {
		return nil, runner.ErrUnavailable
	}
	return client, nil
}

func (c *Chat) AuthorizeOARTarget(ctx context.Context, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", engine.ErrInvalidInput
	}
	if strings.EqualFold(id, runner.LocalID) {
		_, err := accountAdminEpoch(ctx, c.q, c.user)
		return runner.LocalID, err
	}
	if c.machines == nil {
		return "", runner.ErrUnavailable
	}
	if err := c.machines.CheckPersonalRunner(ctx, c.user, id); err != nil {
		return "", err
	}
	return id, c.machines.CheckCLIHost(ctx, id)
}

func (c *Chat) OARRuntimes(ctx context.Context, id string) ([]engine.OARRuntime, error) {
	id, err := c.AuthorizeOARTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.bots.Catalog.OARRuntimes(ctx, id)
}

func (c *Chat) OARModels(ctx context.Context, provider, id, runtime string) ([]engine.ListedModel, error) {
	id, err := c.AuthorizeOARTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.bots.Catalog.ListProviderModels(ctx, engine.ProviderSettings{ID: provider, API: "oar", RunnerID: id, Args: runtime})
}

func (c *Chat) SetupOAR(ctx context.Context, id, action, runtime, line string, emit func(engine.OAREvent) error) error {
	id, err := c.AuthorizeOARTarget(ctx, id)
	if err != nil {
		return err
	}
	return c.bots.Catalog.SetupOAR(ctx, id, action, runtime, line, emit)
}
