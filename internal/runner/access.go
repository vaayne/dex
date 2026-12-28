package runner

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/db/sqlc"
)

type ownerWorkdirKey struct{}
type sessionKey struct{}

// WithSession attaches the control database Session ID resolved by the caller.
func WithSession(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, sessionKey{}, id)
}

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
	if access.TaskTemporary {
		id, _ := ctx.Value(sessionKey{}).(int64)
		if id > 0 && ctx.Value(ownerWorkdirKey{}) == nil {
			ok, err := q.TaskRunnerSessionAccess(ctx, sqlc.TaskRunnerSessionAccessParams{TargetID: targetID, BotID: botID, SessionID: id})
			if err != nil || ok {
				return err
			}
		}
		return fmt.Errorf("%w: %w for %s", ErrUnavailable, ErrRunnerDenied, targetID)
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
	return CheckCLIHost(ctx, rt.q, id)
}

func CheckCLIHost(ctx context.Context, q *sqlc.Queries, id string) error {
	access, err := q.RunnerAccess(ctx, sqlc.RunnerAccessParams{TargetID: id})
	if err != nil {
		return err
	}
	if access.TaskTemporary || access.ManagementHost || dockerRunnerUnavailable(id, access) {
		return fmt.Errorf("%w for %s", ErrRunnerDenied, id)
	}
	return nil
}
