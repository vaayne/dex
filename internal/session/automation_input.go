package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// ErrAutomationChanged means a scheduled snapshot is no longer current.
var ErrAutomationChanged = errors.New("automation changed before scheduled input")

// These pre-start reasons are safe to store and put on a channel. Busy overlap is not a failure.
const (
	RoutineSkipNoModel       = "the bot has no model"
	RoutineSkipMissed        = "dex did not run at the scheduled time"
	RoutineSkipBusy          = "the session of the automation is busy"
	routineSkipTargetSession = "the target session is missing or cannot accept Automation inputs"
)

const (
	routineRunnerPrefix      = "the Runner "
	routineUnavailableSuffix = " is unavailable"
	routineRemovedSuffix     = " was removed"
)

// RoutineUnavailableRunner describes a failed probe without including its diagnostics.
func RoutineUnavailableRunner(name string) string {
	return routineRunnerPrefix + name + routineUnavailableSuffix
}

// RoutineRemovedRunner describes a deleted Runner by its saved ID.
func RoutineRemovedRunner(id string) string {
	return routineRunnerPrefix + id + routineRemovedSuffix
}

// AutomationInput binds one run record to its durable message intent.
type AutomationInput struct {
	Expected sqlc.Automation
	Run      sqlc.CreateAutomationRunParams
	Target   ScheduledWorkdir
	Skip     string
}

// AutomationTargetEligible applies the same rule to saves, admission, and the session picker.
func AutomationTargetEligible(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, botID string) (bool, error) {
	if conv.BotID != botID {
		return false, nil
	}
	o, err := q.GetSessionOwner(ctx, conv.ID)
	if err != nil || o.AutomationID != "" {
		return false, err
	}
	if _, err := projectContext(ctx, q, conv); err != nil {
		return false, err
	}
	return acceptsScheduledInput(ctx, q, conv)
}

// ErrAutomationTarget identifies a binding that cannot accept an Automation input.
var ErrAutomationTarget = errors.New(routineSkipTargetSession)

func AutomationTarget(ctx context.Context, q *sqlc.Queries, botID string, projectID sql.NullString, id sql.NullInt64) (sqlc.Session, error) {
	if !id.Valid {
		return sqlc.Session{}, ErrAutomationTarget
	}
	conv, err := botSession(ctx, q, botID, id.Int64)
	if errors.Is(err, ErrNotFound) {
		return sqlc.Session{}, ErrAutomationTarget
	}
	if err != nil {
		return conv, err
	}
	if conv.ProjectID != projectID {
		return sqlc.Session{}, ErrAutomationTarget
	}
	if ok, err := AutomationTargetEligible(ctx, q, conv, botID); err != nil || !ok {
		return sqlc.Session{}, cmp.Or(err, ErrAutomationTarget)
	}
	return conv, nil
}

// ResolveAutomation checks the same target before the probe and under the
// input writer. Only this Automation's work counts as overlap on a shared Session.
func ResolveAutomation(ctx context.Context, q *sqlc.Queries, row sqlc.Automation) (sqlc.Session, ScheduledWorkdir, string, error) {
	var conv sqlc.Session
	var workdir ScheduledWorkdir

	bot, err := q.ActiveProfileByKey(ctx, row.BotID)
	if err != nil {
		return conv, workdir, "", err
	}
	targetID := row.BotID
	if _, err := q.ConvertedProject(ctx, row.BotID); err == nil {
		targetID = "coordinator"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return conv, workdir, "", err
	}
	runnerID, cwd := row.RunnerID, row.Cwd
	if row.Session == "session" {
		conv, err = AutomationTarget(ctx, q, targetID, row.ProjectID, row.TargetSessionID)
		if errors.Is(err, ErrAutomationTarget) {
			return conv, workdir, routineSkipTargetSession, nil
		}
		if err != nil {
			return conv, workdir, "", err
		}
		if targetID != row.BotID {
			binding, err := q.SessionStorage(ctx, conv.ID)
			if err != nil {
				return conv, workdir, "", err
			}
			if binding.StorageKey != row.BotID {
				return conv, workdir, routineSkipTargetSession, nil
			}
		}
		runnerID, cwd = conv.RunnerID, conv.Cwd
	}
	busy, err := q.CountBoundAutomationPending(ctx, row.ID)
	if err != nil {
		return conv, workdir, "", err
	}
	if busy > 0 {
		return conv, workdir, RoutineSkipBusy, nil
	}
	if bot.ModelID == "" && conv.ModelID == "" {
		return conv, workdir, RoutineSkipNoModel, nil
	}
	runnerID, cwd, err = AutomationLocation(ctx, q, row.ProjectID.String, runnerID, cwd)
	if err != nil {
		return conv, workdir, "", err
	}
	workdir, err = scheduledWorkdir(ctx, q, runnerID, cwd)
	if errors.Is(err, sql.ErrNoRows) {
		return conv, workdir, RoutineRemovedRunner(workdir.RunnerID), nil
	}
	return conv, workdir, "", err
}

