package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// MovableInput reports whether pending input p can wait through a change of its bot's default
// Runner and run in the new Runner: a person's text message that dex never marked admitted, that
// no Stop holds, that a parent session did not send, and that has no attachments. Native state
// must also have no record of it; see ChangeDefaultRunner.
func MovableInput(p sqlc.ListDefaultSessionPendingRow) bool {
	return p.Kind == "message" && p.Producer == ProducerUser && !p.AdmittedAt.Valid && p.StopRequested == 0 &&
		!p.ParentRequestID.Valid && noAttachments(p.Attachments)
}

func noAttachments(stored string) bool {
	return stored == "" || stored == "[]" || stored == "null"
}

// ChangeDefaultRunner runs commit, the settings transaction that changes the default Runner of
// botID to runnerID ("" for local). It holds the bot's fence, so no admission, Continue, Compact,
// or Monitor check of the bot runs meanwhile, and it fails fast while one runs. It never waits
// for or opens a Runner, and it holds no control transaction during native reads.
//
// When all pending input of the Sessions that follow the bot is movable, native execution has no
// record of it, and no native task or submission runs outside explicit selections, commit gets
// the IDs of that input. commit must check again in its writer that exactly this input is pending
// and refuse otherwise. When the input cannot move, commit gets nil and keeps the existing guard.
// After a commit the moved input keeps its Session, request ID, receipt, and order. The caller's
// Runner change callback refreshes the runtime and wakes admission.
func (s *Service) ChangeDefaultRunner(ctx context.Context, botID, runnerID string, commit func(movable map[string]bool) error) error {
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	fence := s.botFence(botID)
	if !fence.TryLock() {
		return fmt.Errorf("%w: the bot is admitting input or checking a Monitor; try again", engine.ErrBusy)
	}
	movable, err := s.movableInputs(ctx, botID, runnerID)
	if err == nil {
		err = commit(movable)
	}
	fence.Unlock()
	return err
}

// movableInputs returns the pending input of botID that can move to runnerID, or nil when any of
// it cannot. It returns an error when native state is busy or unknown.
func (s *Service) movableInputs(ctx context.Context, botID, runnerID string) (map[string]bool, error) {
	pending, err := s.q.ListDefaultSessionPending(ctx, botID)
	if err != nil {
		return nil, err
	}
	work, err := s.q.CountDefaultSessionWork(ctx, botID)
	if err != nil {
		return nil, err
	}
	// Other work, such as Processes and Stops, keeps the existing guard.
	if work != int64(len(pending)) {
		return nil, nil
	}
	unknown, err := s.q.CountDefaultSessionUnknownProcesses(ctx, botID)
	if err != nil || unknown != 0 {
		return nil, err
	}
	movable := make(map[string]bool, len(pending))
	requests := map[int64][]string{}
	checked := map[int64]bool{}
	for _, p := range pending {
		if !MovableInput(p) {
			return nil, nil
		}
		if !checked[p.SessionID] {
			checked[p.SessionID] = true
			if ok, err := s.admitsIn(ctx, botID, runnerID, p.SessionID); err != nil || !ok {
				return nil, err
			}
		}
		movable[p.ID] = true
		if p.ExecutionID.Valid {
			requests[p.ExecutionID.Int64] = append(requests[p.ExecutionID.Int64], p.ID)
		}
	}
	executions, err := s.q.ListBotExecutions(ctx, botID)
	if err != nil {
		return nil, err
	}
	pinned := map[int64]bool{}
	followed := false
	for _, e := range executions {
		if e.RunnerID != "" {
			pinned[e.ExecutionID.Int64] = true
		} else {
			followed = true
		}
	}
	// A cold Bot can hold native-only work even when the control queue is empty.
	if err := s.engine.RunnerChangeIdle(ctx, botID, pinned, requests, !followed); err != nil {
		return nil, err
	}
	return movable, nil
}

// admitsIn reports whether Session id can admit input when its bot uses runnerID. A local ACP
// provider needs the local Runner; its input would end unanswered elsewhere.
func (s *Service) admitsIn(ctx context.Context, botID, runnerID string, id int64) (bool, error) {
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return false, err
	}
	conv, err := s.q.GetSession(ctx, id)
	if err != nil {
		return false, err
	}
	bot.RunnerID = runnerID
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return false, err
	}
	err = checkConfiguredAcpRunner(ctx, s.q, options)
	if errors.Is(err, ErrAcpRunner) {
		return false, nil
	}
	return err == nil, err
}
