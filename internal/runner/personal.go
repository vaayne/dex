package runner

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"uuid"

	runnerenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner/outbound"
)

var ErrRunnerQuarantined = errors.New("runner handoff requires verified cleanup")
var ErrRunnerInUse = errors.New("the runner is still in use")

// NewAccountRunners serves enrolled personal Outbound Machines without starting host backends.
func NewAccountRunners(db *sql.DB) *Runners {
	rt := newRunners(sqlc.New(db))
	rt.accountDB = db
	return rt
}

func (rt *Runners) Close() { rt.close() }

func personalRunner(ctx context.Context, q *sqlc.Queries, owner, id string) (sqlc.GetPersonalRunnerRow, error) {
	row, err := q.GetPersonalRunner(ctx, sqlc.GetPersonalRunnerParams{RunnerID: id, OwnerID: owner})
	if err != nil {
		return row, err
	}
	if row.CleanupRequired != 0 {
		return row, ErrRunnerQuarantined
	}
	mode, err := machineConfig(row.Config)
	if err != nil || mode == tailcatConfig {
		return row, ErrRunnerCredential
	}
	return row, nil
}

func (rt *Runners) CheckPersonalRunner(ctx context.Context, owner, id string) error {
	_, err := personalRunner(ctx, rt.q, owner, id)
	return err
}

func personalLease(row sqlc.GetPersonalRunnerRow) string {
	// Legacy digests do not have a lease prefix. Account access changes
	// also invalidate credentials issued to the previous account epoch.
	return fmt.Sprintf("account:%s:%s:%d:%d:", row.OwnerID, row.ID, row.AuthEpoch, row.CreatedAt)
}

func personalDigest(row sqlc.GetPersonalRunnerRow) string {
	digest, ok := strings.CutPrefix(row.CredentialDigest, personalLease(row))
	if !ok {
		return ""
	}
	return digest
}

// PersonalEnrollment checks that the owner still holds the paired Runner.
// The returned digest identifies one enrollment without containing the token.
func PersonalEnrollment(ctx context.Context, q *sqlc.Queries, owner, id string) (string, error) {
	row, err := personalRunner(ctx, q, owner, id)
	if err != nil {
		return "", err
	}
	if err := checkWorkHost(ctx, q, id); err != nil {
		return "", err
	}
	if digest := personalDigest(row); digest != "" {
		return digest, nil
	}
	return "", ErrRunnerCredential
}

// PersonalConnection selects an owner-checked connection under the enrollment lock.
func (rt *Runners) PersonalConnection(ctx context.Context, owner, id string) (*outbound.Client, error) {
	return rt.PersonalConnectionAt(ctx, owner, id, "")
}

// PersonalConnectionAt rejects a connection that replaced the pinned enrollment.
func (rt *Runners) PersonalConnectionAt(ctx context.Context, owner, id, enrollment string) (*outbound.Client, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	row, err := personalRunner(ctx, rt.q, owner, id)
	if err != nil {
		return nil, err
	}
	digest := personalDigest(row)
	if enrollment != "" && digest != enrollment {
		return nil, ErrRunnerCredential
	}
	return rt.sessionLocked(id, digest)
}

// withPersonalWorkspace uses only the current personal outbound enrollment.
// In particular, it does not resolve a default Runner or open a local workspace.
func (rt *Runners) withPersonalWorkspace(ctx context.Context, owner, id, enrollment string, use func(Handle) error) error {
	rt.mu.Lock()
	row, err := personalRunner(ctx, rt.q, owner, id)
	if err == nil {
		err = checkWorkHost(ctx, rt.q, id)
	}
	var client *outbound.Client
	digest := personalDigest(row)
	if err == nil && enrollment != "" && enrollment != digest {
		err = ErrRunnerCredential
	}
	if err == nil {
		client, err = rt.sessionLocked(id, digest)
	}
	rt.mu.Unlock()
	if err != nil {
		return err
	}
	info := client.Info()
	handle := &runnerHandle{runners: rt, id: id, digest: digest, ready: info, workspace: info.Workspace}
	err = use(stampedHandle{lease: handle})
	if checkErr := rt.CheckPersonalSession(ctx, owner, id, client); checkErr != nil {
		return checkErr
	}
	return err
}

