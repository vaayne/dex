package account

import (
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
)

type cliAuthorization struct {
	Model           engine.ModelRef
	ProviderVersion int64
	BotVersion      string
	Runner          runnerGrant
	Cwd             string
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
	if p.Api != "oar" || p.CreatedAt != a.ProviderVersion ||
		p.RunnerID != a.Runner.ID || !slices.Contains(strings.Split(p.Models, ","), a.Model.ModelID) ||
		a.Runner.Enrollment == "" || a.Runner.ID == runner.LocalID || a.Cwd == "" {
		return sqlc.Provider{}, ErrDenied
	}
	return p, a.Runner.check(ctx, q, user)
}

func (c *Chat) pinCLI(ctx context.Context, q *sqlc.Queries, s sqlc.Session, ref engine.Ref, input *engine.Input) error {
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: input.Model.Provider})
	if err != nil {
		return cliScopeError(err)
	}
	if p.Api != "oar" || c.machines == nil {
		return ErrDenied
	}
	binding, err := sessionRunnerGrant(ctx, q, s)
	if err != nil {
		return err
	}
	if binding.Enrollment == "" || binding.ID != p.RunnerID {
		return ErrDenied
	}
	cwd := s.Cwd
	if cwd == "" {
		cwd, err = q.AccountRunnerWorkspace(ctx, workspaceKey(s, binding))
		if err != nil {
			return err
		}
	}
	access, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: c.user, RuntimeID: ref.BotID})
	if err != nil {
		return err
	}
	auth := cliAuthorization{Model: input.Model, ProviderVersion: p.CreatedAt, BotVersion: access, Runner: binding, Cwd: cwd}
	if _, err := auth.provider(ctx, q, c.user, ref.BotID); err != nil {
		return err
	}
	receipt, err := json.Marshal(chatAuthorization{CLI: &auth})
	if err != nil {
		return err
	}
	input.CLI, input.RunnerID, input.Cwd = true, binding.ID, cwd
	input.ChatGrant = string(receipt)
	return nil
}

func (c *Chat) cliDispatchScope(ctx context.Context, q *sqlc.Queries, request engine.CLIRequest, a cliAuthorization) (sqlc.Session, sqlc.Provider, error) {
	target := request.Target
	if target == nil || target.Model != a.Model || target.RunnerID != a.Runner.ID ||
		target.Cwd != a.Cwd || len(request.Attachments) != 0 || request.Origin != "web" {
		return sqlc.Session{}, sqlc.Provider{}, ErrDenied
	}
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: request.Ref.BotID, ExecutionID: sql.NullInt64{Int64: request.Ref.ID, Valid: true},
	})
	if err != nil {
		return s, sqlc.Provider{}, cliScopeError(err)
	}
	if s.UserID != c.user || s.AbortPending != 0 || request.Source != "dex:"+request.Ref.BotID+"/"+s.ChannelKey {
		return s, sqlc.Provider{}, ErrDenied
	}
	binding, err := sessionRunnerGrant(ctx, q, s)
	if err != nil {
		return s, sqlc.Provider{}, err
	}
	if binding != a.Runner {
		return s, sqlc.Provider{}, ErrDenied
	}
	cwd := s.Cwd
	if cwd == "" {
		cwd, err = q.AccountRunnerWorkspace(ctx, workspaceKey(s, binding))
		if err != nil {
			return s, sqlc.Provider{}, ErrDenied
		}
	}
	if cwd != a.Cwd {
		return s, sqlc.Provider{}, ErrDenied
	}
	personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: c.user})
	if err != nil {
		return s, sqlc.Provider{}, err
	}
	if !personal {
		return s, sqlc.Provider{}, ErrDenied
	}
	p, err := a.provider(ctx, q, c.user, request.Ref.BotID)
	return s, p, err
}

func (c *Chat) runCLITurn(ctx context.Context, request engine.CLIRequest, stream engine.CLIStream) (string, string) {
	var grant chatAuthorization
	if c.machines == nil || json.Unmarshal([]byte(request.AccountGrant), &grant) != nil || grant.CLI == nil {
		return "", ErrDenied.Error()
	}
	a := *grant.CLI
	s, provider, err := c.cliDispatchScope(ctx, c.q, request, a)
	if err != nil {
		return "", ErrDenied.Error()
	}
	check := func(ctx context.Context) error {
		_, _, err := c.cliDispatchScope(ctx, c.q, request, a)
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
	client, err := c.machines.PersonalConnectionAt(ctx, c.user, a.Runner.ID, a.Runner.Enrollment)
	if err != nil {
		return "", "The personal Runner for this CLI input is unavailable."
	}
	pin, err := engine.PinAccountCLI(ctx, client, a.Runner.ID, a.Cwd)
	if err != nil {
		return "", "The Runner or project for this CLI input is unavailable."
	}
	pin.Runtime = provider.Args

	history, err := c.bots.CLIHistory(ctx, request.Ref, request.InputID)
	if err != nil {
		return "", "Dex could not read the CLI conversation."
	}

	var hooks engine.CLITurnHooks
	var dispatched atomic.Bool
	hooks.BeforeInput = func(ctx context.Context) error {
		err := c.writeControl(ctx, func(q *sqlc.Queries) error {
			if _, _, err := c.cliDispatchScope(ctx, q, request, a); err != nil {
				return err
			}
			n, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{
				UserID: c.user, Key: key, BotID: s.BotID, SessionID: s.ID,
				SourceRequestID: request.RequestID, Action: "account-cli",
			})
			if err == nil && n == 0 {
				return errors.New("the CLI dispatch already has a receipt")
			}
			return err
		})
		dispatched.Store(err == nil)
		return err
	}
	hooks.SetExternalID = func(ctx context.Context, _ string) error { return check(ctx) }
	// Account CLI supplies context from the private Dex transcript for each
	// prompt, so it has no persisted OAR resume ID to invalidate on failure.
	hooks.ReplaceSession = func(context.Context, string) error { return nil }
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
		hooks.Revoke, err = c.bots.GrantAccountCLIMCP(ctx, c.cliMCP, source, &pin,
			engine.AccountCLITurn{User: c.user, Runner: a.Runner.ID, Authorize: check, Dispatched: dispatched.Load})
		if err != nil {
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
	answer, failure := c.bots.PromptCLI(turn, pin, engine.CLIPrompt{Request: request, History: history}, stream, hooks)
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	err = c.writeControl(write, func(q *sqlc.Queries) error {
		if _, _, err := c.cliDispatchScope(write, q, request, a); err != nil {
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
		return err
	})
	if err != nil {
		return "", engine.CLIUnknownOutcome
	}
	return answer, failure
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
