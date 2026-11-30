package bot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/session"
)

// saveSettings stores the settings of the bot old. A change of its environment runs in one
// write transaction with the work check and the cwd reset: input and background commands that
// commit first block the change, and input that commits later runs in the new environment. The
// sessions that select an environment explicitly keep it, because a session selects only local
// or SSH, which keep no per-bot state.
func (s *Service) saveSettings(ctx context.Context, old sqlc.Bot, p sqlc.UpdateBotSettingsParams) (err error) {
	if old.RunnerID == p.RunnerID {
		return s.q.UpdateBotSettings(ctx, p)
	}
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
	n, err := q.CountDefaultSessionWork(ctx, old.ID)
	if err != nil {
		return err
	}
	if n > 0 {
		work, err := defaultSessionWork(ctx, q, old.ID, n)
		if err != nil {
			return err
		}
		return &RunnerBusyError{Work: work}
	}
	if err := q.UpdateBotSettings(ctx, p); err != nil {
		return err
	}
	if err := q.ClearDefaultSessionCwd(ctx, old.ID); err != nil {
		return err
	}
	if err := q.ClearDefaultAutomationCwd(ctx, old.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RunnerBusyError is ErrRunnerBusy with the work that the guard counted.
type RunnerBusyError struct {
	Work session.RunnerWork
}

func (e *RunnerBusyError) Error() string {
	return fmt.Sprintf("%v: wait for %d items to end, or stop them", ErrRunnerBusy, e.Work.Count)
}

func (e *RunnerBusyError) Unwrap() error { return ErrRunnerBusy }

// RunnerWork reads the work that blocks a change of the default Runner of bot id now. It reads
// the count and the lists in one read transaction, as the guard does, and writes nothing.
func (s *Service) RunnerWork(ctx context.Context, id string) (work session.RunnerWork, err error) {
	if _, err := s.q.GetBot(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return work, ErrNotFound
	} else if err != nil {
		return work, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return work, err
	}
	defer func() { err = errors.Join(err, tx.Rollback()) }()
	q := s.q.WithTx(tx)
	n, err := q.CountDefaultSessionWork(ctx, id)
	if err != nil || n == 0 {
		return session.RunnerWork{}, err
	}
	return defaultSessionWork(ctx, q, id, n)
}

// defaultSessionWork lists the n items that CountDefaultSessionWork counted, in the same
// transaction, up to session.MaxRunnerBlockers of each kind.
func defaultSessionWork(ctx context.Context, q *sqlc.Queries, botID string, n int64) (session.RunnerWork, error) {
	work := session.RunnerWork{Count: n}
	var err error
	if work.Inputs, err = q.ListDefaultSessionInputs(ctx, sqlc.ListDefaultSessionInputsParams{BotID: botID, RowLimit: session.MaxRunnerBlockers}); err != nil {
		return work, err
	}
	if work.Processes, err = q.ListDefaultSessionProcesses(ctx, sqlc.ListDefaultSessionProcessesParams{BotID: botID, RowLimit: session.MaxRunnerBlockers}); err != nil {
		return work, err
	}
	work.Stops, err = q.ListDefaultSessionStops(ctx, sqlc.ListDefaultSessionStopsParams{BotID: botID, RowLimit: session.MaxRunnerBlockers})
	return work, err
}