func (rt *Runners) PersonalDirectories(ctx context.Context, owner, id string, path *string) (DirectoryListing, error) {
	var listing DirectoryListing
	err := rt.withPersonalWorkspace(ctx, owner, id, "", func(handle Handle) error {
		var err error
		listing, err = ListDirectories(ctx, handle, path)
		return err
	})
	return listing, err
}

func (rt *Runners) ResolvePersonalProject(ctx context.Context, owner, id, enrollment, path string) (string, error) {
	var resolved string
	err := rt.withPersonalWorkspace(ctx, owner, id, enrollment, func(handle Handle) error {
		var err error
		resolved, err = ResolveProjectPath(ctx, handle, path)
		return err
	})
	return resolved, err
}

// PreparePersonalWorkspace preserves the original workspace for the runtime ID.
func (rt *Runners) PreparePersonalWorkspace(ctx context.Context, owner, id, enrollment, runtime string) (string, error) {
	if validateBotID(runtime) != nil {
		return "", ErrInvalidPath
	}
	client, err := rt.PersonalConnectionAt(ctx, owner, id, enrollment)
	if err != nil {
		return "", err
	}
	if err := checkWorkHost(ctx, rt.q, id); err != nil {
		return "", err
	}
	dir, err := PrepareMachineBotWorkspace(ctx, client, runtime)
	if err != nil {
		return "", err
	}
	return dir, rt.CheckPersonalSession(ctx, owner, id, client)
}

// OpenPersonalWorkspace opens exactly the enrollment and workspace pinned by the caller.
// Calls on the lease retain the Runner credential check across reconnects.
func (rt *Runners) OpenPersonalWorkspace(ctx context.Context, owner, id, enrollment, workspace string) (Handle, error) {
	if enrollment == "" || !path.IsAbs(workspace) || workspace == "/" {
		return nil, ErrInvalidPath
	}
	if err := checkWorkHost(ctx, rt.q, id); err != nil {
		return nil, err
	}
	client, err := rt.PersonalConnectionAt(ctx, owner, id, enrollment)
	if err != nil {
		return nil, err
	}
	if err := rt.CheckPersonalSession(ctx, owner, id, client); err != nil {
		return nil, err
	}
	return stampedHandle{lease: &runnerHandle{runners: rt, id: id, digest: enrollment, ready: client.Info(), workspace: workspace}}, nil
}

// CreatePersonalWorkspace provisions a fresh directory without removing user files.
func (rt *Runners) CreatePersonalWorkspace(ctx context.Context, owner, id, enrollment, runtime string) (string, error) {
	var dir string
	err := rt.withPersonalWorkspace(ctx, owner, id, enrollment, func(handle Handle) error {
		base := handle.Workspace()
		if !path.IsAbs(base) || base == "/" || path.Base(runtime) != runtime || runtime == "" || runtime == "." || runtime == ".." {
			return ErrInvalidPath
		}
		dir = path.Join(path.Dir(base), "account-workspaces", runtime, uuid.NewV7().String())
		env, err := handle.Env(ctx, base, nil)
		if err != nil {
			return err
		}
		return env.CreateDir(ctx, dir, &runnerenv.CreateDirOptions{Recursive: new(true)})
	})
	return dir, err
}

func (rt *Runners) PersonalRecentProjects(ctx context.Context, owner, bot, id string) ([]string, error) {
	projects := []string{}
	err := rt.withPersonalWorkspace(ctx, owner, id, "", func(handle Handle) error {
		paths, err := rt.q.ListAccountRecentProjects(ctx, sqlc.ListAccountRecentProjectsParams{UserID: owner, BotID: bot, RunnerID: id})
		if err != nil {
			return err
		}
		for _, path := range paths {
			if dir, err := ResolveProjectPath(ctx, handle, path); err == nil {
				projects = append(projects, dir)
				if len(projects) == 8 {
					break
				}
			}
		}
		return ctx.Err()
	})
	return projects, err
}

