package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func runnerSetupOffline(err error) bool {
	// A lost response to a path lookup cannot have delivered the prompt.
	return errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown)
}

var errRunnerPairingChanged = fmt.Errorf("%w: Runner pairing changed. Check the Runner before sending a new message", engine.ErrInvalidInput)

func checkRunnerPairing(ctx context.Context, q *sqlc.Queries, workdir, provider string, createdAt int64) error {
	if workdir == runner.LocalID && provider == runner.LocalID {
		return nil
	}
	stale, err := q.HasStaleRunnerPairing(ctx, sqlc.HasStaleRunnerPairingParams{
		Workdir: workdir, Provider: provider, CreatedAt: createdAt,
	})
	if stale {
		return errRunnerPairingChanged
	}
	return err
}

func (s *Service) checkCLIWorkdir(ctx context.Context, botID, workdir, provider string, createdAt int64) error {
	if err := runner.CheckRunnerAccess(ctx, s.q, botID, workdir); err != nil {
		return err
	}
	if err := checkRunnerPairing(ctx, s.q, workdir, provider, createdAt); err != nil {
		return err
	}
	if s.engine.RunnerOffline(ctx, botID, workdir) {
		return outbound.ErrOffline
	}
	return nil
}

func (s *Service) waitingForRunner(c Session) bool {
	s.coordinationMu.Lock()
	defer s.coordinationMu.Unlock()
	gate := s.delivery[c.ID]
	return gate != nil && (gate.turnOffline.Load() || c.RunningSince == 0 && gate.queuedOffline.Load())
}

func (s *Service) showRunnerWait(id int64, flag *atomic.Bool, waiting bool) {
	if flag.Swap(waiting) != waiting {
		s.activityChanged()
		s.signal(id)
	}
}

// Keep the native turn in its original queue position. A reconnect wakes all
// waiters. The backoff also catches revocations that have no online event.
func (s *Service) runUntilDispatch(ctx context.Context, request engine.CLIRequest, turn cliTurn, stream engine.CLIStream, anchor *string) (string, string) {
	id := turn.session.ID
	waiting := &s.sessionGate(id).turnOffline
	defer s.showRunnerWait(id, waiting, false)
	ctx = runner.WithSession(ctx, id)
	target := request.Target
	provider := cmp.Or(target.CliRunnerID, target.RunnerID)
	for delay := initialRetry; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
		s.coordinationMu.Lock()
		if s.runnerOnline == nil {
			s.runnerOnline = make(chan struct{})
		}
		online := s.runnerOnline
		s.coordinationMu.Unlock()
		if err := s.wakeDockerRunner(ctx, request.Ref.BotID, target.RunnerID); err != nil && !errors.Is(err, outbound.ErrOffline) {
			return "", err.Error()
		}
		err := s.checkCLIWorkdir(ctx, request.Ref.BotID, target.RunnerID, provider, turn.source.CreatedAt)
		if err == nil {
			answer, failure, offline := s.promptCLITurn(ctx, request, turn, stream, anchor)
			if !offline {
				return answer, failure
			}
		} else if !errors.Is(err, outbound.ErrOffline) {
			return "", err.Error()
		}
		if err := runner.CheckRunnerAccess(ctx, s.q, request.Ref.BotID, target.RunnerID); err != nil {
			return "", err.Error()
		}
		s.showRunnerWait(id, waiting, true)
		select {
		case <-ctx.Done():
		case <-online:
		case <-time.After(delay):
		}
	}
	return "", cliNotRun
}

// Recheck authority after opening the runtime. Commit before session.input so
// a crash with no reply can never cause a second dispatch.
func (s *Service) dispatchCLI(ctx context.Context, request engine.CLIRequest, turn cliTurn) error {
	ctx = runner.WithSession(ctx, turn.session.ID)
	workdir, provider := request.Target.RunnerID, turn.pin.RunnerID
	for _, id := range []string{workdir, provider} {
		if err := runner.CheckRunnerAccess(ctx, s.q, request.Ref.BotID, id); err != nil {
			return err
		}
	}
	if s.engine.RunnerOffline(ctx, request.Ref.BotID, workdir) || s.engine.RunnerOffline(ctx, request.Ref.BotID, provider) {
		return outbound.ErrOffline
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkAdmission(ctx, q, request.RequestID); err != nil {
		return errCLIDispatchDenied
	}
	for _, id := range []string{workdir, provider} {
		if err := runner.CheckRunnerAccess(ctx, q, request.Ref.BotID, id); err != nil {
			return err
		}
	}
	source, err := q.GetSubmission(ctx, request.RequestID)
	if err != nil || source.ChannelRevoked != 0 {
		return errCLIDispatchDenied
	}
	if source.Source == db.SourceWake && source.SourceKey.String == source.ID {
		if err := authorizeWake(ctx, q, source, request.Ref); err != nil {
			return errCLIDispatchDenied
		}
	}
	if err := checkRunnerPairing(ctx, q, workdir, provider, source.CreatedAt); err != nil {
		return err
	}
	if err := cliWrite(q.DispatchCliAttempt(ctx, request.RequestID)); err != nil {
		return errCLIDispatchDenied
	}
	if err := tx.Commit(); err != nil {
		return errCLIDispatchDenied
	}
	return nil
}

var errCLIDispatchDenied = errors.New("permission check failed before CLI dispatch. The CLI did not run this input")