// AutomationLocation resolves defaults without storing them as overrides.
func AutomationLocation(ctx context.Context, q *sqlc.Queries, id, runnerID, cwd string) (string, string, error) {
	if id == "" {
		return runnerID, cwd, nil
	}
	p, err := q.GetProject(ctx, id)
	if err != nil {
		return "", "", err
	}
	c := sqlc.Session{RunnerID: runnerID, Cwd: cwd}
	err = inheritLocation(&c, p)
	return c.RunnerID, c.Cwd, err
}

// AutomationInputResult describes a committed run or a replay that made no change.
type AutomationInputResult struct {
	SessionID int64
	Skip      string
	Created   bool
}

// EnqueueAutomation commits both records before it wakes native delivery.
func (s *Service) EnqueueAutomation(ctx context.Context, in AutomationInput) (AutomationInputResult, error) {
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AutomationInputResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	out, err := StoreAutomationInput(ctx, q, in)
	if err != nil || !out.Created {
		return AutomationInputResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return AutomationInputResult{}, err
	}
	s.Changes.Publish(change.TopicBots, change.TopicBoard, change.TopicAutomations)
	if out.SessionID != 0 {
		s.WakeSession(out.SessionID)
	} else {
		s.WakeAutomationOutbox(ctx, in.Run.ID)
	}
	return out, nil
}

// bindAutomationSession resolves the Session owned by an Automation run, retaining old
// history when the Runner changes or when session mode is "new".
func bindAutomationSession(ctx context.Context, q *sqlc.Queries, in AutomationInput) (sqlc.Session, error) {
	var conv sqlc.Session
	runnerID, cwd := in.Expected.RunnerID, in.Expected.Cwd
	if in.Expected.ProjectID.Valid {
		// Compare the pinned execution location with this run’s resolved target.
		runnerID, cwd = in.Target.RunnerID, in.Target.Cwd
	}
	key := in.Expected.BotID
	if _, err := q.ConvertedProject(ctx, key); err == nil {
		in.Expected.BotID = "coordinator"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return conv, err
	}
	startNew := true
	if in.Expected.Session == "reuse" {
		prev, err := q.GetLatestAutomationSession(ctx, in.Expected.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return conv, err
		}
		if err == nil {
			if prev.BotID != in.Expected.BotID || prev.ProjectID != in.Expected.ProjectID {
				return conv, ErrAutomationTarget
			}
			last, err := q.LastAutomationRunLocation(ctx, prev.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return conv, err
			}
			startNew = err == nil && (last.RunnerID != in.Target.RunnerID || prev.ProjectID.Valid && last.Cwd != cwd)
			if !startNew && prev.RunnerID != runnerID {
				n, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{RunnerID: runnerID, ID: prev.ID, BotID: in.Expected.BotID})
				if err != nil {
					return conv, err
				}
				startNew = n != 1
			}
			if !startNew {
				conv = prev
			}
		}
	}
	if startNew {
		var err error
		conv, err = q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			ProjectID: in.Expected.ProjectID, BotID: in.Expected.BotID,
			ChannelKey: sessionPrefix + uuid.NewV7().String(),
			Title:      in.Expected.Name,
			CreatedAt:  in.Run.CreatedAt,
		})
		if err != nil {
			return conv, err
		}
		if key != in.Expected.BotID {
			if err := q.BindProjectSession(ctx, sqlc.BindProjectSessionParams{SessionID: conv.ID, StorageKey: key, ProjectID: conv.ProjectID.String}); err != nil {
				return conv, err
			}
		}
		if conv.RunnerID != runnerID {
			n, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{RunnerID: runnerID, ID: conv.ID, BotID: in.Expected.BotID})
			if err != nil {
				return conv, err
			}
			if n != 1 {
				return conv, fmt.Errorf("could not set Runner %q for Automation session %d", runnerID, conv.ID)
			}
		}
	}
	if err := q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: conv.ID, BotID: in.Expected.BotID, Cwd: cwd}); err != nil {
		return conv, err
	}
	return conv, nil
}

