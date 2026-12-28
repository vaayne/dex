package runner

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/vaayne/dex/internal/db/sqlc"
)

type ownerWorkdirKey struct{}

// OwnerWorkdir permits the Owner's settings form to validate a directory before it saves the
// Bot binding. It authorizes only this Bot and Runner and still rejects management hosts.
func OwnerWorkdir(ctx context.Context, botID, runnerID string) context.Context {
	return context.WithValue(ctx, ownerWorkdirKey{}, sqlc.RunnerAccessParams{BotID: botID, TargetID: runnerID})
}

type sessionKey struct{}

// WithSession records the control database Session ID for Runner authorization.
func WithSession(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, sessionKey{}, id)
}

func SessionFromContext(ctx context.Context) int64 {
	id, _ := ctx.Value(sessionKey{}).(int64)
	return id
}

// CheckRunnerAccess checks a target before opening or reusing an execution lease.
func CheckRunnerAccess(ctx context.Context, q *sqlc.Queries, botID, targetID string) error {
	if q == nil {
		return nil
	}
	resolved, err := ResolveRunner(ctx, q, targetID)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	targetID = resolved.ID
	params := sqlc.RunnerAccessParams{BotID: botID, TargetID: targetID}
	access, err := q.RunnerAccess(ctx, params)
	if err != nil {
		return err
	}
	denied := fmt.Errorf("%w: %w for %s", ErrUnavailable, ErrRunnerDenied, targetID)
	if access.ManagementHost || ReservedDockerRunnerID(access.SavedRunnerID) && !access.BotBound || dockerRunnerUnavailable(targetID, access) {
		return denied
	}
	if access.TaskTemporary {
		id := SessionFromContext(ctx)
		if id <= 0 {
			return denied
		}
		granted, err := q.TaskDockerRunnerAccess(ctx, sqlc.TaskDockerRunnerAccessParams{
			TargetID:  sql.NullString{String: targetID, Valid: true},
			SessionID: id,
			BotID:     botID,
		})
		if err != nil {
			return err
		}
		if !granted {
			return denied
		}
		return nil
	}
	owner, _ := ctx.Value(ownerWorkdirKey{}).(sqlc.RunnerAccessParams)
	if access.ManagedTarget && !access.BotBound && params != owner {
		return denied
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
	resolved, err := ResolveRunner(ctx, q, id)
	if err != nil {
		return err
	}
	id = resolved.ID
	access, err := q.RunnerAccess(ctx, sqlc.RunnerAccessParams{TargetID: id})
	if err != nil {
		return err
	}
	if access.ManagementHost || access.TaskTemporary || dockerRunnerUnavailable(id, access) {
		return fmt.Errorf("%w for %s", ErrRunnerDenied, id)
	}
	return nil
}
