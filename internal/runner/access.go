package runner

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/db/sqlc"
)

type ownerWorkdirKey struct{}

// OwnerWorkdir permits the Owner's settings form to validate a directory before it saves the
// Bot binding. It authorizes only this Bot and Runner and still rejects management hosts.
func OwnerWorkdir(ctx context.Context, botID, runnerID string) context.Context {
	return context.WithValue(ctx, ownerWorkdirKey{}, sqlc.RunnerAccessParams{BotID: botID, TargetID: runnerID})
}

// CheckRunnerAccess checks a canonical target before opening or reusing an execution lease.
func CheckRunnerAccess(ctx context.Context, q *sqlc.Queries, botID, targetID string) error {
	if q == nil {
		return nil
	}
	params := sqlc.RunnerAccessParams{BotID: botID, TargetID: targetID}
	access, err := q.RunnerAccess(ctx, params)
	if err != nil {
		return err
	}
	owner, _ := ctx.Value(ownerWorkdirKey{}).(sqlc.RunnerAccessParams)
	bindingRequired := access.ManagedTarget || ReservedDockerRunnerID(access.SavedRunnerID)
	if access.ManagementHost || dockerRunnerUnavailable(targetID, access) || bindingRequired && !access.BotBound && params != owner {
		return fmt.Errorf("%w: %w for %s", ErrUnavailable, ErrRunnerDenied, targetID)
	}
	return nil
}

func dockerRunnerUnavailable(id string, access sqlc.RunnerAccessRow) bool {
	return (access.ManagedTarget || ReservedDockerRunnerID(id)) && !access.ManagedReady
}

// ProtectedRunner reports whether the Docker management API owns any part of the registration.
func (m *Manager) ProtectedRunner(ctx context.Context, id string) (bool, error) {
	access, err := m.q.RunnerAccess(ctx, sqlc.RunnerAccessParams{TargetID: id})
	return access.ManagementHost || access.ManagedTarget, err
}

// CheckCLIHost prevents provider discovery and other CLI controls from using a
// management host, even for declarations saved before the host was reserved.
func (rt *Runners) CheckCLIHost(ctx context.Context, id string) error {
	access, err := rt.q.RunnerAccess(ctx, sqlc.RunnerAccessParams{TargetID: id})
	if err != nil {
		return err
	}
	if access.ManagementHost || dockerRunnerUnavailable(id, access) {
		return fmt.Errorf("%w for %s", ErrRunnerDenied, id)
	}
	return nil
}
