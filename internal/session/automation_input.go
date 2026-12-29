package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// ErrAutomationChanged means a scheduled snapshot is no longer current.
var ErrAutomationChanged = errors.New("automation changed before scheduled input")

// ErrAutomationNoModel lets an owner save a schedule before selecting a model.
var ErrAutomationNoModel = errors.New(RoutineSkipNoModel)

// ErrAutomationRunnerRemoved marks a saved host Runner that no longer exists.
var ErrAutomationRunnerRemoved = errors.New("automation runner was removed")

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
	Expected       sqlc.Automation
	Run            sqlc.CreateAutomationRunParams
	Target         ScheduledProject
	PreflightGrant string
	Skip           string
}

// AutomationTargetEligible applies the same rule to saves, admission, and the session picker.
func AutomationTargetEligible(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, botID string) (bool, error) {
	if conv.BotID != botID || strings.HasPrefix(conv.ChannelKey, "automation:") {
		return false, nil
	}
	o, err := q.GetSessionOwner(ctx, conv.ID)
	if err != nil || o.AutomationID != "" {
		return false, err
	}
	return acceptsIndependentInput(ctx, q, conv)
}

// ErrAutomationTarget identifies a binding that cannot accept an Automation input.
var ErrAutomationTarget = errors.New(routineSkipTargetSession)

func AutomationTarget(ctx context.Context, q *sqlc.Queries, botID string, id sql.NullInt64) (sqlc.Session, error) {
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
	if ok, err := AutomationTargetEligible(ctx, q, conv, botID); err != nil || !ok {
		return sqlc.Session{}, cmp.Or(err, ErrAutomationTarget)
	}
	return conv, nil
}

// ResolveAutomation checks the same target before the probe and under the
// input writer. Only this Automation's work counts as overlap on a shared Session.
func ResolveAutomation(ctx context.Context, q *sqlc.Queries, row sqlc.Automation) (sqlc.Session, ScheduledProject, string, error) {
	var conv sqlc.Session
	var project ScheduledProject
	bot, err := q.GetBot(ctx, row.BotID)
	if err != nil {
		return conv, project, "", err
	}
	runnerID, cwd := row.RunnerID, row.Cwd
	if row.Session == "session" {
		conv, err = AutomationTarget(ctx, q, row.BotID, row.TargetSessionID)
		if errors.Is(err, ErrAutomationTarget) {
			return conv, project, routineSkipTargetSession, nil
		}
		if err != nil {
			return conv, project, "", err
		}
		runnerID, cwd = conv.RunnerID, conv.Cwd
	}
	busy, err := q.CountBoundAutomationPending(ctx, row.ID)
	if err != nil {
		return conv, project, "", err
	}
	if busy > 0 {
		return conv, project, RoutineSkipBusy, nil
	}
	if bot.ModelID == "" && conv.ModelID == "" {
		return conv, project, RoutineSkipNoModel, nil
	}
	project, err = scheduledProject(ctx, q, bot, runnerID, cwd)
	if errors.Is(err, sql.ErrNoRows) {
		return conv, project, RoutineRemovedRunner(project.RunnerID), nil
	}
	return conv, project, "", err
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
	out, err := storeAutomationInput(ctx, q, in, s.accountAutomation)
	if err != nil || !out.Created {
		return AutomationInputResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return AutomationInputResult{}, err
	}
	user := ""
	if s.accountAutomation != nil {
		user = in.Expected.UserID
	}
	s.Changes.PublishFor(user, change.TopicBots, change.TopicBoard, change.TopicAutomations)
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
	startNew := true
	if in.Expected.Session == "reuse" {
		prev, err := q.GetLatestAutomationSession(ctx, in.Expected.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return conv, err
		}
		if err == nil {
			last, err := q.LastAutomationRunLocation(ctx, prev.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return conv, err
			}
			startNew = err == nil && last.RunnerID != in.Target.RunnerID
			if !startNew && prev.RunnerID != in.Expected.RunnerID {
				n, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{RunnerID: in.Expected.RunnerID, ID: prev.ID, BotID: in.Expected.BotID})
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
			UserID:     in.Expected.UserID,
			BotID:      in.Expected.BotID,
			ChannelKey: sessionPrefix + uuid.NewV7().String(),
			Title:      in.Expected.Name,
			CreatedAt:  in.Run.CreatedAt,
		})
		if err != nil {
			return conv, err
		}
		if conv.RunnerID != in.Target.RunnerID {
			n, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{RunnerID: in.Expected.RunnerID, ID: conv.ID, BotID: in.Expected.BotID})
			if err != nil {
				return conv, err
			}
			if n != 1 {
				return conv, fmt.Errorf("could not set Runner %q for Automation session %d", in.Expected.RunnerID, conv.ID)
			}
		}
	}
	if err := q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: conv.ID, BotID: in.Expected.BotID, Cwd: in.Expected.Cwd}); err != nil {
		return conv, err
	}
	return conv, nil
}

