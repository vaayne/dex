package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

// ErrAcpAction rejects actions that cannot start an ACP turn without a new message.
var ErrAcpAction = errors.New("switch to an API model to continue or compact this session")

const acpNotRun = "Local ACP did not run this input."

var errAcpNotRun = errors.New("ACP turn not claimed")

var errAcpToolRunner = errors.New("this tool requires the CLI and Session to use the same Runner")

func checkAcpToolRunner(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, cliRunner string) error {
	bot, err := q.GetBot(ctx, conv.BotID)
	if err != nil {
		return err
	}
	if effectiveRunner(bot, conv.RunnerID) != cliRunner {
		return errAcpToolRunner
	}
	return nil
}

func (s *Service) admissionOptions(ctx context.Context, q *sqlc.Queries, bot sqlc.Bot, conv sqlc.Session) (engine.Options, error) {
	options := sessionOptions(bot, conv)
	p, err := q.GetProvider(ctx, options.Model.Provider)
	options.ACP = p.Api == "acp"
	if options.ACP {
		selected := cmp.Or(p.RunnerID, runner.LocalID)
		if selected != options.RunnerID {
			options.Cwd = ""
		}
		options.RunnerID = selected
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return options, err
}

type acpTurn struct {
	session sqlc.Session
	pin     engine.AcpBinding
	prompt  engine.AcpPrompt
	origin  string
	claimed bool
	receipt *sqlc.AcpAttempt
}

type acpReport struct {
	providerID string
	engine.AcpMetadata
}

// ConfigureAcpMCP enables tool grants for the server host before it starts processing inputs.
func (s *Service) ConfigureAcpMCP(mcp *engine.AcpMCP) { s.acpMCP = mcp }

// waitAcpTurn reserves the execution until this turn has cleaned up. Native
// Stop can release the next input before the CLI exits.
func (s *Service) waitAcpTurn(ctx context.Context, ref engine.Ref) (func(), error) {
	done := make(chan struct{})
	for ctx.Err() == nil {
		prior, loaded := s.acpTurns.LoadOrStore(ref, done)
		if !loaded {
			return func() {
				s.acpTurns.Delete(ref)
				close(done)
			}, nil
		}
		select {
		case <-ctx.Done():
		case <-prior.(chan struct{}): //nolint:forcetypeassert // This map stores cleanup channels only.
		}
	}
	return nil, ctx.Err()
}

// RunAcpTurn claims an admitted input before the CLI can see it. A claim without
// a result means Dex cannot tell whether a prompt ran, so it must never replay it.
func (s *Service) RunAcpTurn(ctx context.Context, request engine.AcpRequest, stream engine.AcpStream) (answer, failure string) {
	id := request.RequestID
	release, err := s.waitAcpTurn(ctx, request.Ref)
	if err != nil {
		logAcpTurn(ctx, receiptTrace(0, id), "skipped", "skipped", engine.AcpTurnTrace{})
		return "", acpNotRun
	}
	defer release()
	turn, err := s.claimAcpTurn(ctx, request)
	logger := receiptTrace(turn.session.ID, id)
	claim, receipt := "skipped", "skipped"
	var trace engine.AcpTurnTrace
	defer func() { logAcpTurn(ctx, logger, claim, receipt, trace) }()
	if err != nil {
		if !errors.Is(err, errAcpNotRun) {
			claim = "failed"
			if ctx.Err() == nil {
				logger.WarnContext(ctx, "claim ACP turn", "reason", admissionRetryReason(err))
			}
		}
		return "", acpNotRun
	}
	if turn.claimed {
		claim = "claimed"
	} else {
		claim = "reused"
	}
	if r := turn.receipt; r != nil {
		switch {
		case turn.claimed:
			receipt = "written"
		case r.Answer.Valid || r.Failure.Valid:
			receipt = "reused"
		default:
			receipt = "claim_only"
		}
		if r.Answer.Valid {
			return r.Answer.String, ""
		}
		return "", cmp.Or(r.Failure.String, engine.AcpUnknownOutcome)
	}
	sessionID := turn.session.ID
	s.signal(sessionID)
	hooks := engine.AcpTurnHooks{Revoke: func() {}}
	if s.acpMCP != nil {
		// Use the native tool selection for this Session kind, not the ACP-only extension.
		input, err := s.inputForSession(ctx, turn.session, engine.Options{})
		if err == nil {
			input.Origin = turn.origin
			input.Cwd = request.Target.Cwd
			turn.pin.MCPServers, hooks.Revoke = s.engine.GrantAcpMCP(ctx, s.acpMCP, input, engine.TaskContext{
				BotID: request.Ref.BotID, ConversationID: request.Ref.ID,
				SourceRequestID: id, RunInputIDs: []string{id},
			}, turn.pin)
			defer hooks.Revoke()
		} else if ctx.Err() == nil {
			logger.WarnContext(ctx, "check ACP tool scope", "reason", admissionRetryReason(err))
		}
	}
	hooks.SetGroup = func(ctx context.Context, prior, next int) error {
		return acpWrite(s.q.SetAcpProcessGroup(ctx, sqlc.SetAcpProcessGroupParams{
			SessionID: sessionID, PriorGroup: int64(prior), NextGroup: int64(next),
		}))
	}
	hooks.ClaimCreation = func(ctx context.Context) error {
		return acpWrite(s.q.ClaimAcpCreation(ctx, sessionID))
	}
	hooks.ConfirmCreation = func(ctx context.Context, externalID string) error {
		return acpWrite(s.q.ConfirmAcpCreation(ctx, sqlc.ConfirmAcpCreationParams{
			SessionID: sessionID, ExternalID: sql.NullString{String: externalID, Valid: true},
		}))
	}
	hooks.SetInput = func(ctx context.Context, input int64) error {
		return acpWrite(s.q.SetAcpSeenInput(ctx, sqlc.SetAcpSeenInputParams{SessionID: sessionID, SeenInput: input}))
	}
	report := &s.sessionGate(sessionID).acpReport
	providerID := request.Target.Model.Provider
	hooks.ReplaceSession = func(ctx context.Context, externalID string) error {
		if err := acpWrite(s.q.ReplaceAcpSession(ctx, sqlc.ReplaceAcpSessionParams{
			SessionID: sessionID, ExternalID: sql.NullString{String: externalID, Valid: true},
		})); err != nil {
			return err
		}
		report.Store(nil)
		return nil
	}
	hooks.Commands = func() []engine.ACPCommand {
		if prior := report.Load(); prior != nil && prior.Commands != nil {
			return prior.Commands
		}
		return s.engine.Catalog.ACPCommands(providerID)
	}
	hooks.OnMetadata = func(update engine.AcpMetadata) {
		next := acpReport{providerID: providerID}
		if prior := report.Load(); prior != nil {
			next.AcpMetadata = prior.AcpMetadata
		}
		if update.Usage != nil {
			usage := *update.Usage
			if usage.Cost == nil && next.Usage != nil {
				usage.Cost = next.Usage.Cost
			}
			next.Usage = &usage
		}
		if update.Commands != nil {
			next.Commands = update.Commands
		}
		report.Store(&next)
	}
	hooks.OnPromptWritten = func(ctx context.Context, protocol int) {
		logger.InfoContext(ctx, "ACP prompt written", "protocol", protocol)
	}
	result := s.engine.PromptAcp(ctx, turn.pin, turn.prompt, stream, hooks)
	answer, failure, trace = result.Answer, result.Failure, result.Trace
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
		receipt = "failed"
		logger.WarnContext(ctx, "save ACP outcome", "reason", admissionRetryReason(err))
		return "", engine.AcpUnknownOutcome
	}
	receipt = "written"
	return answer, failure
}

