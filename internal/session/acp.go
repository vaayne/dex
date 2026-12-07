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

// ErrAcpRunner rejects ACP input on a Runner other than the provider's Runner.
var ErrAcpRunner = errors.New("ACP requires the CLI provider's Runner")

type acpRunnerMismatchError string

func (e acpRunnerMismatchError) Error() string { return string(e) }
func (e acpRunnerMismatchError) Unwrap() error { return ErrAcpRunner }

// ErrAcpAction rejects actions that cannot start an ACP turn without a new message.
var ErrAcpAction = errors.New("switch to an API model to continue or compact this session")

const acpNotRun = "Local ACP did not run this input."

var errAcpNotRun = errors.New("ACP turn not claimed")

func (s *Service) admissionOptions(ctx context.Context, q *sqlc.Queries, bot sqlc.Bot, conv sqlc.Session) (engine.Options, error) {
	options := sessionOptions(bot, conv)
	p, err := q.GetProvider(ctx, options.Model.Provider)
	options.ACP = p.Api == "acp"
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return options, err
}

func checkConfiguredAcpRunner(ctx context.Context, q *sqlc.Queries, options engine.Options) error {
	if !options.ACP {
		return nil
	}
	p, err := q.GetProvider(ctx, options.Model.Provider)
	if err != nil {
		return err
	}
	return checkAcpRunner(ctx, q, p, options.RunnerID)
}

func checkAcpRunner(ctx context.Context, q *sqlc.Queries, p sqlc.Provider, selected string) error {
	required := cmp.Or(p.RunnerID, runner.LocalID)
	if selected == required {
		return nil
	}
	want, err := runnerName(ctx, q, required)
	if err != nil {
		return err
	}
	have, err := runnerName(ctx, q, selected)
	if err != nil {
		return err
	}
	return acpRunnerMismatchError(fmt.Sprintf("CLI provider %s requires Runner %s. Selected Runner: %s.", p.Name, want, have))
}

func explicitAcpProvider(ctx context.Context, q *sqlc.Queries, provider, model string) (sqlc.Provider, error) {
	if model == "" {
		return sqlc.Provider{}, nil
	}
	p, err := q.GetProvider(ctx, provider)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && p.Api != "acp") {
		return sqlc.Provider{}, nil
	}
	return p, err
}

type acpTurn struct {
	session sqlc.Session
	pin     engine.AcpBinding
	content string
	origin  string
	receipt *sqlc.AcpAttempt
}

// ConfigureAcpMCP enables tool grants for the server host before it starts processing inputs.
func (s *Service) ConfigureAcpMCP(mcp *engine.AcpMCP) { s.acpMCP = mcp }