func (rt *Runners) changePersonal(ctx context.Context, owner, id string, run func(*sqlc.Queries, sqlc.GetPersonalRunnerRow) error) error {
	tx, err := rt.accountDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := rt.q.WithTx(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return err
	}
	row, err := personalRunner(ctx, q, owner, id)
	if err != nil {
		return err
	}
	if err := run(q, row); err != nil {
		return err
	}
	return tx.Commit()
}

func (rt *Runners) IssuePersonalCode(ctx context.Context, owner, id string) (string, error) {
	code := rand.Text()
	rt.mu.Lock()
	var stale *outbound.Client
	err := rt.changePersonal(ctx, owner, id, func(q *sqlc.Queries, row sqlc.GetPersonalRunnerRow) error {
		prefix := personalLease(row)
		if strings.HasPrefix(row.CredentialDigest, prefix) {
			return ErrRunnerConflict
		}
		if err := q.RevokeRunnerCredential(ctx, id); err != nil {
			return err
		}
		stale = rt.sessions[id].client
		n, err := q.IssueRunnerCode(ctx, sqlc.IssueRunnerCodeParams{
			RunnerID: id, CodeDigest: prefix + runnerDigest(code), ExpiresAt: time.Now().Add(10 * time.Minute).UnixMilli(),
		})
		if err == nil && n != 1 {
			return ErrRunnerConflict
		}
		return err
	})
	if err == nil && stale != nil {
		delete(rt.sessions, id)
		rt.notifyLocked()
	}
	rt.mu.Unlock()
	if err != nil {
		return "", err
	}
	if stale != nil {
		stale.Close()
	}
	return code, nil
}

func (rt *Runners) enrollPersonal(ctx context.Context, id, code string) (string, error) {
	token := rand.Text()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	err := rt.changePersonal(ctx, "", id, func(q *sqlc.Queries, row sqlc.GetPersonalRunnerRow) error {
		prefix := personalLease(row)
		n, err := q.RedeemRunnerCode(ctx, sqlc.RedeemRunnerCodeParams{
			RunnerID: id, CodeDigest: prefix + runnerDigest(code), CredentialDigest: prefix + runnerDigest(token), Now: time.Now().UnixMilli(),
		})
		if err == nil && n != 1 {
			return ErrRunnerCredential
		}
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrRunnerQuarantined) {
		err = ErrRunnerCredential
	}
	if err != nil {
		return "", err
	}
	return token, nil
}

func (rt *Runners) RemovePersonalPairing(ctx context.Context, owner, id string, remove bool) error {
	rt.mu.Lock()
	err := rt.changePersonal(ctx, owner, id, func(q *sqlc.Queries, _ sqlc.GetPersonalRunnerRow) error {
		if !remove {
			return q.RevokeRunnerCredential(ctx, id)
		}
		n, err := q.DeleteRunnerIfUnused(ctx, id)
		if err == nil && n != 1 {
			return ErrRunnerInUse
		}
		return err
	})
	var session *outbound.Client
	if err == nil {
		session = rt.sessions[id].client
		delete(rt.sessions, id)
		rt.notifyLocked()
	}
	rt.mu.Unlock()
	if session != nil {
		session.Close()
	}
	return err
}

// CheckPersonalSession detects revocation or replacement while a diagnostic was in progress.
func (rt *Runners) CheckPersonalSession(ctx context.Context, owner, id string, client *outbound.Client) error {
	current, err := rt.PersonalConnection(ctx, owner, id)
	if err == nil && current != client {
		return ErrRunnerCredential
	}
	return err
}

// DisconnectInvalidPersonalSessions closes connections after an account epoch changes.
func (rt *Runners) DisconnectInvalidPersonalSessions(ctx context.Context) {
	var stale []*outbound.Client
	rt.mu.Lock()
	for id, session := range rt.sessions {
		current, err := rt.identity(ctx, id)
		if err != nil || current != session.digest {
			stale = append(stale, session.client)
			delete(rt.sessions, id)
		}
	}
	if len(stale) != 0 {
		rt.notifyLocked()
	}
	rt.mu.Unlock()
	for _, session := range stale {
		session.Close()
	}
}