func logAcpTurn(ctx context.Context, logger *slog.Logger, claim, receipt string, trace engine.AcpTurnTrace) {
	attrs := []slog.Attr{
		slog.String("claim", claim), slog.String("receipt", receipt),
		slog.Bool("start_confirmed", trace.StartConfirmed), slog.Int("protocol", trace.Protocol),
		slog.Bool("write_attempted", trace.WriteAttempted), slog.Bool("write_completed", trace.WriteCompleted),
		slog.Bool("exit_confirmed", trace.ExitConfirmed),
	}
	if trace.Protocol == 2 {
		attrs = append(attrs, slog.Bool("v2_accepted", trace.V2Accepted))
	}
	if trace.Outcome != "" {
		attrs = append(attrs, slog.String("outcome", string(trace.Outcome)))
	}
	if trace.Terminal != "" {
		attrs = append(attrs, slog.String("terminal", trace.Terminal))
	}
	if trace.StopReason != "" {
		attrs = append(attrs, slog.String("stop_reason", trace.StopReason))
	}
	if trace.Transport != "" {
		attrs = append(attrs, slog.String("transport", trace.Transport))
	}
	if trace.IdleTimeout != 0 {
		attrs = append(attrs, slog.String("timeout_source", "dex_stdout_idle"), slog.Duration("idle_limit", trace.IdleTimeout))
	}
	if !trace.LastProgressAt.IsZero() {
		attrs = append(attrs, slog.String("last_progress", trace.LastProgress), slog.Time("last_progress_at", trace.LastProgressAt))
	}
	if !trace.LastLineAt.IsZero() {
		attrs = append(attrs, slog.Time("last_stdout_line_at", trace.LastLineAt))
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "ACP turn", attrs...)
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
	// The owner can delete a provider and add its ID again on another Runner while input waits.
	if cmp.Or(provider.RunnerID, runner.LocalID) != target.RunnerID {
		return turn, errAcpNotRun
	}
	var failure string
	var replace bool
	binding, err := s.q.GetAcpBinding(ctx, conv.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	// Slow host and context reads stay outside the control writer. Only the
	// active native task may claim this input, and it is the only binding writer.
	pin, err := s.engine.PinAcpTurn(ctx, target.RunnerID, ref.BotID, target.Cwd)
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
		missed, resumable := history.Since(binding.SeenInput)
		replace = !matchesAcpBinding(binding, target, pin) || !resumable
		turn.prompt = engine.AcpPrompt{InputID: request.InputID, InputText: request.Text, Handoff: func() string { return history.Prompt(request) }}
		if replace {
			if binding.ProcessGroup != 0 && !s.engine.AcpProcessGone(ctx, binding.RunnerID, binding.HostKey, int(binding.ProcessGroup)) {
				failure = engine.AcpPreviousProcess
			}
		} else {
			turn.prompt.SeenInput, turn.prompt.Text = binding.SeenInput, missed.Prompt(request)
			pin.ExternalID, pin.ProcessGroup = binding.ExternalID.String, int(binding.ProcessGroup)
			pin.CreationStarted = binding.CreationStarted != 0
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
	if failure == "" && replace {
		if err := q.DeleteAcpBinding(ctx, conv.ID); err != nil {
			return turn, err
		}
		if err := q.CreateAcpBinding(ctx, sqlc.CreateAcpBindingParams{SessionID: conv.ID, ProviderID: target.Model.Provider, RunnerID: target.RunnerID, HostKey: pin.HostKey, Cwd: pin.Cwd}); err != nil {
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
	turn.claimed = true
	if failure != "" {
		turn.receipt = &sqlc.AcpAttempt{Failure: attempt.Failure}
	} else if replace {
		s.sessionGate(conv.ID).acpReport.Store(nil)
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return turn, nil
}

// AcpDetails returns reports for the effective provider and predicts a handoff.
// Claim checks the actual host and canonical directory before reusing a binding.
func (s *Service) AcpDetails(ctx context.Context, c Session, botID string) (report engine.AcpMetadata, handoff bool) {
	if c.ExecutionID == 0 {
		return report, false
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return report, false
	}
	conv, err := s.q.GetSession(ctx, c.ID)
	if err != nil {
		return report, false
	}
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil || !options.ACP {
		return report, false
	}
	if saved := s.sessionGate(c.ID).acpReport.Load(); saved != nil && saved.providerID == options.Model.Provider {
		report = saved.AcpMetadata
	}
	if !c.Writable {
		return report, false
	}
	binding, err := s.q.GetAcpBinding(ctx, c.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return report, false
	}
	history, err := s.engine.AcpHistory(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}, 0)
	if err != nil {
		return report, false
	}
	changedTarget := binding.ProviderID != options.Model.Provider || binding.RunnerID != options.RunnerID || options.Cwd != history.LastProject()
	_, resumable := history.Since(binding.SeenInput)
	return report, (changedTarget || !c.Busy && !resumable) && history.HasContext()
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