// RunAcpTurn claims an admitted input before the CLI can see it. A claim without
// a result means Dex cannot tell whether a prompt ran, so it must never replay it.
func (s *Service) RunAcpTurn(ctx context.Context, request engine.AcpRequest, stream engine.AcpStream) (answer, failure string) {
	turn, err := s.claimAcpTurn(ctx, request)
	id := request.RequestID
	if err != nil {
		if !errors.Is(err, errAcpNotRun) && ctx.Err() == nil {
			receiptTrace(turn.session.ID, id).WarnContext(ctx, "claim ACP turn", "err", err)
		}
		return "", acpNotRun
	}
	if r := turn.receipt; r != nil {
		if r.Answer.Valid {
			return r.Answer.String, ""
		}
		return "", cmp.Or(r.Failure.String, engine.AcpUnknownOutcome)
	}
	sessionID := turn.session.ID
	s.signal(sessionID)
	if s.acpMCP != nil && turn.pin.RunnerID == runner.LocalID {
		// Use the native tool selection for this Session kind, not the ACP-only extension.
		input, err := s.inputForSession(ctx, turn.session, engine.Options{})
		if err == nil {
			input.Origin = turn.origin
			input.Cwd = request.Target.Cwd
			var revoke func()
			turn.pin.MCPServers, revoke = s.engine.GrantAcpMCP(ctx, s.acpMCP, input, engine.TaskContext{
				BotID: request.Ref.BotID, ConversationID: request.Ref.ID,
				SourceRequestID: id, RunInputIDs: []string{id},
			}, turn.pin)
			defer revoke()
		} else if ctx.Err() == nil {
			receiptTrace(sessionID, id).WarnContext(ctx, "check ACP tool scope", "err", err)
		}
	}
	answer, failure = s.engine.PromptAcp(ctx, turn.pin, turn.content, stream,
		func(ctx context.Context, prior, next int) error {
			return acpWrite(s.q.SetAcpProcessGroup(ctx, sqlc.SetAcpProcessGroupParams{
				SessionID: sessionID, PriorGroup: int64(prior), NextGroup: int64(next),
			}))
		},
		func(ctx context.Context) error {
			return acpWrite(s.q.ClaimAcpCreation(ctx, sessionID))
		},
		func(ctx context.Context, externalID string) error {
			return acpWrite(s.q.ConfirmAcpCreation(ctx, sqlc.ConfirmAcpCreationParams{
				SessionID: sessionID, ExternalID: sql.NullString{String: externalID, Valid: true},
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
	if err := s.finishAcpTurn(ctx, request, sessionID, answer, failure); err != nil {
		receiptTrace(sessionID, id).WarnContext(ctx, "save ACP outcome", "err", err)
		return "", engine.AcpUnknownOutcome
	}
	return answer, failure
}

func (s *Service) finishAcpTurn(ctx context.Context, request engine.AcpRequest, sessionID int64, answer, failure string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := acpWrite(q.FinishAcpAttempt(ctx, sqlc.FinishAcpAttemptParams{
		SubmissionID: request.RequestID,
		Answer:       sql.NullString{String: answer, Valid: failure == ""},
		Failure:      sql.NullString{String: failure, Valid: failure != ""},
	})); err != nil {
		return err
	}
	if failure == "" {
		if err := acpWrite(q.ConfirmAcpCursor(ctx, sqlc.ConfirmAcpCursorParams{SessionID: sessionID, SeenTask: request.TaskID})); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) claimAcpTurn(ctx context.Context, request engine.AcpRequest) (acpTurn, error) {
	ref, id := request.Ref, request.RequestID
	conv, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if err != nil {
		return acpTurn{}, err
	}
	turn := acpTurn{session: conv}
	p, err := s.q.GetSubmission(ctx, id)
	if err != nil {
		return turn, err
	}
	if p.SessionID != conv.ID {
		return turn, errAcpNotRun
	}
	turn.origin = p.Origin
	// Read the receipt before any host or history work, including after a restart.
	if receipt, err := s.q.GetAcpAttempt(ctx, id); err == nil {
		turn.receipt = &receipt
		return turn, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if request.Target == nil || p.Status != "pending" || p.StopRequested != 0 {
		return turn, errAcpNotRun
	}
	target := *request.Target
	provider, err := s.q.GetProvider(ctx, target.Model.Provider)
	if err != nil || provider.Api != "acp" {
		return turn, cmp.Or(err, errAcpNotRun)
	}
	var failure string
	var pin engine.AcpBinding
	var replace bool
	if err := checkAcpRunner(ctx, s.q, provider, target.RunnerID); err != nil {
		if !errors.Is(err, ErrAcpRunner) {
			return turn, err
		}
		failure = err.Error()
	} else {
		binding, err := s.q.GetAcpBinding(ctx, conv.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return turn, err
		}
		// Slow host and context reads stay outside the control writer. Only the
		// active native task may claim this input, and it is the only binding writer.
		pin, err = s.engine.PinAcpTurn(ctx, target.RunnerID, ref.BotID, target.Cwd)
		if err != nil {
			switch {
			case binding.ProcessGroup != 0 && !s.engine.AcpProcessGone(ctx, binding.RunnerID, binding.HostKey, int(binding.ProcessGroup)):
				failure = engine.AcpPreviousProcess
			case target.RunnerID == runner.LocalID:
				failure = "The local ACP host or project directory is unavailable."
			default:
				failure = err.Error()
			}
		} else {
			history, err := s.engine.AcpHistory(ctx, ref, request.InputID)
			if err != nil {
				return turn, err
			}
			replace = !matchesAcpBinding(binding, target, pin) || !history.Continuous(binding.SeenTask)
			switch {
			case replace && binding.ProcessGroup != 0 && !s.engine.AcpProcessGone(ctx, binding.RunnerID, binding.HostKey, int(binding.ProcessGroup)):
				failure = engine.AcpPreviousProcess
			case replace || binding.NeedsContext != 0:
				turn.content = history.Prompt(request)
			default:
				turn.content = request.Text
			}
			if !replace {
				pin.ExternalID, pin.ProcessGroup = binding.ExternalID.String, int(binding.ProcessGroup)
				pin.CreationStarted = binding.CreationStarted != 0
			}
		}
	}
	pin.Command, pin.Args, pin.AutoApprove = provider.Command, provider.Args, provider.AutoApprove != 0
	pin.RunnerID = target.RunnerID
	pin.ModelID, pin.ThinkingLevel, pin.Mode = target.Model.ModelID, target.ThinkingLevel, target.Mode
	pin.Instructions = target.Instructions
	turn.pin = pin

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return turn, err
	}
	defer func() { _ = tx.Rollback() }()
	if receipt, err := q.GetAcpAttempt(ctx, id); err == nil {
		turn.receipt = &receipt
		return turn, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if err := s.checkAdmissionIn(ctx, q, id); err != nil {
		return turn, err
	}
	if err := db.RequireActive(ctx, q, ref.BotID); err != nil {
		return turn, err
	}
	if failure == "" {
		if replace {
			if err := q.DeleteAcpBinding(ctx, conv.ID); err != nil {
				return turn, err
			}
			if err := q.CreateAcpBinding(ctx, sqlc.CreateAcpBindingParams{SessionID: conv.ID, ProviderID: target.Model.Provider, RunnerID: target.RunnerID, HostKey: pin.HostKey, Cwd: pin.Cwd}); err != nil {
				return turn, err
			}
		}
		// A crash or Stop after this commit cannot leave a reusable cursor.
		if err := acpWrite(q.InvalidateAcpCursor(ctx, conv.ID)); err != nil {
			return turn, err
		}
	}
	attempt := sqlc.ClaimAcpAttemptParams{SubmissionID: id, Failure: sql.NullString{String: failure, Valid: failure != ""}}
	if err := q.ClaimAcpAttempt(ctx, attempt); err != nil {
		return turn, err
	}
	if err := tx.Commit(); err != nil {
		return turn, err
	}
	if failure != "" {
		turn.receipt = &sqlc.AcpAttempt{Failure: attempt.Failure}
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return turn, nil
}

// AcpHandoffHint predicts a handoff from saved settings and native history.
// Claim checks the actual host and canonical directory before reusing a binding.
func (s *Service) AcpHandoffHint(ctx context.Context, c Session, botID string) bool {
	if !c.Writable || c.ExecutionID == 0 {
		return false
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return false
	}
	providerID := bot.ModelProvider
	if c.Settings.ModelID != "" {
		providerID = c.Settings.Provider
	}
	provider, err := s.q.GetProvider(ctx, providerID)
	if err != nil || provider.Api != "acp" {
		return false
	}
	binding, err := s.q.GetAcpBinding(ctx, c.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false
	}
	history, err := s.engine.AcpHistory(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}, 0)
	if err != nil {
		return false
	}
	changedTarget := binding.ProviderID != provider.ID || binding.RunnerID != effectiveRunner(bot, c.RunnerID) || c.Cwd != history.LastProject()
	return (changedTarget || !c.Busy && !history.Continuous(binding.SeenTask)) && history.HasContext()
}

func matchesAcpBinding(binding sqlc.AcpBinding, target engine.AcpTarget, pin engine.AcpBinding) bool {
	return binding.ProviderID == target.Model.Provider && binding.RunnerID == target.RunnerID &&
		binding.HostKey == pin.HostKey && binding.Cwd == pin.Cwd && binding.ExternalID.Valid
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
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if receipt.Answer.Valid {
		return "Dex could not project the confirmed ACP answer.", nil
	}
	return cmp.Or(receipt.Failure.String, engine.AcpUnknownOutcome), nil
}
