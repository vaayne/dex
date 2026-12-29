package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

type cliAuthorization struct {
	Model           engine.ModelRef
	ProviderVersion int64
	BotVersion      string
	Runner          runnerGrant
	CLIRunner       runnerGrant
	Cwd             string
}

func (a cliAuthorization) cliRunner() runnerGrant {
	if a.CLIRunner.ID != "" {
		return a.CLIRunner
	}
	return a.Runner
}

func (a cliAuthorization) provider(ctx context.Context, q *sqlc.Queries, user, runtime string) (sqlc.Provider, error) {
	access, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: user, RuntimeID: runtime})
	if err != nil {
		return sqlc.Provider{}, cliScopeError(err)
	}
	if access != a.BotVersion {
		return sqlc.Provider{}, ErrDenied
	}
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: a.Model.Provider})
	if err != nil {
		return sqlc.Provider{}, cliScopeError(err)
	}
	cliGrant := a.cliRunner()
	if p.Api != "oar" || p.CreatedAt != a.ProviderVersion ||
		cmp.Or(p.RunnerID, runner.LocalID) != cliGrant.ID || (p.Models != "" && !slices.Contains(strings.Split(p.Models, ","), a.Model.ModelID)) {
		return sqlc.Provider{}, ErrDenied
	}
	if cliGrant.ID == a.Runner.ID && a.Runner.ID != runner.LocalID && (a.Runner.Enrollment == "" || a.Cwd == "") {
		return sqlc.Provider{}, ErrDenied
	}
	if cliGrant.ID != a.Runner.ID {
		if _, err := accountAdminEpoch(ctx, q, user); err != nil {
			return sqlc.Provider{}, ErrDenied
		}
		if err := cliGrant.check(ctx, q, user); err != nil {
			return sqlc.Provider{}, err
		}
	}
	return p, a.Runner.check(ctx, q, user)
}

func (c *Chat) cliLocation(ctx context.Context, q *sqlc.Queries, s sqlc.Session, runtime, cliRunner string) (runnerGrant, runnerGrant, string, error) {
	binding, err := sessionRunnerGrant(ctx, q, s)
	if err != nil {
		return runnerGrant{}, runnerGrant{}, "", err
	}
	cwd := s.Cwd
	if binding.ID == "" {
		binding, err = c.defaultHostRunner(ctx, q, s)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
		bot, err := q.GetBot(ctx, s.BotID)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
		cwd = cmp.Or(cwd, bot.Cwd)
	}
	if binding.ID == runner.LocalID {
		cwd, err = c.resolveLocalProject(ctx, runtime, cwd)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
	} else if binding.Enrollment != "" && cwd == "" {
		cwd, err = q.AccountRunnerWorkspace(ctx, workspaceKey(s, binding))
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
	}
	if binding.ID == cliRunner {
		if cliRunner != runner.LocalID && binding.Enrollment == "" {
			return runnerGrant{}, runnerGrant{}, "", ErrDenied
		}
		return binding, binding, cwd, nil
	}
	// Cross-runner CLI turns (workspace on one Runner, CLI provider on another) are admin-only.
	epoch, err := accountAdminEpoch(ctx, q, c.user)
	if err != nil {
		return runnerGrant{}, runnerGrant{}, "", ErrDenied
	}
	var cliGrant runnerGrant
	if cliRunner == runner.LocalID {
		cliGrant = runnerGrant{ID: runner.LocalID, HostEpoch: fmt.Sprint(epoch)}
	} else {
		enrollment, err := runner.PersonalEnrollment(ctx, q, c.user, cliRunner)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", cliScopeError(err)
		}
		cliGrant = runnerGrant{ID: cliRunner, Enrollment: enrollment}
	}
	return binding, cliGrant, cwd, nil
}

