package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

// Origin is the session that a fork copied its history from.
type Origin struct {
	ID    int64
	Title string
	Main  bool
}

// Fork starts a new Session from the history of a writable session, up to entryID or, with before, up
// to the entry before it. The fork takes the source's model, thinking level and project, and it
// does not run. A running source contributes only its committed entries. When nothing comes
// before entryID, the fork is an empty Session with the same settings. Files on disk stay as they are.
// A non-empty runnerID (local or an SSH environment) selects the environment of the fork;
// empty keeps the selection of the source.
func (s *Service) Fork(ctx context.Context, botID string, sessionID, entryID int64, before bool, requestID, runnerID string) (Session, error) {
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return Session{}, err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return Session{}, eventScopeError()
	}
	if scoped, err := inDelivery(ctx, s.q, conv); err != nil || scoped {
		return Session{}, cmp.Or(err, ErrTaskConflict)
	}
	runnerID = strings.TrimSpace(runnerID)
	resolvedRunnerID, resolveErr := checkRunner(ctx, s.q, runnerID)
	target := cmp.Or(resolvedRunnerID, conv.RunnerID)
	if requestID != "" {
		if receipt, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: requestID}); err == nil {
			// If the Runner was removed after the first call, a retry with its ID still matches.
			if resolveErr != nil {
				target = cmp.Or(runnerID, conv.RunnerID)
			}
			return s.forkReplay(ctx, botID, receipt, sessionID, entryID, before, target)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return Session{}, err
		}
	}
	// Only a new fork needs a target that still exists. A retry gets its fork after a removal.
	if resolveErr != nil {
		return Session{}, resolveErr
	}
	var store func(context.Context, *sqlc.Queries, sqlc.Session) error
	if requestID != "" {
		store = func(ctx context.Context, q *sqlc.Queries, fork sqlc.Session) error {
			result, err := json.Marshal(forkResult{EntryID: entryID, Before: before, ForkID: fork.ID})
			if err != nil {
				return err
			}
			created, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{UserID: conv.UserID, Key: requestID, BotID: fork.BotID, SessionID: sessionID, Action: "fork", Result: string(result)})
			if err == nil && created == 0 {
				return errRepeatedFork
			}
			return err
		}
	}
	fork, err := s.fork(ctx, conv, entryID, before, target, store)
	if errors.Is(err, errRepeatedFork) {
		receipt, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: requestID})
		if err != nil {
			return Session{}, err
		}
		return s.forkReplay(ctx, botID, receipt, sessionID, entryID, before, target)
	}
	if err != nil {
		return Session{}, err
	}
	return s.Get(ctx, botID, fork.ID)
}

// ErrOperationID means an operation ID was reused for different parameters.
var ErrOperationID = errors.New("the operation ID belongs to another request")

var errRepeatedFork = errors.New("fork receipt already exists")

// forkResult is the operation result of a fork, keyed by the request ID.
type forkResult struct {
	EntryID int64 `json:"entryId"`
	Before  bool  `json:"before"`
	ForkID  int64 `json:"forkId"`
}

// forkReplay returns the fork of receipt when the retry asks for the same fork. A fork cannot
// change its environment, so its row tells the environment that the first call selected.
func (s *Service) forkReplay(ctx context.Context, botID string, receipt sqlc.Operation, sessionID, entryID int64, before bool, runnerID string) (Session, error) {
	var prior forkResult
	if receipt.Action != "fork" || receipt.SessionID != sessionID || json.Unmarshal([]byte(receipt.Result), &prior) != nil ||
		prior.EntryID != entryID || prior.Before != before {
		return Session{}, ErrOperationID
	}
	fork, err := s.q.GetSession(ctx, prior.ForkID)
	if err != nil {
		return Session{}, err
	}
	if fork.RunnerID != runnerID {
		return Session{}, ErrOperationID
	}
	return s.Get(ctx, botID, prior.ForkID)
}

