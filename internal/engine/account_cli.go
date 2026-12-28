package engine

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/vault"
)

// PinAccountCLI binds the account's already authorized outbound connection.
// The account service supplies the workspace from the control database.
func PinAccountCLI(ctx context.Context, client *outbound.Client, runnerID, cwd string) (CLIBinding, error) {
	if client == nil || runnerID == "" || runnerID == runner.LocalID || cwd == "" {
		return CLIBinding{}, ErrInvalidInput
	}
	info := client.Info()
	if !info.HasCapability(outbound.CapDexOAR) {
		return CLIBinding{}, outbound.ErrDexOARUnsupported
	}
	if info.CLIHostKey == "" {
		return CLIBinding{}, errors.New("the Runner cannot identify its CLI host")
	}
	canonical, err := remoteCLIDirectory(ctx, client, cwd)
	if err != nil {
		return CLIBinding{}, err
	}
	return CLIBinding{HostKey: info.CLIHostKey, Cwd: canonical, remote: client, RunnerID: runnerID,
		project: CLIToolProject{RunnerID: runnerID, Cwd: canonical}}, nil
}

// AccountCLITurn limits a Runner bridge grant to one account and one current
// outbound enrollment. Authorize also checks this turn's saved model grant.
type AccountCLITurn struct {
	User, Runner string
	Authorize    func(context.Context) error
	Dispatched   func() bool
}

func (s AccountCLITurn) allows(ctx context.Context, user, runnerID string) bool {
	return s.Authorize != nil && (user == "" || user == s.User) &&
		(runnerID == "" || runnerID == s.Runner) && s.Authorize(ctx) == nil
}

// GrantAccountCLIMCP exposes only context-aware tools registered by the account
// Harness. Every invocation keeps the initiating native input's authorization.
func (b *Bots) GrantAccountCLIMCP(ctx context.Context, a *CLIMCP, source TaskContext, pin *CLIBinding, scope AccountCLITurn) (func(), error) {
	if scope.Runner != pin.RunnerID || scope.Authorize == nil || scope.Dispatched == nil || scope.Authorize(ctx) != nil {
		return nil, ErrInvalidInput
	}
	endpoint, command := a.url, a.executable
	if pin.RunnerID != runner.LocalID {
		if pin.remote == nil {
			return nil, ErrInvalidInput
		}
		endpoint, command = pin.remote.Info().CLIMCPURL, ""
	}
	if endpoint == "" {
		return nil, nil
	}
	b.mu.Lock()
	resource := b.resources[source.BotID]
	b.mu.Unlock()
	if resource == nil {
		return nil, ErrClosed
	}
	input := Input{Origin: source.AccountOrigin, Source: source.AccountSource}
	extensions := resource.cli.selectExtensions(b.inputExtensionEdit(input, resource.plugins))
	tools := resource.cli.selectTools(extensions)
	if len(tools) == 0 {
		return nil, nil
	}
	bridge, revoke := a.grantScoped(ctx, tools, source, vault.Snapshot{}, command, endpoint, b.config.DataDir, "", &scope)
	pin.bridge = bridge
	return revoke, nil
}

func accountCLIInput(request CLIRequest) int64 {
	if request.AccountGrant != "" {
		return request.InputID
	}
	return 0
}
