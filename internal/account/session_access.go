package account

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// SessionRef resolves a transcript in the user's own Harness, even when its Bot
// is no longer available for execution.
func (c *Chat) sessionRef(ctx context.Context, bot string, id int64) (sqlc.Session, engine.Ref, error) {
	s, err := c.readSession(ctx, bot, id)
	if err != nil {
		return s, engine.Ref{}, err
	}
	runtime, err := c.q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: c.user, BotID: bot})
	return s, engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}, err
}

func (c *Chat) SessionItem(ctx context.Context, bot string, id, entry int64, item string) (engine.Item, error) {
	_, ref, err := c.sessionRef(ctx, bot, id)
	if err != nil {
		return engine.Item{}, err
	}
	if ref.ID == 0 {
		return engine.Item{}, engine.ErrItemNotFound
	}
	return c.bots.Detail(ctx, ref, entry, item)
}

func (c *Chat) SessionContext(ctx context.Context, bot string, id int64) (engine.ContextReport, error) {
	s, ref, err := c.sessionRef(ctx, bot, id)
	if err != nil {
		return engine.ContextReport{}, err
	}
	opts := engine.Options{Model: engine.ModelRef{Provider: s.ModelProvider, ModelID: s.ModelID}}
	return c.bots.SessionContext(ctx, ref, opts, nil)
}

// SessionCLIRuntime inspects an existing CLI handle in the user's own Harness.
func (c *Chat) SessionCLIRuntime(ctx context.Context, bot string, id int64) (engine.CLIRuntimeInfo, error) {
	_, ref, cli, err := c.cliHandle(ctx, bot, id)
	if err != nil {
		return engine.CLIRuntimeInfo{}, err
	}
	scope := sqlc.AccountBotAccessParams{UserID: c.user, RuntimeID: ref.BotID}
	access, err := c.q.AccountBotAccess(ctx, scope)
	if err != nil {
		return engine.CLIRuntimeInfo{}, err
	}
	var receipt string
	var inputID int64
	if cli != nil {
		receipt, inputID = cli.receipt, cli.inputID
	}
	info, err := c.bots.InspectAccountDexOAR(ctx, ref, receipt, inputID)
	if err != nil {
		return engine.CLIRuntimeInfo{}, err
	}
	current, err := c.q.AccountBotAccess(ctx, scope)
	if err != nil {
		return engine.CLIRuntimeInfo{}, err
	}
	if current != access {
		return engine.CLIRuntimeInfo{}, ErrDenied
	}
	if cli != nil {
		if err := cli.check(ctx); err != nil {
			return engine.CLIRuntimeInfo{}, err
		}
	}
	return info, nil
}

func (c *Chat) CreateSession(ctx context.Context, bot string) (sqlc.Session, error) {
	var created sqlc.Session
	err := c.writeControl(ctx, func(q *sqlc.Queries) error {
		if _, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot}); err != nil {
			return cliScopeError(err)
		}
		row, err := q.GetBot(ctx, bot)
		if err != nil {
			return err
		}
		// An owner can create an empty Session and then select its model.
		// Creating a Session on a shared Bot still requires a provider grant.
		if row.OwnerID != c.user {
			if _, err := PinTaskDelivery(ctx, q, sqlc.Session{UserID: c.user, BotID: bot}); err != nil {
				return err
			}
		}
		created, _, err = session.CreateEmpty(ctx, q, c.user, bot, time.Now())
		return err
	})
	return created, err
}

// SessionWritable reports whether a personal Web session can accept new input.
func (c *Chat) SessionWritable(ctx context.Context, s sqlc.Session) (bool, error) {
	_, _, err := c.actionInput(ctx, c.q, s)
	if errors.Is(err, ErrDenied) || errors.Is(err, sql.ErrNoRows) || errors.Is(err, session.ErrNoModel) {
		return false, nil
	}
	return err == nil, err
}

func (c *Chat) writeControl(ctx context.Context, write func(*sqlc.Queries) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := c.q.WithTx(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return err
	}
	if err := write(q); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *Chat) sessionInput(ctx context.Context, q *sqlc.Queries, s sqlc.Session) (engine.Ref, engine.Input, error) {
	writable, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: c.user})
	if err != nil {
		return engine.Ref{}, engine.Input{}, err
	}
	if !writable {
		return engine.Ref{}, engine.Input{}, ErrDenied
	}
	return resolveSessionInput(ctx, q, c.user, s)
}

