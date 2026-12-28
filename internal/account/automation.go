package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
)

// CheckAutomationHost restricts host settings to an administrator's own Bot.
func CheckAutomationHost(ctx context.Context, q *sqlc.Queries, user, botID string) error {
	if _, err := accountAdminEpoch(ctx, q, user); err != nil {
		return err
	}
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		return cliScopeError(err)
	}
	if bot.OwnerID != user {
		return ErrDenied
	}
	return nil
}

// PinAutomation binds the effective project, model and authorization to the run.
func PinAutomation(ctx context.Context, q *sqlc.Queries, a sqlc.Automation, target sqlc.Session) (string, session.ScheduledProject, error) {
	var project session.ScheduledProject
	conv := target
	if conv.ID == 0 {
		conv = sqlc.Session{UserID: a.UserID, BotID: a.BotID, RunnerID: a.RunnerID, Cwd: a.Cwd}
	}
	ref, input, err := resolveSessionInput(ctx, q, a.UserID, conv)
	if err != nil {
		return "", project, err
	}
	bot, err := q.GetBot(ctx, a.BotID)
	if err != nil {
		return "", project, err
	}
	epoch, err := accountAdminEpoch(ctx, q, a.UserID)
	if err != nil && !errors.Is(err, ErrDenied) {
		return "", project, err
	}
	host := err == nil && bot.OwnerID == a.UserID
	if !host && (conv.RunnerID != "" || conv.Cwd != "" || a.NotificationRoute != "none" || a.NotificationTarget.Valid) {
		return "", project, ErrDenied
	}

	var binding runnerGrant
	if host {
		id := cmp.Or(conv.RunnerID, bot.RunnerID, runner.LocalID)
		path := conv.Cwd
		if conv.RunnerID == "" {
			path = cmp.Or(path, bot.Cwd)
		}
		project = session.ScheduledProject{RunnerID: id, Cwd: path}
		binding = runnerGrant{ID: id, HostEpoch: strconv.FormatInt(epoch, 10)}
		if id != runner.LocalID {
			host, err := q.GetRunner(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return "", project, session.ErrAutomationRunnerRemoved
			}
			if err != nil {
				return "", project, cliScopeError(err)
			}
			kind := runner.Kind(host.Kind)
			if host.OwnerID != a.UserID || (kind != runner.KindSSH && (kind != runner.KindE2B || a.RunnerID != "")) {
				return "", project, ErrDenied
			}
			if err := runner.CheckRunnerAccess(ctx, q, a.BotID, id); err != nil {
				return "", project, cliScopeError(err)
			}
			project.Kind, project.Name = kind, host.Name
			binding.HostRevision = hostRunnerRevision(host)
		}
	}
	if input.Model == (engine.ModelRef{}) && bot.OwnerID == a.UserID {
		return "", project, session.ErrAutomationNoModel
	}
	grant, err := pinChatAuthorization(ctx, q, a.UserID, a.BotID, ref.BotID, input.Model, binding)
	if err != nil || a.NotificationRoute == "none" {
		return grant, project, err
	}
	destination, err := automationDestination(ctx, q, a)
	if err != nil || destination == "" {
		return grant, project, err
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return "", project, err
	}
	auth.AutomationDestination = destination
	pinned, err := json.Marshal(auth)
	return string(pinned), project, err
}

func automationDestination(ctx context.Context, q *sqlc.Queries, a sqlc.Automation) (string, error) {
	row, err := q.AutomationDestination(ctx, sqlc.AutomationDestinationParams{
		UserID: a.UserID, BotID: a.BotID, Route: a.NotificationRoute, Target: a.NotificationTarget,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || row.Generation == "" {
		return "", err
	}
	return row.ID + "/" + row.Generation, nil
}

// CanNotifyAutomation checks the original channel selection and the account's current access.
func CanNotifyAutomation(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id string) (bool, error) {
	grant, err := CheckAutomationRun(ctx, q, conv, id)
	if errors.Is(err, ErrDenied) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return false, err
	}
	if auth.AutomationDestination == "" || auth.Runner.HostEpoch == "" {
		return false, nil
	}
	run, err := q.GetAutomationRun(ctx, id)
	if err != nil {
		return false, err
	}
	a, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: run.AutomationID, BotID: conv.BotID, UserID: conv.UserID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	destination, err := automationDestination(ctx, q, a)
	return err == nil && destination == auth.AutomationDestination, err
}

func hostRunnerRevision(host sqlc.Runner) string {
	return fmt.Sprintf("%s/%d/%d", host.Kind, host.CreatedAt, host.UpdatedAt)
}

// CheckAutomationRun rejects a run with a missing, withdrawn or replaced grant.
func CheckAutomationRun(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id string) (string, error) {
	grant, err := q.AccountAutomationRunGrant(ctx, sqlc.AccountAutomationRunGrantParams{
		ID: id, SessionID: conv.ID, UserID: conv.UserID, BotID: conv.BotID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: conv.UserID, BotID: conv.BotID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDenied
	}
	if err != nil {
		return "", err
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return "", ErrDenied
	}
	return grant, authorizeChatModel(ctx, q, conv.UserID, runtime, auth.Primary.Model, grant)
}

// SubmitBackground opens an authorized input in the account's private Bot workspace.
func (c *Chat) SubmitBackground(ctx context.Context, conv sqlc.Session, input engine.Input, grant string) (*engine.Submission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if conv.UserID != c.user {
		return nil, ErrDenied
	}
	return c.submitAccountInput(ctx, conv, input, grant)
}

func (c *Chat) reportAutomation(ctx context.Context, call engine.TaskContext, report session.CheckReport) error {
	return c.writeControl(ctx, func(q *sqlc.Queries) error {
		conv, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
			RuntimeID: call.BotID, ExecutionID: sql.NullInt64{Int64: call.ConversationID, Valid: true},
		})
		if err != nil {
			return err
		}
		if conv.UserID != c.user || conv.AbortPending != 0 || call.AccountOrigin != "automation" ||
			call.AccountSource != "dex:"+conv.BotID+"/automation" {
			return ErrDenied
		}
		grant, err := CheckAutomationRun(ctx, q, conv, call.SourceRequestID)
		if err != nil {
			return err
		}
		if grant != call.AccountGrant {
			return ErrDenied
		}
		if err := authorizeChatModel(ctx, q, c.user, call.BotID, call.AccountModel, grant); err != nil {
			return err
		}
		return session.StoreAutomationReport(ctx, q, call.SourceRequestID, report)
	})
}
