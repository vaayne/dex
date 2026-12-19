package bot

import (
	"context"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
)

// saveSettings stores the settings of the bot old. A change of its environment runs in one
// write transaction with the work check and the cwd reset: work that commits first blocks the
// change, and input that commits later runs in the new environment. Pending input that never
// reached native execution can wait through the change and run in the new environment; see
// session.Service.ChangeDefaultRunner. Sessions with an explicit Runner keep their selection.
func (s *Service) saveSettings(ctx context.Context, old sqlc.Bot, p sqlc.UpdateBotSettingsParams) error {
	if old.RunnerID == p.RunnerID {
		if err := s.q.UpdateBotSettings(ctx, p); err != nil {
			return err
		}
		if p.Avatar != AvatarUpload {
			if err := s.q.DeleteBotAvatarImage(ctx, old.ID); err != nil {
				return err
			}
		}
		s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
		return nil
	}
	if s.ChangeRunner == nil {
		return s.saveRunner(ctx, old, p, map[string]bool{})
	}
	return s.ChangeRunner(ctx, old.ID, func(movable map[string]bool) error {
		return s.saveRunner(ctx, old, p, movable)
	})
}

// saveRunner changes the environment of the bot old. Work in the sessions that follow the bot
// blocks the change, unless it is exactly the pending input in movable and each item is still
// movable.
func (s *Service) saveRunner(ctx context.Context, old sqlc.Bot, p sqlc.UpdateBotSettingsParams, movable map[string]bool) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	// Take the write lock first, so no input commits between the count and the update.
	if _, err := tx.ExecContext(ctx, "UPDATE bots SET id = id WHERE 0"); err != nil {
		return err
	}
	q := s.q.WithTx(tx)
	current, err := q.GetBot(ctx, old.ID)
	if err != nil {
		return err
	}
	if current.RunnerSandboxID != "" {
		return engine.ErrSandboxLoss
	}
	unknown, err := q.CountDefaultSessionUnknownProcesses(ctx, old.ID)
	if err != nil {
		return err
	}
	if unknown != 0 {
		return fmt.Errorf("%w: %d Process results are unknown; inspect the earlier Runner", ErrRunnerBusy, unknown)
	}
	n, err := q.CountDefaultSessionWork(ctx, old.ID)
	if err != nil {
		return err
	}
	if n == 0 && (movable == nil || len(movable) != 0) {
		// Work can finish without the admission fence. An empty queue now does not
		// turn a declined or different preflight into proof of native idleness.
		return fmt.Errorf("%w: work changed during the Runner check; try again", ErrRunnerBusy)
	}
	if n > 0 {
		// Do not change the model of input that is already waiting.
		if old.ModelProvider != p.ModelProvider || old.ModelID != p.ModelID {
			return fmt.Errorf("%w: change the Runner and model separately while input waits", ErrRunnerBusy)
		}
		moves, err := movesPending(ctx, q, old.ID, n, movable)
		if err != nil {
			return err
		}
		if !moves {
			return fmt.Errorf("%w: wait for %d items to end, or stop them", ErrRunnerBusy, n)
		}
	}
	if err := q.UpdateBotSettings(ctx, p); err != nil {
		return err
	}
	if p.Avatar != AvatarUpload {
		if err := q.DeleteBotAvatarImage(ctx, old.ID); err != nil {
			return err
		}
	}
	if err := q.ClearDefaultSessionCwd(ctx, old.ID); err != nil {
		return err
	}
	if err := q.ClearDefaultAutomationCwd(ctx, old.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	return nil
}

// movesPending reports whether the n items of work are exactly the pending input in movable, and
// each item is still movable. It reads in the caller's writer transaction.
func movesPending(ctx context.Context, q *sqlc.Queries, botID string, n int64, movable map[string]bool) (bool, error) {
	if len(movable) == 0 || n != int64(len(movable)) {
		return false, nil
	}
	pending, err := q.ListDefaultSessionPending(ctx, botID)
	if err != nil || len(pending) != len(movable) {
		return false, err
	}
	for _, p := range pending {
		if !movable[p.ID] || !session.MovableInput(p) {
			return false, nil
		}
	}
	return true, nil
}