// fork copies the history of conv into a new Session that has the parent of conv and runs in
// runnerID (empty follows the bot). The optional store runs in the transaction that creates
// the fork. Entry zero forks at the newest finished answer. A fork that moves to another effective
// environment drops the cwd. A fork whose copied history last ran in another environment ends that
// history with a notice.
func (s *Service) fork(ctx context.Context, conv sqlc.Session, entryID int64, before bool, runnerID string, store func(context.Context, *sqlc.Queries, sqlc.Session) error) (sqlc.Session, error) {
	if s.leaseUntil.Load() != 0 {
		return sqlc.Session{}, engine.ErrMaintenance
	}
	release, err := s.enterNative(conv.BotID)
	if err != nil {
		return sqlc.Session{}, fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	if !conv.ExecutionID.Valid {
		return sqlc.Session{}, fmt.Errorf("%w: entry %d is not in this session", engine.ErrInvalidInput, entryID)
	}
	bot, err := s.q.GetBot(ctx, conv.BotID)
	if err != nil {
		return sqlc.Session{}, err
	}
	from, to := effectiveRunner(bot, conv.RunnerID), effectiveRunner(bot, runnerID)
	for _, id := range []string{from, to} {
		if err := runner.CheckRunnerAccess(runner.WithSession(ctx, 0), s.q, conv.BotID, id); err != nil {
			return sqlc.Session{}, err
		}
	}
	cwd := conv.Cwd
	if from != to {
		cwd = ""
	}
	// The copied history can end before an earlier move of the source. Then it last ran in the
	// environment that the move left, and the fork needs its own notice.
	move := func(ranIn string) (engine.Move, error) {
		ran := cmp.Or(ranIn, from)
		if ran == to {
			return engine.Move{}, nil
		}
		text, err := s.moveNotice(ctx, ran, to)
		return engine.Move{From: ran, Text: text}, err
	}
	var ref engine.Ref
	var copied bool
	switch {
	case s.engine != nil:
		ref, copied, err = s.engine.Fork(ctx, engine.Ref{BotID: conv.BotID, ID: conv.ExecutionID.Int64}, entryID, before, move)
	case s.accountTasks != nil && s.accountTasks.Fork != nil:
		ref, copied, err = s.accountTasks.Fork(ctx, conv, entryID, before, move)
	default:
		err = ErrNotFound
	}
	if err != nil {
		return sqlc.Session{}, err
	}
	var forkedCLI *nativeCLIFork
	if copied && from == to && s.engine != nil {
		forkedCLI = s.tryForkDexOAR(ctx, bot, conv, ref)
	}
	title := conv.Title
	if conv.ChannelKey == MainKey {
		title = "Main"
	}
	if title != "" {
		title += " (fork)"
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return sqlc.Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// The notice and the cwd depend on the environment of the bot, which can change meanwhile.
	if bot, err = q.GetBot(ctx, conv.BotID); err != nil {
		return sqlc.Session{}, err
	}
	if effectiveRunner(bot, conv.RunnerID) != from || effectiveRunner(bot, runnerID) != to {
		return sqlc.Session{}, fmt.Errorf("%w: the environment of the bot changed during the fork; fork again", engine.ErrBusy)
	}
	current, err := botSession(ctx, q, conv.BotID, conv.ID)
	if err != nil {
		return sqlc.Session{}, err
	}
	if current.ParentID != conv.ParentID {
		return sqlc.Session{}, ErrTaskConflict
	}
	fork, err := q.CreateRelatedSession(ctx, sqlc.CreateRelatedSessionParams{
		UserID: conv.UserID,
		BotID:  conv.BotID, ChannelKey: sessionPrefix + uuid.NewV7().String(), Title: title,
		ModelProvider: conv.ModelProvider, ModelID: conv.ModelID, ThinkingLevel: conv.ThinkingLevel, Cwd: cwd, RunnerID: runnerID,
		ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: copied}, ForkedFrom: sql.NullInt64{Int64: conv.ID, Valid: true}, ParentID: conv.ParentID,
		CreatedAt: s.now().UnixMilli(),
	})
	if err != nil {
		return fork, err
	}
	if forkedCLI != nil {
		params := forkedCLI.binding
		params.SessionID = fork.ID
		if err := q.CreateCliBinding(ctx, params); err != nil {
			return fork, err
		}
		if _, err := q.SetCliExternalID(ctx, sqlc.SetCliExternalIDParams{
			SessionID:  fork.ID,
			ExternalID: sql.NullString{String: forkedCLI.externalID, Valid: true},
		}); err != nil {
			return fork, err
		}
		if _, err := q.SetCliSeenInput(ctx, sqlc.SetCliSeenInputParams{
			SessionID: fork.ID,
			SeenInput: forkedCLI.seenInput,
		}); err != nil {
			return fork, err
		}
		if forkedCLI.instructionsHash != "" {
			if _, err := q.SetCliInstructionsHash(ctx, sqlc.SetCliInstructionsHashParams{
				SessionID:        fork.ID,
				InstructionsHash: forkedCLI.instructionsHash,
			}); err != nil {
				return fork, err
			}
		}
	}
	if store != nil {
		if err := store(ctx, q, fork); err != nil {
			return fork, err
		}
	}
	if err := tx.Commit(); err != nil {
		return fork, err
	}
	s.Changes.Publish(change.TopicSessions)
	return fork, nil
}

type nativeCLIFork struct {
	binding          sqlc.CreateCliBindingParams
	externalID       string
	seenInput        int64
	instructionsHash string
}

func (s *Service) tryForkDexOAR(ctx context.Context, bot sqlc.Bot, conv sqlc.Session, forkedRef engine.Ref) *nativeCLIFork {
	options := sessionOptions(bot, conv)
	if options.Model.Provider == "" {
		return nil
	}
	provider, err := s.q.GetProvider(ctx, options.Model.Provider)
	if err != nil || !engine.IsCLIAPI(provider.Api) {
		return nil
	}
	binding, err := s.q.GetCliBinding(ctx, conv.ID)
	if err != nil || !binding.ExternalID.Valid || binding.ExternalID.String == "" {
		return nil
	}
	provider = s.cliBindingProvider(ctx, provider, binding)
	runnerID := cliRunnerID(provider)
	if binding.ProviderID != provider.ID || binding.ModelID != options.Model.ModelID ||
		binding.Command != provider.Command || binding.Runtime != provider.Args || binding.RunnerID != runnerID {
		return nil
	}
	forkedHistory, err := s.engine.CLIHistory(ctx, forkedRef, 0)
	if err != nil {
		return nil
	}
	lastEntryID, lastReqID, ok := forkedHistory.LastCLIInput()
	if !ok {
		return nil
	}
	missed, resumable := forkedHistory.Since(lastEntryID)
	if !resumable || missed.HasContext() {
		return nil
	}
	var through string
	if attempt, err := s.q.GetCliAttempt(ctx, lastReqID); err == nil {
		through = attempt.ForkAnchor
	}
	if through == "" {
		if binding.SeenInput == 0 || !conv.ExecutionID.Valid {
			return nil
		}
		srcHistory, err := s.engine.CLIHistory(ctx, engine.Ref{BotID: conv.BotID, ID: conv.ExecutionID.Int64}, 0)
		if err != nil || lastReqID != srcHistory.InputRequestID(binding.SeenInput) {
			return nil
		}
	}
	cliBinding := engine.CLIBinding{
		Command:    provider.Command,
		Runtime:    provider.Args,
		RunnerID:   binding.RunnerID,
		HostKey:    binding.HostKey,
		Cwd:        binding.Cwd,
		ExternalID: binding.ExternalID.String,
	}
	newExternalID, err := s.engine.ForkDexOAR(ctx, cliBinding, provider.ID, through)
	if err != nil {
		if !errors.Is(err, engine.ErrDexOARUnsupportedControl) {
			slog.WarnContext(ctx, "native CLI fork failed; falling back to handoff", "session", conv.ID, "err", err)
		}
		return nil
	}
	return &nativeCLIFork{
		binding: sqlc.CreateCliBindingParams{
			ProviderID: binding.ProviderID,
			HostKey:    binding.HostKey,
			RunnerID:   binding.RunnerID,
			Cwd:        binding.Cwd,
			ModelID:    binding.ModelID,
			Command:    binding.Command,
			Runtime:    binding.Runtime,
		},
		externalID:       newExternalID,
		seenInput:        lastEntryID,
		instructionsHash: binding.InstructionsHash,
	}
}

// moveNotice tells the user and the bot that a fork runs in environment to instead of from. A
// deleted environment shows its ID, because a fork is the way out of a session on it.
func (s *Service) moveNotice(ctx context.Context, from, to string) (string, error) {
	name := func(id string) (string, error) {
		if id == runner.LocalID {
			return id, nil
		}
		row, err := s.q.GetRunner(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return id, nil
		}
		return row.Name, err
	}
	fromName, err := name(from)
	if err != nil {
		return "", err
	}
	toName, err := name(to)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("This session moved from `%s` to `%s`. Session history was kept. Files and background tasks were not moved. Check that the files you need exist before continuing.", fromName, toName), nil
}
