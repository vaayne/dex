package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

// ErrAcpLocked rejects changes that can break the CLI session binding.
var ErrAcpLocked = errors.New("this session is locked to its ACP provider; start a new session to change the binding")

// ErrAcpRunner rejects ACP input on a Runner other than the provider's Runner.
var ErrAcpRunner = errors.New("local ACP providers require the local Runner")

type acpRunnerMismatchError string

func (e acpRunnerMismatchError) Error() string { return string(e) }
func (e acpRunnerMismatchError) Unwrap() error { return ErrAcpRunner }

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
	p, err := q.GetProvider(ctx, options.Model.Provider)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return options, err
	}
	options.ACP = provider != "" || p.Api == "acp"
	if options.ACP {
		return options, checkAcpRunner(ctx, q, effectiveRunner(bot, conv.RunnerID), cmp.Or(p.RunnerID, runner.LocalID))
	}
	return options, nil
}

func checkAcpRunner(ctx context.Context, q *sqlc.Queries, selected, required string) error {
	if selected == required {
		return nil
	}
	if required == runner.LocalID {
		return ErrAcpRunner
	}
	r, err := q.GetRunner(ctx, required)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return acpRunnerMismatchError(fmt.Sprintf("ACP provider requires the Runner %s", cmp.Or(r.Name, required)))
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
	// Pin outside the control writer. The claim checks the Runner and path again.
	var pin engine.AcpBinding
	var pinErr error
	var pinProvider, pinRunner string
	if _, err := s.q.GetAcpBinding(ctx, before.ID); errors.Is(err, sql.ErrNoRows) {
		bot, err := s.q.GetBot(ctx, before.BotID)
		if err != nil {
			return turn, err
		}
		pinProvider = sessionOptions(bot, before).Model.Provider
		provider, err := s.q.GetProvider(ctx, pinProvider)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return turn, err
		}
		pinRunner = effectiveRunner(bot, before.RunnerID)
		if provider.Api == "acp" && pinRunner == cmp.Or(provider.RunnerID, runner.LocalID) {
			pin, pinErr = s.engine.PinAcpTurn(ctx, pinRunner, before.BotID, before.Cwd)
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
	provider, err := q.GetProvider(ctx, model.Provider)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if provider.Api != "acp" {
		return turn, errAcpNotRun
	}
	reject := func(reason string) error {
		failure := sql.NullString{String: reason, Valid: true}
		if err := q.ClaimAcpAttempt(ctx, sqlc.ClaimAcpAttemptParams{SubmissionID: id, Failure: failure}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		turn.receipt = &sqlc.AcpAttempt{Failure: failure}
		return nil
	}
	selected := effectiveRunner(bot, conv.RunnerID)
	if err := checkAcpRunner(ctx, q, selected, cmp.Or(provider.RunnerID, runner.LocalID)); err != nil {
		if errors.Is(err, ErrAcpRunner) {
			err = reject(err.Error())
		}
		return turn, err
	}
	binding, err := q.GetAcpBinding(ctx, conv.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if conv.Cwd != before.Cwd || conv.ID != before.ID || model.Provider != pinProvider || selected != pinRunner {
			return turn, errAcpNotRun
		}
		if pinErr != nil && selected != runner.LocalID {
			err := reject(pinErr.Error())
			return turn, err
		}
		if pinErr != nil || pin.HostKey == "" {
			return turn, cmp.Or(pinErr, errAcpNotRun)
		}
		if err := q.CreateAcpBinding(ctx, sqlc.CreateAcpBindingParams{SessionID: conv.ID, ProviderID: model.Provider, HostKey: pin.HostKey}); err != nil {
			return turn, err
		}
		if err := q.PinAcpSession(ctx, sqlc.PinAcpSessionParams{
			SessionID: conv.ID, ProviderID: model.Provider, ModelID: model.ModelID, RunnerID: selected, Cwd: pin.Cwd,
		}); err != nil {
			return turn, err
		}
	case err != nil:
		return turn, err
	default:
		if binding.ProviderID != model.Provider {
			err := reject(ErrAcpLocked.Error())
			return turn, err
		}
		pin = engine.AcpBinding{HostKey: binding.HostKey, Cwd: conv.Cwd, ExternalID: binding.ExternalID.String,
			CreationStarted: binding.CreationStarted != 0, ProcessGroup: int(binding.ProcessGroup)}
	}
	if err := q.ClaimAcpAttempt(ctx, sqlc.ClaimAcpAttemptParams{SubmissionID: id}); err != nil {
		return turn, err
	}
	pin.Command, pin.RunnerID = provider.Command, selected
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