func (c *Chat) pinCLI(ctx context.Context, q *sqlc.Queries, s sqlc.Session, ref engine.Ref, input *engine.Input) error {
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: input.Model.Provider})
	if err != nil {
		return cliScopeError(err)
	}
	if p.Api != "oar" || c.machines == nil {
		return ErrDenied
	}
	binding, cliGrant, cwd, err := c.cliLocation(ctx, q, s, ref.BotID, cmp.Or(p.RunnerID, runner.LocalID))
	if err != nil {
		return err
	}
	access, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: c.user, RuntimeID: ref.BotID})
	if err != nil {
		return err
	}
	auth := cliAuthorization{Model: input.Model, ProviderVersion: p.CreatedAt, BotVersion: access, Runner: binding, CLIRunner: cliGrant, Cwd: cwd}
	if _, err := auth.provider(ctx, q, c.user, ref.BotID); err != nil {
		return err
	}
	receipt, err := json.Marshal(chatAuthorization{CLI: &auth})
	if err != nil {
		return err
	}
	input.CLI, input.RunnerID, input.Cwd = true, binding.ID, cwd
	input.CLIRunnerID = cliGrant.ID
	input.ChatGrant = string(receipt)
	return nil
}

func (c *Chat) cliDispatchScope(ctx context.Context, q *sqlc.Queries, request engine.CLIRequest, a cliAuthorization, checkCwd bool) (sqlc.Session, sqlc.Provider, error) {
	target := request.Target
	if target == nil || target.Model != a.Model || target.RunnerID != a.Runner.ID ||
		(a.Cwd != "" && target.Cwd != a.Cwd) || len(request.Attachments) != 0 {
		return sqlc.Session{}, sqlc.Provider{}, ErrDenied
	}
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: request.Ref.BotID, ExecutionID: sql.NullInt64{Int64: request.Ref.ID, Valid: true},
	})
	if err != nil {
		return s, sqlc.Provider{}, cliScopeError(err)
	}
	if s.UserID != c.user || s.AbortPending != 0 {
		return s, sqlc.Provider{}, ErrDenied
	}
	switch request.Origin {
	case "web":
		if !isWebSource(request.Ref.BotID, s, request.Source) {
			return s, sqlc.Provider{}, ErrDenied
		}
	case "dream":
		if request.Source != "dex:"+request.Ref.BotID+"/dream/"+request.RequestID {
			return s, sqlc.Provider{}, ErrDenied
		}
	case "":
		if request.EntryKind != "dex.task_wake" {
			return s, sqlc.Provider{}, ErrDenied
		}
	case "automation", "task", "event", "parent", "child", "telegram", "feishu", "wechat":
	default:
		if !strings.HasPrefix(request.Origin, "telegram:") && !strings.HasPrefix(request.Origin, "feishu:") && !strings.HasPrefix(request.Origin, "wechat:") {
			return s, sqlc.Provider{}, ErrDenied
		}
	}
	binding, cliGrant, cwd, err := c.cliLocation(ctx, q, s, request.Ref.BotID, a.cliRunner().ID)
	if err != nil {
		return s, sqlc.Provider{}, err
	}
	if binding != a.Runner || cliGrant != a.cliRunner() {
		return s, sqlc.Provider{}, ErrDenied
	}
	if checkCwd {
		if a.Cwd != "" && cwd != a.Cwd {
			return s, sqlc.Provider{}, ErrDenied
		}
		if a.Cwd == "" && target.Cwd != cwd {
			return s, sqlc.Provider{}, ErrDenied
		}
	}
	switch request.Origin {
	case "dream":
		if err := checkDreamReceipt(ctx, q, s, request.RequestID, request.AccountGrant); err != nil {
			return s, sqlc.Provider{}, err
		}
	case "automation":
		if _, err := CheckAutomationRun(ctx, q, s, request.RequestID); err != nil {
			return s, sqlc.Provider{}, err
		}
	case "event":
		if err := CheckEventGrant(ctx, q, s.UserID, s.BotID, request.AccountGrant); err != nil {
			return s, sqlc.Provider{}, err
		}
	case "task", "":
		grant, err := CheckTaskDelivery(ctx, q, s, request.RequestID)
		if err != nil {
			return s, sqlc.Provider{}, err
		}
		if request.Origin == "" && grant != request.AccountGrant {
			return s, sqlc.Provider{}, ErrDenied
		}
	default:
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: c.user})
		if err != nil {
			return s, sqlc.Provider{}, err
		}
		if !personal {
			if _, taskErr := CheckTaskDelivery(ctx, q, s, request.RequestID); taskErr != nil {
				return s, sqlc.Provider{}, ErrDenied
			}
		}
	}
	p, err := a.provider(ctx, q, c.user, request.Ref.BotID)
	return s, p, err
}