// StoreAutomationInput stores a run and input in the caller's control transaction.
// The caller must wake native delivery after commit only when the run has an input.
// A skipped run has no input and its session ID is 0.
func StoreAutomationInput(ctx context.Context, q *sqlc.Queries, in AutomationInput, account *AccountAutomationExecution) (AutomationInputResult, error) {
	return storeAutomationInput(ctx, q, in, account)
}

func storeAutomationInput(ctx context.Context, q *sqlc.Queries, in AutomationInput, account *AccountAutomationExecution) (AutomationInputResult, error) {
	// Take the SQLite writer before reading, so an edit or a deletion cannot pass a check before the insert.
	if err := q.LockOperations(ctx); err != nil {
		return AutomationInputResult{}, err
	}
	if err := db.RequireBotExists(ctx, q, in.Expected.BotID); err != nil {
		return AutomationInputResult{}, err
	}
	expected := in.Expected
	current, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: expected.ID, BotID: expected.BotID, UserID: expected.UserID})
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
	if account != nil {
		conv, err = AccountAutomationTarget(ctx, q, current, account.Denied)
		if err == nil {
			in.Run.AccountGrant, in.Target, err = account.Pin(ctx, q, current, conv)
		}
		if (err == nil || errors.Is(err, ErrAutomationNoModel)) && in.Run.DueAt.Valid && in.Run.AccountGrant != current.AccountGrant {
			err = account.Denied
		}
		switch {
		case errors.Is(err, ErrNotFound), errors.Is(err, sql.ErrNoRows):
			in.Skip, err = routineSkipTargetSession, nil
		case errors.Is(err, ErrAutomationNoModel):
			in.Skip, err = RoutineSkipNoModel, nil
		case errors.Is(err, ErrAutomationRunnerRemoved):
			in.Skip, err = RoutineRemovedRunner(in.Target.RunnerID), nil
		case err == nil && in.PreflightGrant != "" && in.PreflightGrant != in.Run.AccountGrant:
			return AutomationInputResult{}, fmt.Errorf("%w: the Runner changed during its check; run it again", engine.ErrBusy)
		}
		if err != nil {
			if !in.Run.DueAt.Valid || (!errors.Is(err, account.Denied) &&
				!errors.Is(err, sql.ErrNoRows) && !errors.Is(err, ErrNotFound)) {
				return AutomationInputResult{}, err
			}
			in.Run.AccountGrant, in.Skip = "", "save the Automation to authorize its schedule"
		}
		if in.Skip == "" {
			n, err := q.CountBoundAutomationPending(ctx, current.ID)
			if err != nil {
				return AutomationInputResult{}, err
			}
			if n > 0 {
				in.Skip = RoutineSkipBusy
			}
		}
	} else if in.Skip != RoutineSkipMissed {
		var project ScheduledProject
		var skip string
		conv, project, skip, err = ResolveAutomation(ctx, q, current)
		if err != nil {
			return AutomationInputResult{}, err
		}
		if skip != "" {
			in.Skip = skip
		} else if project != in.Target {
			return AutomationInputResult{}, fmt.Errorf("%w: the Automation project or Runner changed during its check; run it again", engine.ErrBusy)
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
		notify := account == nil
		if account != nil && in.Run.AccountGrant != "" {
			scope := sqlc.Session{UserID: current.UserID, BotID: current.BotID}
			notify, err = account.CanNotify(ctx, q, scope, in.Run.ID)
			if err != nil {
				return AutomationInputResult{}, err
			}
		}
		if notify {
			if err := queueAutomationOutbox(ctx, q, in.Run.ID, 0, in.Run.CreatedAt, nil, nil); err != nil {
				return AutomationInputResult{}, err
			}
		} else if account != nil && account.Host != nil && account.Host(ctx, q, current.UserID, current.BotID) == nil {
			if run, rErr := q.GetAutomationRun(ctx, in.Run.ID); rErr == nil && routineFailure(run) {
				if _, infoErr := q.GetAutomationOutboxInfo(ctx, in.Run.ID); errors.Is(infoErr, sql.ErrNoRows) {
					if err := q.SetAutomationRunNotificationNote(ctx, sqlc.SetAutomationRunNotificationNoteParams{
						ID: in.Run.ID, NotificationNote: "not delivered: no notification target",
					}); err != nil {
						return AutomationInputResult{}, err
					}
				}
			}
		}
		return AutomationInputResult{Skip: in.Skip, Created: true}, nil
	}
	if current.Session != "session" {
		if account != nil {
			in.Expected.RunnerID, in.Expected.Cwd = in.Target.RunnerID, in.Target.Cwd
		}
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
