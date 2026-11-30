package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

// ErrAcpLocked rejects changes that can break the CLI session binding.
var ErrAcpLocked = errors.New("this session is locked to its ACP provider; start a new session to change the binding")

// ErrAcpRunner rejects ACP input on a non-local Runner.
var ErrAcpRunner = errors.New("local ACP providers require the local Runner")

const acpNotRun = "Local ACP did not run this input."

var errAcpNotRun = errors.New("ACP turn not claimed")

func lockedProvider(ctx context.Context, q *sqlc.Queries, id int64) (string, error) {
	binding, err := q.GetAcpBinding(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return binding.ProviderID, err
}

func requireAcpUnlocked(ctx context.Context, q *sqlc.Queries, id int64) error {
	provider, err := lockedProvider(ctx, q, id)
	if err == nil && provider != "" {
		return ErrAcpLocked
	}
	return err
}

func (s *Service) admissionOptions(ctx context.Context, q *sqlc.Queries, bot sqlc.Bot, conv sqlc.Session) (engine.Options, error) {
	options := sessionOptions(bot, conv)
	provider, err := lockedProvider(ctx, q, conv.ID)
	if err != nil {
		return options, err
	}
	if provider != "" && provider != options.Model.Provider {
		return options, ErrAcpLocked
	}
	options.ACP = provider != "" || s.engine.Catalog.IsACP(options.Model.Provider)
	if options.ACP && effectiveRunner(bot, conv.RunnerID) != runner.LocalID {
		return options, ErrAcpRunner
	}
	return options, nil
}

type acpTurn struct {
	sessionID int64
	pin       engine.AcpBinding
	content   string
	receipt   *sqlc.AcpAttempt
}

// RunAcpTurn claims an admitted input before the CLI can see it. A claim without
// a result means Dex cannot tell whether a prompt ran, so it must never replay it.
func (s *Service) RunAcpTurn(ctx context.Context, ref engine.Ref, id string, stream engine.AcpStream) (answer, failure string) {
	turn, err := s.claimAcpTurn(ctx, ref, id)
	if err != nil {
		if errors.Is(err, ErrAcpLocked) || errors.Is(err, ErrAcpRunner) {
			return "", err.Error()
		}
		if !errors.Is(err, errAcpNotRun) && ctx.Err() == nil {
			receiptTrace(turn.sessionID, id).WarnContext(ctx, "claim ACP turn", "err", err)
		}
		return "", acpNotRun
	}
	if r := turn.receipt; r != nil {
		if r.Answer.Valid {
			return r.Answer.String, ""
		}
		return "", cmp.Or(r.Failure.String, engine.AcpUnknownOutcome)
	}
	s.signal(turn.sessionID)
	answer, failure = s.engine.PromptAcp(ctx, turn.pin, turn.content, stream,
		func(ctx context.Context, prior, next int) error {
			return acpWrite(s.q.SetAcpProcessGroup(ctx, sqlc.SetAcpProcessGroupParams{
				SessionID: turn.sessionID, PriorGroup: int64(prior), NextGroup: int64(next),
			}))
		},
		func(ctx context.Context) error {
			return acpWrite(s.q.ClaimAcpCreation(ctx, turn.sessionID))
		},
		func(ctx context.Context, externalID string) error {
			return acpWrite(s.q.ConfirmAcpCreation(ctx, sqlc.ConfirmAcpCreationParams{
				SessionID: turn.sessionID, ExternalID: sql.NullString{String: externalID, Valid: true},
			}))
		},
	)
	if failure == "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	} else if ctx.Err() != nil {
		return "", engine.AcpUnknownOutcome
	}
	if err := acpWrite(s.q.FinishAcpAttempt(ctx, sqlc.FinishAcpAttemptParams{
		SubmissionID: id,
		Answer:       sql.NullString{String: answer, Valid: failure == ""},
		Failure:      sql.NullString{String: failure, Valid: failure != ""},
	})); err != nil {
		receiptTrace(turn.sessionID, id).WarnContext(ctx, "save ACP outcome", "err", err)
		return "", engine.AcpUnknownOutcome
	}
	return answer, failure
}

