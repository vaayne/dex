package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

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
	var grant string
	var skipped error
	if input.Model.ModelID == "" && bot.OwnerID == a.UserID {
		raw, err := json.Marshal(chatAuthorization{Runner: binding})
		if err != nil {
			return "", project, err
		}
		grant, skipped = string(raw), session.ErrAutomationNoModel
	} else {
		grant, err = pinChatAuthorization(ctx, q, a.UserID, a.BotID, ref.BotID, input.Model, binding)
		if errors.Is(err, ErrDenied) && host {
			p, pErr := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: a.UserID, ID: input.Model.Provider})
			if pErr == nil && p.Api == "oar" && (p.Models == "" || slices.Contains(strings.Split(p.Models, ","), input.Model.ModelID)) {
				access, aErr := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: a.UserID, RuntimeID: ref.BotID})
				if aErr == nil {
					cliAuth := cliAuthorization{Model: input.Model, ProviderVersion: p.CreatedAt, BotVersion: access, Runner: binding, Cwd: project.Cwd}
					if cliMachine := cliRunnerID(p); cliMachine != binding.ID {
						if cliMachine == runner.LocalID {
							cliAuth.CLIRunner = runnerGrant{ID: runner.LocalID, HostEpoch: strconv.FormatInt(epoch, 10)}
						} else if enrollment, eErr := runner.PersonalEnrollment(ctx, q, a.UserID, cliMachine); eErr == nil {
							cliAuth.CLIRunner = runnerGrant{ID: cliMachine, Enrollment: enrollment}
						}
					}
					if _, checkErr := cliAuth.provider(ctx, q, a.UserID, ref.BotID); checkErr == nil {
						var raw []byte
						raw, err = json.Marshal(chatAuthorization{Runner: binding, CLI: &cliAuth})
						grant = string(raw)
					}
				}
			}
		}
		if err != nil {
			return "", project, err
		}
	}
	if !host || a.NotificationRoute == "none" {
		return grant, project, skipped
	}
	destination, err := automationDestination(ctx, q, a)
	if err != nil {
		return "", project, err
	}
	if destination == "" {
		return grant, project, skipped
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return "", project, err
	}
	auth.AutomationDestination = destination
	pinned, err := json.Marshal(auth)
	if err != nil {
		return "", project, err
	}
	return string(pinned), project, skipped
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
	a, err := q.OwnedAutomationByRun(ctx, sqlc.OwnedAutomationByRunParams{RunID: id, UserID: conv.UserID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && a.BotID != conv.BotID {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	run, err := q.GetAutomationRun(ctx, id)
	if err != nil || run.AccountGrant == "" {
		return false, err
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(run.AccountGrant), &auth); err != nil {
		return false, err
	}
	if auth.AutomationDestination == "" || auth.Runner.HostEpoch == "" {
		return false, nil
	}
	if run.Status == "skipped" && !run.SessionID.Valid {
		target, err := session.AccountAutomationTarget(ctx, q, a, ErrDenied)
		if errors.Is(err, ErrDenied) || errors.Is(err, sql.ErrNoRows) || errors.Is(err, session.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		grant, _, pinErr := PinAutomation(ctx, q, a, target)
		if pinErr != nil && !errors.Is(pinErr, session.ErrAutomationNoModel) {
			if errors.Is(pinErr, ErrDenied) || errors.Is(pinErr, session.ErrAutomationRunnerRemoved) {
				return false, nil
			}
			return false, pinErr
		}
		return grant == run.AccountGrant, nil
	}
	if _, err := CheckAutomationRun(ctx, q, conv, id); err != nil {
		if errors.Is(err, ErrDenied) {
			return false, nil
		}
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
	if auth.CLI != nil {
		if _, err := auth.CLI.provider(ctx, q, conv.UserID, runtime); err != nil {
			return "", err
		}
		return grant, nil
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
		if conv.UserID != c.user || conv.AbortPending != 0 {
			return ErrDenied
		}
		if call.AccountOrigin != "automation" || call.AccountSource != "dex:"+conv.BotID+"/automation" {
			return errors.New("automation_report is only available during an Automation run")
		}
		grant, err := CheckAutomationRun(ctx, q, conv, call.SourceRequestID)
		if err != nil {
			return err
		}
		if grant != call.AccountGrant {
			return ErrDenied
		}
		return session.StoreAutomationReport(ctx, q, call.SourceRequestID, report)
	})
}
