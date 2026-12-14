package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"slices"
	"sync/atomic"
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
		selected := acpRunnerID(p)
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

func acpRunnerID(provider sqlc.Provider) string {
	return cmp.Or(provider.RunnerID, runner.LocalID)
}

// QueuedRunnerID reports the configured Runner for input not yet admitted.
func (s *Service) QueuedRunnerID(ctx context.Context, c Session) string {
	if s.engine.Catalog.IsACP(c.effectiveProvider) {
		if provider, err := s.q.GetProvider(ctx, c.effectiveProvider); err == nil {
			return acpRunnerID(provider)
		}
	}
	return c.EffectiveRunnerID()
}

type acpTurn struct {
	session sqlc.Session
	pin     engine.AcpBinding
	prompt  engine.AcpPrompt
	source  sqlc.Submission
	receipt *sqlc.AcpAttempt
	report  engine.AcpMetadata
}

func acpBindingReport(binding sqlc.AcpBinding) engine.AcpMetadata {
	var report engine.AcpMetadata
	if binding.UsageJson != "" {
		_ = json.Unmarshal([]byte(binding.UsageJson), &report.Usage)
	}
	return report
}

func saveAcpUsage(ctx context.Context, q *sqlc.Queries, sessionID int64, usage *engine.ACPUsage) error {
	data, err := json.Marshal(usage)
	if err != nil {
		return err
	}
	return acpWrite(q.SetAcpUsage(ctx, sqlc.SetAcpUsageParams{SessionID: sessionID, UsageJson: string(data)}))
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

type acpSteer struct {
	target engine.AcpTarget
	send   engine.AcpSteer
}

// steerAcp offers a queued input to the active CLI prompt. The input stays in the native queue
// and runs as its own turn unless the CLI inserts it first.
func (s *Service) steerAcp(ctx context.Context, ref engine.Ref, sessionID int64, id string, input engine.Input, text string) {
	value, ok := s.acpSteers.Load(ref)
	if !ok {
		return
	}
	active := value.(acpSteer) //nolint:forcetypeassert // This map stores acpSteer only.
	if t := active.target; t.Model != input.Model || t.RunnerID != input.RunnerID || t.Cwd != input.Cwd ||
		t.ThinkingLevel != input.ThinkingLevel || t.Mode != input.AcpMode || t.Instructions != input.Instructions {
		return
	}
	if !s.acpTurnIsNext(ctx, sessionID, id) {
		return
	}
	if err := active.send(id, text, func() error {
		if err := checkAdmission(ctx, s.q, id); err != nil {
			return err
		}
		return s.q.ClaimAcpAttempt(ctx, sqlc.ClaimAcpAttemptParams{SubmissionID: id})
	}); err != nil {
		receiptTrace(sessionID, id).WarnContext(ctx, "steer ACP turn", "err", err)
	}
}

// The delivery gate orders this check with admission. Older pending receipts with
// an ACP attempt already belong to a CLI turn; unclaimed inputs still wait in order.
func (s *Service) acpTurnIsNext(ctx context.Context, sessionID int64, id string) bool {
	if s.sessionGate(sessionID).acpBlocked.Load() {
		return false
	}
	pending, err := s.q.ListPendingSubmissions(ctx, sessionID)
	if err != nil {
		return false
	}
	for _, prior := range pending {
		if prior.ID == id {
			return true
		}
		if _, err := s.q.GetAcpAttempt(ctx, prior.ID); err != nil {
			return false
		}
	}
	return false
}

// RunAcpTurn claims an admitted input before the CLI can see it. A claim without
// a result means Dex cannot tell whether a prompt ran, so it must never replay it.
func (s *Service) RunAcpTurn(ctx context.Context, request engine.AcpRequest, stream engine.AcpStream) (answer, failure string) {
	release, err := s.waitAcpTurn(ctx, request.Ref)
	if err != nil {
		return "", acpNotRun
	}
	defer release()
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
	var source atomic.Pointer[engine.TaskContext]
	source.Store(&engine.TaskContext{
		BotID: request.Ref.BotID, ConversationID: request.Ref.ID, SourceRequestID: id, RunInputIDs: []string{id},
	})
	hooks := engine.AcpTurnHooks{Revoke: func() {}, Log: receiptTrace(sessionID, id)}
	// A failed read only turns off interaction; the turn itself is already claimed.
	writable, err := Writable(ctx, s.q, turn.session)
	if err != nil && ctx.Err() == nil {
		receiptTrace(sessionID, id).WarnContext(ctx, "read ACP session owner", "err", err)
	}
	interactive := request.EntryKind == "dex.user" && writable
	web := interactive && turn.source.Source == db.SourceUser && turn.source.Origin == "web"
	if web || interactive && turn.source.Source == db.SourceParent {
		hooks.OnInteraction = func(ctx context.Context, ask engine.AcpInteraction) engine.AcpInteractionAnswer {
			return s.waitAcpInteraction(ctx, request.Ref.BotID, sessionID, ask)
		}
	}
	if s.acpMCP != nil {
		// Use the native tool selection for this Session kind, not the ACP-only extension.
		input, err := inputForSession(ctx, s.q, turn.session, engine.Options{})
		if err == nil {
			input.Origin = nativeOrigin(turn.source)
			input.Cwd = request.Target.Cwd
			var revoke func()
			revoke, err = s.engine.GrantAcpMCP(ctx, s.acpMCP, input, request.Ref.BotID,
				func() engine.TaskContext { return *source.Load() }, &turn.pin)
			hooks.Revoke = revoke
		}
		defer hooks.Revoke()
		if err != nil && ctx.Err() == nil {
			receiptTrace(sessionID, id).WarnContext(ctx, "check ACP tool scope", "err", err)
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
	hooks.OnRuntime = func(canSteer bool, modes []engine.ACPMode, commands []engine.ACPCommand) {
		if s.engine.Catalog.UpdateACPRuntime(request.Target.Model.Provider, canSteer, modes, commands) {
			s.Changes.Publish(change.TopicSettings)
		}
	}
	report := turn.report
	hooks.ReplaceSession = func(ctx context.Context, externalID string) error {
		if err := acpWrite(s.q.ReplaceAcpSession(ctx, sqlc.ReplaceAcpSessionParams{
			SessionID: sessionID, ExternalID: sql.NullString{String: externalID, Valid: true},
		})); err != nil {
			return err
		}
		report = engine.AcpMetadata{}
		return nil
	}
	hooks.OnMetadata = func(update engine.AcpMetadata) {
		report.Merge(update)
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := saveAcpUsage(write, s.q, sessionID, report.Usage); err != nil {
			hooks.Log.WarnContext(write, "save ACP usage", "err", err)
		}
	}
	hooks.OnInstructions = func(hash string) {
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := acpWrite(s.q.SetAcpInstructionsHash(write, sqlc.SetAcpInstructionsHashParams{
			SessionID: sessionID, InstructionsHash: hash,
		})); err != nil {
			hooks.Log.WarnContext(write, "save ACP instructions record", "err", err)
		}
	}
	// A reply to a channel or a parent needs the whole answer, so only Web turns can be split.
	independent, err := acceptsIndependentInput(ctx, s.q, turn.session)
	if err != nil && ctx.Err() == nil {
		hooks.Log.WarnContext(ctx, "read ACP independent input scope", "err", err)
	}
	if web && independent && stream.Next != nil {
		target := *request.Target
		hooks.OnSteerable = func(send engine.AcpSteer) {
			s.acpSteers.Store(request.Ref, acpSteer{target: target, send: send})
		}
		defer s.acpSteers.Delete(request.Ref)
	}
	hooks.OnInserted = func(next, answer string) {
		prevID := id
		prior := *source.Load()
		prior.SourceRequestID, prior.RunInputIDs = next, append(slices.Clone(prior.RunInputIDs), next)
		source.Store(&prior)
		id = next
		if err := acpWrite(s.q.FinishAcpAttempt(ctx, sqlc.FinishAcpAttemptParams{
			SubmissionID: prevID, Answer: sql.NullString{String: answer, Valid: true},
		})); err != nil {
			receiptTrace(sessionID, prevID).WarnContext(ctx, "save ACP outcome", "err", err)
		}
		receiptTrace(sessionID, id).InfoContext(ctx, "ACP steer inserted")
		if placed, ok := stream.Next(next); ok {
			// The CLI has the input even if Stop comes now.
			if err := hooks.SetInput(context.WithoutCancel(ctx), placed.InputID); err != nil {
				receiptTrace(sessionID, id).WarnContext(ctx, "save ACP input", "err", err)
			}
		}
	}
	hooks.OnRejected = func(id string) {
		// The CLI did not insert the input, so it can run as its own turn.
		if err := s.q.ReleaseAcpAttempt(context.WithoutCancel(ctx), id); err != nil {
			receiptTrace(sessionID, id).WarnContext(ctx, "release ACP input", "err", err)
		}
	}
	answer, failure = s.engine.PromptAcp(ctx, turn.pin, turn.prompt, stream, hooks)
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
		receiptTrace(sessionID, id).WarnContext(ctx, "save ACP outcome", "err", err)
		return "", engine.AcpUnknownOutcome
	}
	return answer, failure
}

func (s *Service) claimAcpTurn(ctx context.Context, request engine.AcpRequest) (acpTurn, error) {
	ref, id := request.Ref, request.RequestID
	conv, p, err := ToolSource(ctx, s.q, engine.TaskContext{BotID: ref.BotID, ConversationID: ref.ID, SourceRequestID: id})
	turn := acpTurn{session: conv, source: p}
	if errors.Is(err, errSessionInvalid) {
		return turn, errAcpNotRun
	}
	if err != nil {
		return turn, err
	}
	// Read the receipt before any host or history work, including after a restart.
	if receipt, err := s.q.GetAcpAttempt(ctx, id); err == nil {
		turn.receipt = &receipt
		return turn, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return turn, err
	}
	if request.Target == nil {
		return turn, errAcpNotRun
	}
	if err := checkAdmission(ctx, s.q, id); err != nil {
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
		turn.prompt = engine.AcpPrompt{BotID: ref.BotID, Attachments: request.Attachments,
			InputID: request.InputID, InputText: request.Text, UserMessage: request.EntryKind == "dex.user",
			Handoff: func() string { return history.Prompt(request) }}
		if replace {
			if binding.ProcessGroup != 0 && !s.engine.AcpProcessGone(ctx, binding.RunnerID, binding.HostKey, int(binding.ProcessGroup)) {
				failure = engine.AcpPreviousProcess
			}
		} else {
			turn.prompt.SeenInput, turn.prompt.Text = binding.SeenInput, missed.Prompt(request)
			pin.ExternalID, pin.ProcessGroup = binding.ExternalID.String, int(binding.ProcessGroup)
			pin.CreationStarted = binding.CreationStarted != 0
			pin.InstructionsHash = binding.InstructionsHash
			turn.report = acpBindingReport(binding)
		}
	}
	pin.Command, pin.Args, pin.AutoApprove = provider.Command, provider.Args, provider.AutoApprove != 0
	pin.RunnerID = target.RunnerID
	pin.ModelID, pin.ThinkingLevel, pin.Mode = target.Model.ModelID, target.ThinkingLevel, target.Mode
	pin.Instructions = target.Instructions
	// Keep machine-readable ACP event bodies intact. Send guidance through the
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
	if receipt, err := q.GetAcpAttempt(ctx, id); err == nil {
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
	if failure != "" {
		turn.receipt = &sqlc.AcpAttempt{Failure: attempt.Failure}
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return turn, nil
}

// AcpDetails returns reports for the effective provider and predicts a handoff.
// Claim checks the actual host and canonical directory before reusing a binding.
func (s *Service) AcpDetails(ctx context.Context, c Session, botID string) (report engine.AcpMetadata, handoff bool) {
	if !s.engine.Catalog.IsACP(c.effectiveProvider) {
		return report, false
	}
	provider, err := s.q.GetProvider(ctx, c.effectiveProvider)
	if err != nil || provider.Api != "acp" {
		return report, false
	}
	runnerID := cmp.Or(provider.RunnerID, runner.LocalID)
	cwd := c.Cwd
	if runnerID != c.effectiveRunnerID {
		cwd = ""
	}
	binding, err := s.q.GetAcpBinding(ctx, c.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return report, false
	}
	sameTarget := binding.ProviderID == c.effectiveProvider && binding.RunnerID == runnerID
	if sameTarget {
		report = acpBindingReport(binding)
	}
	if !c.Writable || c.ExecutionID == 0 {
		return report, false
	}
	history, err := s.engine.AcpHistory(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}, 0)
	if err != nil {
		return report, false
	}
	_, resumable := history.Since(binding.SeenInput)
	return report, (!sameTarget || cwd != history.LastProject() || !c.Busy && !resumable) && history.HasContext()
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