func (c *Chat) runCLITurn(ctx context.Context, request engine.CLIRequest, stream engine.CLIStream) (string, string) {
	// Older inputs can have a committed CLI result without an account grant.
	// Project that result only in its original account and Session.
	if request.AccountGrant == "" {
		receipt, err := c.dispatchedCLIReceipt(ctx, request)
		if err != nil {
			return "", engine.CLIUnknownOutcome
		}
		if receipt.ProviderID != "" && stream.OnProvider != nil {
			stream.OnProvider(receipt.ProviderID)
		}
		if receipt.Answer.Valid {
			return receipt.Answer.String, ""
		}
		return "", cmp.Or(receipt.Failure.String, engine.CLIUnknownOutcome)
	}
	var grant chatAuthorization
	if c.machines == nil || json.Unmarshal([]byte(request.AccountGrant), &grant) != nil || grant.CLI == nil {
		return "", ErrDenied.Error()
	}
	a := *grant.CLI
	s, provider, err := c.cliDispatchScope(ctx, c.q, request, a, true)
	if err != nil {
		return "", ErrDenied.Error()
	}
	var dispatched atomic.Bool
	check := func(ctx context.Context) error {
		_, _, err := c.cliDispatchScope(ctx, c.q, request, a, !dispatched.Load())
		return err
	}
	// The native entry also makes duplicate Web request IDs in other Sessions
	// independent. An unfinished dispatch receipt must never be replayed.
	key := fmt.Sprintf("account-cli/%d/%d/%d", s.ID, request.Ref.ID, request.InputID)
	prior, err := c.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: c.user, Key: key})
	if err == nil {
		var outcome cliOutcome
		if prior.Action != "account-cli" || prior.SessionID != s.ID || json.Unmarshal([]byte(prior.Result), &outcome) != nil {
			return "", engine.CLIUnknownOutcome
		}
		return outcome.Answer, outcome.Failure
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", engine.CLIUnknownOutcome
	}
	cliGrant := a.cliRunner()
	var pin engine.CLIBinding
	if cliGrant.ID == runner.LocalID || cliGrant.ID != a.Runner.ID {
		pin, err = c.bots.PinCLITurn(ctx, cliGrant.ID, request.Ref.BotID, s.ID, *request.Target)
	} else {
		client, connectErr := c.machines.PersonalConnectionAt(ctx, c.user, cliGrant.ID, cliGrant.Enrollment)
		if connectErr != nil {
			return "", "The personal Runner for this CLI input is unavailable."
		}
		pin, err = engine.PinAccountCLI(ctx, client, cliGrant.ID, a.Cwd)
	}
	if err != nil {
		if cliGrant.ID == runner.LocalID || cliGrant.ID != a.Runner.ID {
			return "", err.Error()
		}
		return "", "The Runner or project for this CLI input is unavailable."
	}
	history, err := c.bots.CLIHistory(ctx, request.Ref, request.InputID)
	if err != nil {
		return "", "Dex could not read the CLI conversation."
	}
	pin.Command, pin.Runtime = provider.Command, provider.Args
	missed, _ := history.Since(0)
	if existing, bErr := c.q.GetCliBinding(ctx, s.ID); bErr == nil {
		var resumable bool
		missed, resumable = history.Since(existing.SeenInput)
		if resumable && existing.ExternalID.Valid &&
			existing.ProviderID == provider.ID && existing.ModelID == a.Model.ModelID &&
			existing.RunnerID == pin.RunnerID && existing.Cwd == pin.Cwd && existing.HostKey == pin.HostKey {
			pin.ExternalID = existing.ExternalID.String
			pin.InstructionsHash = existing.InstructionsHash
		}
	}

	var hooks engine.CLITurnHooks
	hooks.BeforeInput = func(ctx context.Context) error {
		err := c.writeControl(ctx, func(q *sqlc.Queries) error {
			if _, _, err := c.cliDispatchScope(ctx, q, request, a, true); err != nil {
				return err
			}
			n, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{
				UserID: c.user, Key: key, BotID: s.BotID, SessionID: s.ID,
				SourceRequestID: request.RequestID, Action: "account-cli",
			})
			if err == nil && n == 0 {
				return errors.New("the CLI dispatch already has a receipt")
			}
			if err != nil {
				return err
			}
			if request.RequestID != "" {
				submissionID := session.AccountWebReceiptID(c.user, s.ID, request.RequestID)
				if _, subErr := q.GetSubmission(ctx, submissionID); errors.Is(subErr, sql.ErrNoRows) {
					submissionID = request.RequestID
				}
				if _, subErr := q.GetSubmission(ctx, submissionID); subErr == nil {
					if err := q.ClaimCliAttempt(ctx, submissionID); err != nil {
						return err
					}
					if _, err := q.SetCliAttemptProvider(ctx, sqlc.SetCliAttemptProviderParams{
						SubmissionID: submissionID, ProviderID: provider.ID,
					}); err != nil {
						return err
					}
					if _, err := q.DispatchCliAttempt(ctx, submissionID); err != nil {
						return err
					}
				}
			}
			return nil
		})
		dispatched.Store(err == nil)
		return err
	}
	_, adminErr := accountAdminEpoch(ctx, c.q, c.user)
	isAdmin := adminErr == nil
	hooks.SetExternalID = func(ctx context.Context, externalID string) error {
		if pin.RunnerID != runner.LocalID && !isAdmin {
			return check(ctx)
		}
		return c.recordLocalCLIBinding(ctx, request, a, pin, externalID)
	}
	hooks.ReplaceSession = func(ctx context.Context, externalID string) error {
		if pin.RunnerID != runner.LocalID && !isAdmin {
			return nil
		}
		return c.writeControl(ctx, func(q *sqlc.Queries) error {
			cur, err := q.GetSession(ctx, s.ID)
			if err != nil {
				return err
			}
			if cur.UserID != c.user {
				return ErrDenied
			}
			_, err = q.ReplaceCliSession(ctx, sqlc.ReplaceCliSessionParams{
				SessionID: s.ID, ExternalID: sql.NullString{String: externalID, Valid: externalID != ""},
			})
			return err
		})
	}
	hooks.OnInstructions = func(hash string) {
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = c.writeControl(write, func(q *sqlc.Queries) error {
			_, err := q.SetCliInstructionsHash(write, sqlc.SetCliInstructionsHashParams{
				SessionID: s.ID, InstructionsHash: hash,
			})
			return err
		})
	}
	hooks.Authorize = check
	if c.cliChanges != nil {
		hooks.OnLiveChange = func() { c.cliChanges.PublishFor(c.user, change.TopicSessions, change.TopicBoard) }
	}
	if c.cliMCP != nil {
		source := engine.TaskContext{
			BotID: request.Ref.BotID, ConversationID: request.Ref.ID, SourceRequestID: request.RequestID,
			AccountModel: a.Model, AccountGrant: request.AccountGrant, AccountOrigin: request.Origin, AccountSource: request.Source,
			RunInputIDs: []string{request.RequestID},
		}
		cliInput := engine.Input{
			Origin:       request.Origin,
			Source:       request.Source,
			Child:        s.ParentID.Valid,
			FrontDesk:    s.ChannelKey == session.MainKey && !s.ParentID.Valid,
			ReportToMain: !s.ParentID.Valid && s.ChannelKey != session.MainKey && !strings.HasPrefix(request.Origin, engine.IndependentRequestOrigin),
		}
		if request.Origin == "task" {
			cliInput.TaskDelivery = true
		} else if delivery, active, dErr := task.ActiveDeliveryTask(ctx, c.q, s.ID); dErr == nil && active && delivery.UserID == s.UserID && delivery.ResponsibleSessionID.Int64 == s.ID {
			cliInput.TaskDelivery = true
		}
		hooks.Revoke, err = c.bots.GrantAccountCLIMCP(ctx, c.cliMCP, source, &pin,
			engine.AccountCLITurn{User: c.user, Runner: cliGrant.ID, Input: cliInput, AllowHostBridge: adminErr == nil, Authorize: check, Dispatched: dispatched.Load})
		if err != nil {
			if strings.Contains(err.Error(), "Dex MCP bridge") {
				return "", err.Error()
			}
			return "", "Dex could not grant the CLI tool scope."
		}
	}

	turn, stopTurn := context.WithCancelCause(ctx)
	guardDone := make(chan struct{})
	go func() {
		defer close(guardDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-turn.Done():
				return
			case <-ticker.C:
				if err := check(turn); err != nil {
					stopTurn(err)
					return
				}
			}
		}
	}()
	defer func() {
		stopTurn(nil)
		<-guardDone
	}()
	runtime := &cliRuntimeGrant{receipt: request.AccountGrant, inputID: request.InputID, check: check}
	c.cliRuntime.Store(request.Ref, runtime)
	defer c.cliRuntime.CompareAndDelete(request.Ref, runtime)
	if stream.OnProvider != nil {
		stream.OnProvider(a.Model.Provider)
	}
	prompt := engine.CLIPrompt{Request: request, History: history, Missed: missed}
	session.ApplyAccountCLIPrompt(s, request.Source, request.Origin, &pin, &prompt)
	answer, failure := c.bots.PromptCLI(turn, pin, prompt, stream, hooks)
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	canceled := ctx.Err() != nil
	err = c.writeControl(write, func(q *sqlc.Queries) error {
		if canceled {
			return nil
		}
		if _, _, err := c.cliDispatchScope(write, q, request, a, !dispatched.Load()); err != nil {
			answer, failure = "", ErrDenied.Error()
		}
		if !dispatched.Load() {
			return nil
		}
		result, err := json.Marshal(cliOutcome{Answer: answer, Failure: failure})
		if err != nil {
			return err
		}
		count, err := q.FinishAccountCLIInput(write, sqlc.FinishAccountCLIInputParams{
			UserID: c.user, Key: key, SessionID: s.ID, Result: string(result),
		})
		if err == nil && count != 1 {
			return errors.New("the CLI dispatch has no unfinished receipt")
		}
		if err != nil {
			return err
		}
		if request.RequestID != "" {
			submissionID := session.AccountWebReceiptID(c.user, s.ID, request.RequestID)
			if _, subErr := q.GetSubmission(write, submissionID); errors.Is(subErr, sql.ErrNoRows) {
				submissionID = request.RequestID
			}
			if _, err := q.FinishCliAttempt(write, sqlc.FinishCliAttemptParams{
				SubmissionID: submissionID,
				Answer:       sql.NullString{String: answer, Valid: failure == ""},
				Failure:      sql.NullString{String: failure, Valid: failure != ""},
			}); err != nil {
				return err
			}
		}
		if failure == "" {
			_, err = q.SetCliSeenInput(write, sqlc.SetCliSeenInputParams{SessionID: s.ID, SeenInput: request.InputID})
			return err
		}
		return nil
	})
	if canceled {
		return "", engine.CLIUnknownOutcome
	}
	if err != nil {
		return "", engine.CLIUnknownOutcome
	}
	return answer, failure
}