// StoreAutomationInput stores a run and input in the caller's control transaction.
// The caller must wake native delivery after commit only when the run has an input.
// A skipped run has no input and its session ID is 0.
func StoreAutomationInput(ctx context.Context, q *sqlc.Queries, in AutomationInput) (AutomationInputResult, error) {
	// Take the SQLite writer before reading, so an edit or a deletion cannot pass a check before the insert.
	if err := q.LockOperations(ctx); err != nil {
		return AutomationInputResult{}, err
	}
	if err := db.RequireExecutionProfile(ctx, q, in.Expected.BotID); err != nil {
		return AutomationInputResult{}, err
	}
	expected := in.Expected
	current, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: expected.ID, BotID: expected.BotID})
	if current.Session == "session" && !current.TargetSessionID.Valid {
		// ON DELETE SET NULL invalidates the binding, not the scheduled snapshot.
		expected.TargetSessionID = sql.NullInt64{}
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && current != expected {
		return AutomationInputResult{}, ErrAutomationChanged
	}
	if err != nil {
		return AutomationInputResult{}, err
	}
	in.Run.AutomationID = current.ID
	var conv sqlc.Session
	if in.Skip != RoutineSkipMissed {
		var workdir ScheduledWorkdir
		var skip string
		conv, workdir, skip, err = ResolveAutomation(ctx, q, current)
		if err != nil {
			return AutomationInputResult{}, err
		}
		if skip != "" {
			in.Skip = skip
		} else if workdir != in.Target {
			return AutomationInputResult{}, fmt.Errorf("%w: the Automation working directory or Runner changed during its check; run it again", engine.ErrBusy)
		}
	}
	if in.Skip != "" {
		in.Run.Status, in.Run.Reason = "skipped", sql.NullString{String: in.Skip, Valid: true}
	} else {
		in.Run.RunnerID, in.Run.Cwd = in.Target.RunnerID, in.Target.Cwd
	}
	created, err := q.CreateAutomationRun(ctx, in.Run)
	if err != nil || created == 0 {
		return AutomationInputResult{}, err
	}
	if in.Skip != "" {
		if err := queueAutomationOutbox(ctx, q, in.Run.ID, 0, in.Run.CreatedAt, nil, nil); err != nil {
			return AutomationInputResult{}, err
		}
		return AutomationInputResult{Skip: in.Skip, Created: true}, nil
	}
	if current.Session != "session" {
		if conv, err = bindAutomationSession(ctx, q, in); err != nil {
			return AutomationInputResult{}, err
		}
		if err = q.SetAutomationRunSession(ctx, sqlc.SetAutomationRunSessionParams{
			SessionID: sql.NullInt64{Int64: conv.ID, Valid: true},
			ID:        in.Run.ID,
		}); err != nil {
			return AutomationInputResult{}, err
		}
	}
	inserted, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: in.Run.ID, SessionID: conv.ID, Content: in.Expected.Prompt, Attachments: "[]", Source: db.SourceAutomation, CreatedAt: in.Run.CreatedAt})
	if err != nil {
		return AutomationInputResult{}, err
	}
	if inserted != 1 {
		return AutomationInputResult{}, errors.New("automation run ID already has an input intent")
	}
	return AutomationInputResult{SessionID: conv.ID, Created: true}, nil
}
