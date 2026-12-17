package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

// ErrCLIAction rejects actions that cannot start a CLI turn without a new message.
var ErrCLIAction = errors.New("switch to an API model to continue this session")

const cliNotRun = "Local CLI did not run this input."

var errCLINotRun = errors.New("CLI turn not claimed")

func (s *Service) admissionOptions(ctx context.Context, q *sqlc.Queries, bot sqlc.Bot, conv sqlc.Session) (engine.Options, error) {
	options := sessionOptions(bot, conv)
	p, err := q.GetProvider(ctx, options.Model.Provider)
	options.CLI = engine.IsCLIAPI(p.Api)
	if options.CLI {
		options.CLIRunnerID = cliRunnerID(p)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return options, err
}

func cliRunnerID(provider sqlc.Provider) string {
	return cmp.Or(provider.RunnerID, runner.LocalID)
}

type cliTurn struct {
	session sqlc.Session
	pin     engine.CLIBinding
	prompt  engine.CLIPrompt
	source  sqlc.Submission
	receipt *sqlc.CliAttempt
}

func saveCLIUsage(ctx context.Context, q *sqlc.Queries, sessionID int64, usage engine.CLIUsage) error {
	data, err := json.Marshal(usage)
	if err != nil {
		return err
	}
	return cliWrite(q.SetCliUsage(ctx, sqlc.SetCliUsageParams{SessionID: sessionID, UsageJson: string(data)}))
}

// ConfigureCLIMCP enables tool grants for the server host before it starts processing inputs.
func (s *Service) ConfigureCLIMCP(mcp *engine.CLIMCP) { s.cliMCP = mcp }

// waitCLITurn reserves the execution until this turn has cleaned up. Native
// Stop can release the next input before the CLI exits.
func (s *Service) waitCLITurn(ctx context.Context, ref engine.Ref) (func(), error) {
	done := make(chan struct{})
	for ctx.Err() == nil {
		prior, loaded := s.cliTurns.LoadOrStore(ref, done)
		if !loaded {
			return func() {
				s.cliTurns.Delete(ref)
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

// RunCLITurn claims an admitted input before the CLI can see it. A claim without
// a result means Dex cannot tell whether a prompt ran, so it must never replay it.
func (s *Service) RunCLITurn(ctx context.Context, request engine.CLIRequest, stream engine.CLIStream) (answer, failure string) {
	release, err := s.waitCLITurn(ctx, request.Ref)
	if err != nil {
		return "", cliNotRun
	}
	defer release()
	turn, err := s.claimCLITurn(ctx, request)
	id := request.RequestID
	if err != nil {
		if !errors.Is(err, errCLINotRun) && ctx.Err() == nil {
			receiptTrace(turn.session.ID, id).WarnContext(ctx, "claim CLI turn", "err", err)
		}
		return "", cliNotRun
	}
	var marker string
	if turn.receipt != nil {
		marker = turn.receipt.Resume
	}
	if r := turn.receipt; r != nil && marker == "" {
		if r.Answer.Valid {
			return r.Answer.String, ""
		}
		return "", cliFailureMessage(cmp.Or(r.Failure.String, engine.CLIUnknownOutcome))
	}
	sessionID := turn.session.ID
	s.signal(sessionID)
	log := receiptTrace(sessionID, id)
	var hooks engine.CLITurnHooks
	hooks.SetGroup = func(ctx context.Context, prior, next int) error {
		return cliWrite(s.q.SetCliProcessGroup(ctx, sqlc.SetCliProcessGroupParams{
			SessionID: sessionID, PriorGroup: int64(prior), NextGroup: int64(next),
		}))
	}
	hooks.SetExternalID = func(ctx context.Context, externalID string) error {
		return cliWrite(s.q.SetCliExternalID(ctx, sqlc.SetCliExternalIDParams{
			SessionID: sessionID, ExternalID: sql.NullString{String: externalID, Valid: true},
		}))
	}
	hooks.ReplaceSession = func(ctx context.Context, externalID string) error {
		return cliWrite(s.q.ReplaceCliSession(ctx, sqlc.ReplaceCliSessionParams{SessionID: sessionID, ExternalID: sql.NullString{String: externalID, Valid: true}}))
	}
	hooks.OnContextUsage = func(usage engine.CLIUsage) {
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := saveCLIUsage(write, s.q, sessionID, usage); err != nil {
			log.WarnContext(write, "save CLI usage", "err", err)
		}
	}
	hooks.OnInstructions = func(hash string) {
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := cliWrite(s.q.SetCliInstructionsHash(write, sqlc.SetCliInstructionsHashParams{
			SessionID: sessionID, InstructionsHash: hash,
		})); err != nil {
			log.WarnContext(write, "save CLI instructions record", "err", err)
		}
	}
	for {
		if marker != "" {
			if err := s.resumeCLI(ctx, &turn, request, marker); err != nil {
				failure = engine.CLIResumeUnavailable
				break
			}
		}
		if s.cliMCP != nil {
			// Use the native tool selection for this Session kind, not the CLI-only extension.
			input, err := inputForSession(ctx, s.q, turn.session, engine.Options{})
			if err == nil {
				input.Origin = nativeOrigin(turn.source)
				if turn.prompt.RequireResume {
					input.Origin = db.SourceWake
				}
				input.Cwd = request.Target.Cwd
				hooks.Revoke, err = s.engine.GrantCLIMCP(ctx, s.cliMCP, input, engine.TaskContext{
					SystemContinuation: turn.prompt.RequireResume, BotID: request.Ref.BotID, ConversationID: request.Ref.ID, SourceRequestID: id, RunInputIDs: []string{id},
				}, &turn.pin)
			}
			if err != nil && ctx.Err() == nil {
				log.WarnContext(ctx, "check CLI tool scope", "err", err)
			}
		}
		answer, failure = s.engine.PromptCLI(ctx, turn.pin, turn.prompt, stream, hooks)
		if failure != engine.CLIRunnerDropped || !turn.prompt.ResumeAfterDrop {
			break
		}
		b, err := s.q.GetCliBinding(ctx, sessionID)
		if err != nil || !b.ExternalID.Valid {
			break
		}
		data, err := json.Marshal(cliResume{Session: b.ExternalID.String, Input: request.InputID, Hosts: turn.pin.Enrollments})
		if err != nil {
			break
		}
		marker = string(data)
		if err := s.changeCLIResume(ctx, turn, request, "", marker); err != nil {
			break
		}
	}

	if failure == "" || disconnectedUnknown(failure) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	} else if ctx.Err() != nil {
		return "", engine.CLIUnknownOutcome
	}
	if err := cliWrite(s.q.FinishCliAttempt(ctx, sqlc.FinishCliAttemptParams{
		SubmissionID: id,
		Answer:       sql.NullString{String: answer, Valid: failure == ""},
		Failure:      sql.NullString{String: failure, Valid: failure != ""},
	})); err != nil {
		receiptTrace(sessionID, id).WarnContext(ctx, "save CLI outcome", "err", err)
		return "", engine.CLIUnknownOutcome
	}
	if failure == "" {
		if err := cliWrite(s.q.SetCliSeenInput(ctx, sqlc.SetCliSeenInputParams{SessionID: sessionID, SeenInput: request.InputID})); err != nil {
			log.WarnContext(ctx, "save CLI context anchor", "err", err)
		}
	}

	return answer, cliFailureMessage(failure)
}

// Binding cleanup can append a diagnostic to the saved failure.
func disconnectedUnknown(failure string) bool {
	return strings.HasPrefix(failure, engine.CLIDisconnectedUnknown)
}

// Keep the disconnect distinct in cli_attempts across receipt retries. Neither
// the native transcript nor the business turn should expose the marker.
func cliFailureMessage(failure string) string {
	if detail, ok := strings.CutPrefix(failure, engine.CLIDisconnectedUnknown); ok {
		return engine.CLIUnknownOutcome + detail
	}
	return failure
}

func (s *Service) claimCLITurn(ctx context.Context, request engine.CLIRequest) (cliTurn, error) {
	ref, id := request.Ref, request.RequestID
	conv, p, err := ToolSource(ctx, s.q, engine.TaskContext{BotID: ref.BotID, ConversationID: ref.ID, SourceRequestID: id})
	turn := cliTurn{session: conv, source: p}
	if errors.Is(err, errSessionInvalid) {
		return turn, errCLINotRun
	}
	if err != nil {
		return turn, err
	}
	// Read the receipt before any host or history work, including after a restart.
	if receipt, err := s.q.GetCliAttempt(ctx, id); err == nil {
		turn.receipt = &receipt
		return turn, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if request.Target == nil {
		return turn, errCLINotRun
	}
	if err := checkAdmission(ctx, s.q, id); err != nil {
		return turn, errCLINotRun
	}
	target := *request.Target
	provider, err := s.q.GetProvider(ctx, target.Model.Provider)
	if err != nil || !engine.IsCLIAPI(provider.Api) {
		return turn, cmp.Or(err, errCLINotRun)
	}
	// The owner can delete a provider and add its ID again on another Runner while input waits.
	cliRunner := cmp.Or(target.CliRunnerID, target.RunnerID)
	if cliRunnerID(provider) != cliRunner {
		return turn, errCLINotRun
	}
	var failure string
	var replace bool
	binding, err := s.q.GetCliBinding(ctx, conv.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	// Slow host and context reads stay outside the control writer. Only the
	// active native task may claim this input, and it is the only binding writer.
	pin, err := s.engine.PinCLITurn(ctx, cliRunner, ref.BotID, conv.ID, target)
	if err != nil {
		failure = err.Error()
	} else {
		history, err := s.engine.CLIHistory(ctx, ref, request.InputID)
		if err != nil {
			return turn, err
		}
		missed, resumable := history.Since(binding.SeenInput)
		replace = !matchesCLIBinding(binding, target, pin, provider) || !resumable
		turn.prompt = engine.CLIPrompt{Request: request, History: history, Missed: missed, ResumeAfterDrop: cliResumeSource(p)}

		if !replace {
			pin.ExternalID, pin.ProcessGroup = binding.ExternalID.String, int(binding.ProcessGroup)
			pin.InstructionsHash = binding.InstructionsHash
		}
	}
	if failure != engine.CLIResumeUnavailable && (replace || failure != "") && binding.ProcessGroup != 0 && !s.engine.CLIProcessGone(ctx, binding.RunnerID, binding.HostKey, int(binding.ProcessGroup)) {
		failure = engine.CLIPreviousProcess
	}
	pin.Command, pin.Runtime = provider.Command, provider.Args
	// Keep machine-readable CLI event bodies intact. Send guidance through the
	// instructions path, including the initial user-turn fallback for older CLIs.
	pin.SystemEventGuidance = systemTurnGuidance + " " + taskWakeGuidance
	turn.pin = pin

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return turn, err
	}
	defer func() { _ = tx.Rollback() }()
	if receipt, err := q.GetCliAttempt(ctx, id); err == nil {
		turn.receipt = &receipt
		return turn, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if err := checkAdmission(ctx, q, id); err != nil {
		return turn, err
	}
	if err := db.RequireBotExists(ctx, q, ref.BotID); err != nil {
		return turn, err
	}
	if failure == "" && replace {
		if err := q.DeleteCliBinding(ctx, conv.ID); err != nil {
			return turn, err
		}
		if err := q.CreateCliBinding(ctx, sqlc.CreateCliBindingParams{SessionID: conv.ID, ProviderID: target.Model.Provider, ModelID: target.Model.ModelID, Command: provider.Command, Runtime: provider.Args, RunnerID: cliRunner, HostKey: pin.HostKey, Cwd: pin.Cwd}); err != nil {
			return turn, err
		}
	} else if failure == "" {
		// Invalidate the anchor in the claim transaction, including on a crash.
		if err := cliWrite(q.SetCliSeenInput(ctx, sqlc.SetCliSeenInputParams{SessionID: conv.ID})); err != nil {
			return turn, err
		}
	}
	attempt := sqlc.ClaimCliAttemptParams{SubmissionID: id, Failure: sql.NullString{String: failure, Valid: failure != ""}}
	if err := q.ClaimCliAttempt(ctx, attempt); err != nil {
		return turn, err
	}
	if err := tx.Commit(); err != nil {
		return turn, err
	}
	if failure != "" {
		turn.receipt = &sqlc.CliAttempt{Failure: attempt.Failure}
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return turn, nil
}

// CLIDetails returns reports for the effective provider and predicts a handoff.
// Claim checks the actual host and canonical directory before reusing a binding.
func (s *Service) CLIDetails(ctx context.Context, c Session, botID string) (report *engine.CLIUsage, handoff bool) {
	if !s.engine.Catalog.IsCLI(c.effectiveProvider) {
		return report, false
	}
	provider, err := s.q.GetProvider(ctx, c.effectiveProvider)
	if err != nil || !engine.IsCLIAPI(provider.Api) {
		return report, false
	}
	runnerID := cliRunnerID(provider)
	binding, err := s.q.GetCliBinding(ctx, c.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return report, false
	}
	sameTarget := binding.ProviderID == c.effectiveProvider && binding.RunnerID == runnerID &&
		binding.ModelID == c.effectiveModelID && binding.Command == provider.Command && binding.Runtime == provider.Args
	if sameTarget && binding.UsageJson != "" {
		_ = json.Unmarshal([]byte(binding.UsageJson), &report)
	}
	if c.ExecutionID == 0 {
		return report, false
	}
	history, err := s.engine.CLIHistory(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}, 0)
	if err != nil {
		return report, false
	}
	_, resumable := history.Since(binding.SeenInput)
	return report, (!sameTarget || c.Cwd != history.LastProject() || !c.Busy && !resumable) && history.HasContext()
}

func matchesCLIBinding(binding sqlc.CliBinding, target engine.CLITarget, pin engine.CLIBinding, provider sqlc.Provider) bool {
	return binding.ModelID == target.Model.ModelID && binding.Command == provider.Command && binding.Runtime == provider.Args && binding.ProviderID == target.Model.Provider && binding.RunnerID == pin.RunnerID &&
		binding.HostKey == pin.HostKey && binding.Cwd == pin.Cwd && binding.ExternalID.Valid
}

func cliWrite(rows int64, err error) error {
	if err == nil && rows != 1 {
		return errors.New("CLI receipt did not update exactly one row")
	}
	return err
}

func (s *Service) cliTurnFailure(ctx context.Context, id string) (string, error) {
	receipt, err := s.q.GetCliAttempt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if receipt.Answer.Valid {
		return "Dex could not project the confirmed CLI answer.", nil
	}
	return cmp.Or(receipt.Failure.String, engine.CLIUnknownOutcome), nil
}

func cliResumeSource(sub sqlc.Submission) bool {
	switch sub.Source {
	case db.SourceUser, db.SourceParent, db.SourceChild, db.SourceTask:
		return true
	}
	return false
}

type cliResume struct {
	Session string
	Input   int64
	Hosts   map[string]string
}

// Check the business and task fences in the transaction that changes the marker.
func (s *Service) changeCLIResume(ctx context.Context, turn cliTurn, request engine.CLIRequest, prior, next string) error {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	sub, err := q.GetSubmission(ctx, request.RequestID)
	if err != nil {
		return err
	}
	// Recovery runs with system authority even for a user input in a Task.
	sub.Source = db.SourceWake
	if err = CheckToolWrite(ctx, q, turn.session, sub); err != nil {
		return err
	}
	if err = cliWrite(q.SetCliResume(ctx, sqlc.SetCliResumeParams{SubmissionID: sub.ID, Prior: prior, Next: next})); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) resumeCLI(ctx context.Context, turn *cliTurn, req engine.CLIRequest, marker string) error {
	var saved cliResume
	if err := json.Unmarshal([]byte(marker), &saved); err != nil {
		return err
	}
	if req.Target == nil || saved.Input != req.InputID || saved.Session == "" || len(saved.Hosts) == 0 {
		return errCLINotRun
	}
	target := *req.Target
	id := cmp.Or(target.CliRunnerID, target.RunnerID)
	pin, err := s.engine.RepinCLI(ctx, saved.Hosts, id, req.Ref.BotID, turn.session.ID, target)
	if err != nil {
		return err
	}
	provider, err := s.q.GetProvider(ctx, target.Model.Provider)
	if err != nil {
		return err
	}
	if cliRunnerID(provider) != id || !engine.IsCLIAPI(provider.Api) {
		return errCLINotRun
	}
	binding, err := s.q.GetCliBinding(ctx, turn.session.ID)
	if err != nil {
		return err
	}
	if binding.ExternalID.String != saved.Session || binding.SeenInput != 0 || !matchesCLIBinding(binding, target, pin, provider) {
		return errCLINotRun
	}
	history, err := s.engine.CLIHistory(ctx, req.Ref, 0)
	if err != nil {
		return err
	}
	if !history.AnchoredAt(req.InputID, req.RequestID) {
		return errCLINotRun
	}
	if err := s.changeCLIResume(ctx, *turn, req, marker, ""); err != nil {
		return err
	}
	pin.ExternalID, pin.ProcessGroup, pin.Command, pin.Runtime = saved.Session, int(binding.ProcessGroup), provider.Command, provider.Args
	pin.InstructionsHash = binding.InstructionsHash
	pin.SystemEventGuidance = systemTurnGuidance + " " + taskWakeGuidance
	turn.pin = pin
	req.Text = "The Runner disconnected. Check the workspace and external state before continuing. Do not repeat external writes with uncertain results."
	req.Attachments = nil
	turn.prompt = engine.CLIPrompt{Request: req, RequireResume: true, ResumeAfterDrop: true}
	return nil
}