func (c *Chat) recordLocalCLIBinding(ctx context.Context, request engine.CLIRequest, a cliAuthorization, pin engine.CLIBinding, externalID string) error {
	return c.writeControl(ctx, func(q *sqlc.Queries) error {
		s, p, err := c.cliDispatchScope(ctx, q, request, a, false)
		if err != nil {
			return err
		}
		previous, err := q.GetCliBinding(ctx, s.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// An older process still needs its host and process group for cleanup.
		if previous.ProcessGroup != 0 {
			return nil
		}
		if err == nil && previous.ProviderID == p.ID && previous.ModelID == a.Model.ModelID &&
			previous.Command == p.Command && previous.Runtime == p.Args &&
			previous.RunnerID == pin.RunnerID && previous.Cwd == pin.Cwd && previous.HostKey == pin.HostKey {
			_, err = q.SetCliExternalID(ctx, sqlc.SetCliExternalIDParams{
				SessionID: s.ID, ExternalID: sql.NullString{String: externalID, Valid: externalID != ""},
			})
			return err
		}
		if err := q.DeleteCliBinding(ctx, s.ID); err != nil {
			return err
		}
		if err := q.CreateCliBinding(ctx, sqlc.CreateCliBindingParams{
			SessionID: s.ID, ProviderID: p.ID, ModelID: a.Model.ModelID, Command: p.Command, Runtime: p.Args,
			RunnerID: pin.RunnerID, Cwd: pin.Cwd, HostKey: pin.HostKey,
		}); err != nil {
			return err
		}
		_, err = q.SetCliExternalID(ctx, sqlc.SetCliExternalIDParams{
			SessionID: s.ID, ExternalID: sql.NullString{String: externalID, Valid: externalID != ""},
		})
		return err
	})
}

func (c *Chat) dispatchedCLIReceipt(ctx context.Context, request engine.CLIRequest) (sqlc.CliAttempt, error) {
	conv, err := c.q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: request.Ref.BotID, ExecutionID: sql.NullInt64{Int64: request.Ref.ID, Valid: true},
	})
	if err != nil {
		return sqlc.CliAttempt{}, err
	}
	sub, err := c.q.GetSubmission(ctx, request.RequestID)
	if err != nil {
		return sqlc.CliAttempt{}, err
	}
	if conv.UserID != c.user || sub.UserID != c.user || sub.SessionID != conv.ID || conv.AbortPending != 0 {
		return sqlc.CliAttempt{}, ErrDenied
	}
	receipt, err := c.q.GetCliAttempt(ctx, sub.ID)
	if err == nil && receipt.Unsent != 0 {
		return sqlc.CliAttempt{}, ErrDenied
	}
	return receipt, err
}

// FollowDispatchedCLI reads the outcome of an existing native input.
func (c *Chat) FollowDispatchedCLI(ctx context.Context, conv sqlc.Session, id string) (*engine.Submission, error) {
	if conv.UserID != c.user || !conv.ExecutionID.Valid {
		return nil, engine.ErrNotFound
	}
	runtime, err := c.q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: conv.UserID, BotID: conv.BotID})
	if err != nil {
		return nil, err
	}
	return c.bots.Submit(ctx, engine.Ref{BotID: runtime, ID: conv.ExecutionID.Int64}, engine.Input{
		RequestID:       id,
		BeforeAdmission: func(context.Context) error { return engine.ErrNotFound },
	})
}

func cliScopeError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	return err
}

type cliOutcome struct {
	Answer  string
	Failure string
}