func (s *Service) claimAcpTurn(ctx context.Context, ref engine.Ref, id string) (acpTurn, error) {
	lookup := sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}}
	before, err := s.q.GetSessionByExecution(ctx, lookup)
	if err != nil {
		return acpTurn{}, err
	}
	turn := acpTurn{sessionID: before.ID}
	// Resolve the directory and host outside the control writer. Recheck the
	// session path in the claim transaction before saving the result.
	var pin engine.AcpBinding
	var pinErr error
	if _, err := s.q.GetAcpBinding(ctx, before.ID); errors.Is(err, sql.ErrNoRows) {
		if before.Cwd == "" {
			pin, pinErr = s.engine.PinAcpWorkspace(ctx, before.BotID)
		} else {
			pin, pinErr = s.engine.PinAcp(ctx, before.Cwd)
		}
	} else if err != nil {
		return turn, err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return turn, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err := q.GetSessionByExecution(ctx, lookup)
	if err != nil {
		return turn, err
	}
	bot, err := q.GetBot(ctx, conv.BotID)
	if err != nil {
		return turn, err
	}
	p, err := q.GetSubmission(ctx, id)
	if err != nil {
		return turn, err
	}
	if p.SessionID != conv.ID || p.Status != "pending" || p.StopRequested != 0 {
		return turn, errAcpNotRun
	}
	if receipt, err := q.GetAcpAttempt(ctx, id); err == nil {
		turn.receipt = &receipt
		return turn, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if err := db.RequireActive(ctx, q, bot.ID); err != nil {
		return turn, err
	}
	opts := sessionOptions(bot, conv)
	model := opts.Model
	provider, ok := s.engine.Catalog.ACPProvider(model.Provider)
	if !ok {
		return turn, errAcpNotRun
	}
	if effectiveRunner(bot, conv.RunnerID) != runner.LocalID {
		return turn, ErrAcpRunner
	}
	binding, err := q.GetAcpBinding(ctx, conv.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if pinErr != nil || conv.Cwd != before.Cwd || conv.ID != before.ID || pin.HostKey == "" {
			return turn, cmp.Or(pinErr, errAcpNotRun)
		}
		if err := q.CreateAcpBinding(ctx, sqlc.CreateAcpBindingParams{SessionID: conv.ID, ProviderID: model.Provider, HostKey: pin.HostKey}); err != nil {
			return turn, err
		}
		if err := q.PinAcpSession(ctx, sqlc.PinAcpSessionParams{
			SessionID: conv.ID, ProviderID: model.Provider, ModelID: model.ModelID, RunnerID: runner.LocalID, Cwd: pin.Cwd,
		}); err != nil {
			return turn, err
		}
	case err != nil:
		return turn, err
	default:
		if binding.ProviderID != model.Provider {
			return turn, ErrAcpLocked
		}
		pin = engine.AcpBinding{HostKey: binding.HostKey, Cwd: conv.Cwd, ExternalID: binding.ExternalID.String,
			CreationStarted: binding.CreationStarted != 0, ProcessGroup: int(binding.ProcessGroup)}
	}
	if err := q.ClaimAcpAttempt(ctx, id); err != nil {
		return turn, err
	}
	pin.ProviderID, pin.Command = model.Provider, provider.Command
	pin.ModelID, pin.ThinkingLevel, pin.Mode = model.ModelID, opts.ThinkingLevel, conv.AcpMode
	turn.pin, turn.content = pin, p.Content
	if err := tx.Commit(); err != nil {
		return turn, err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return turn, nil
}

func acpWrite(rows int64, err error) error {
	if err == nil && rows != 1 {
		return errors.New("ACP receipt did not update exactly one row")
	}
	return err
}

func (s *Service) acpTurnFailure(ctx context.Context, id string) (string, error) {
	receipt, err := s.q.GetAcpAttempt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return acpNotRun, nil
	}
	if err != nil {
		return "", err
	}
	if receipt.Answer.Valid {
		return "Dex could not project the confirmed ACP answer.", nil
	}
	return cmp.Or(receipt.Failure.String, engine.AcpUnknownOutcome), nil
}