func resolveSessionInput(ctx context.Context, q *sqlc.Queries, user string, s sqlc.Session) (engine.Ref, engine.Input, error) {
	if s.UserID != user || s.AbortPending != 0 {
		return engine.Ref{}, engine.Input{}, ErrDenied
	}
	scope := sqlc.ExecutionWorkspaceParams{UserID: user, BotID: s.BotID}
	runtime, err := q.ExecutionWorkspace(ctx, scope)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrDenied
	}
	if err != nil {
		return engine.Ref{}, engine.Input{}, err
	}
	bot, err := q.GetBot(ctx, s.BotID)
	if err != nil {
		return engine.Ref{}, engine.Input{}, err
	}
	model := engine.ModelRef{Provider: s.ModelProvider, ModelID: s.ModelID}
	thinking := s.ThinkingLevel
	if model == (engine.ModelRef{}) && bot.OwnerID == user {
		model = engine.ModelRef{Provider: bot.ModelProvider, ModelID: bot.ModelID}
		thinking = bot.ThinkingLevel
	}
	if model == (engine.ModelRef{}) && s.ChannelKey != session.MainKey && bot.OwnerID != user {
		main, err := q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{UserID: user, BotID: s.BotID, ChannelKey: session.MainKey})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return engine.Ref{}, engine.Input{}, err
		}
		model = engine.ModelRef{Provider: main.ModelProvider, ModelID: main.ModelID}
		thinking = main.ThinkingLevel
	}
	var cwd, runnerID string
	if _, adminErr := accountAdminEpoch(ctx, q, user); adminErr == nil {
		cwd = s.Cwd
		runnerID = s.RunnerID
		if runnerID == "" && bot.OwnerID == user {
			runnerID = bot.RunnerID
			if cwd == "" {
				cwd = bot.Cwd
			}
		}
	}
	ref := engine.Ref{BotID: runtime, ID: s.ExecutionID.Int64}
	input := engine.Input{Options: engine.Options{Model: model, Instructions: bot.Instructions, ThinkingLevel: thinking, Cwd: cwd, RunnerID: runnerID}, Kind: "message", Origin: "web",
		Source: "dex:" + runtime + "/" + s.ChannelKey, ReportToMain: !s.ParentID.Valid && s.ChannelKey != session.MainKey}
	return ref, input, nil
}

func (c *Chat) actionInput(ctx context.Context, q *sqlc.Queries, s sqlc.Session) (engine.Ref, engine.Input, error) {
	ref, input, err := c.sessionInput(ctx, q, s)
	if err != nil {
		return ref, input, err
	}
	input, err = c.pinSessionInput(ctx, q, s, ref, input)
	if err != nil {
		return ref, input, err
	}
	grant, model, runtime := input.ChatGrant, input.Model, ref.BotID
	input.BeforeAdmission = func(ctx context.Context) error {
		ok, err := c.q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: c.user})
		if err != nil {
			return err
		}
		if !ok {
			return ErrDenied
		}
		return authorizeChatModel(ctx, c.q, c.user, runtime, model, grant)
	}
	return ref, input, nil
}

func (c *Chat) pinSessionInput(ctx context.Context, q *sqlc.Queries, s sqlc.Session, ref engine.Ref, input engine.Input) (engine.Input, error) {
	binding, err := sessionRunnerGrant(ctx, q, s)
	if err != nil {
		return engine.Input{}, err
	}
	if binding.ID == "" {
		binding, err = c.defaultHostRunner(ctx, q, s)
		if err != nil {
			return engine.Input{}, err
		}
	}
	model, runtime := input.Model, ref.BotID
	input.ChatGrant, err = pinChatAuthorization(ctx, q, c.user, s.BotID, runtime, model, binding)
	if errors.Is(err, ErrDenied) {
		err = c.pinCLI(ctx, q, s, ref, &input)
	}
	if errors.Is(err, ErrDenied) {
		if fallback, fbErr := q.ChatBackupModel(ctx, sqlc.ChatBackupModelParams{UserID: c.user, BotID: s.BotID}); fbErr == nil && fallback.FallbackModelID != "" {
			backup := engine.ModelRef{Provider: fallback.FallbackProvider, ModelID: fallback.FallbackModelID}
			if backup != model {
				if grant, gErr := pinChatAuthorization(ctx, q, c.user, s.BotID, runtime, backup, binding); gErr == nil {
					input.Model, input.ChatGrant, err = backup, grant, nil
				}
			}
		}
	}
	if errors.Is(err, ErrDenied) && input.Model == (engine.ModelRef{}) {
		return input, session.ErrNoModel
	}
	return input, err
}

func (c *Chat) MarkSessionSeen(ctx context.Context, bot string, id int64) error {
	return c.writeControl(ctx, func(q *sqlc.Queries) error {
		s, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{SessionID: id, UserID: c.user, BotID: bot})
		if err != nil {
			return err
		}
		if _, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: bot}); errors.Is(err, sql.ErrNoRows) {
			return ErrDenied
		} else if err != nil {
			return err
		}
		if row, err := q.GetBot(ctx, bot); err != nil {
			return err
		} else if row.OwnerID != c.user {
			if err := CheckSession(ctx, q, s); err != nil {
				return err
			}
		}
		_, err = q.MarkSessionSeen(ctx, sqlc.MarkSessionSeenParams{ID: id, BotID: bot, SeenAt: time.Now().UnixMilli()})
		return err
	})
}
