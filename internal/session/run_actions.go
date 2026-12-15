package session

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// ErrNothingToCompact means that the session has never run, so it has no context to compact.
var ErrNothingToCompact = errors.New("the session has no context to compact")

// ErrNothingToContinue means that the session has never run, so there is no run to continue.
var ErrNothingToContinue = errors.New("the session has no run to continue")

// Continue runs a writable session again on its current context, for example after a failed or
// stopped run. It sends no new message. A retry with the same request ID starts nothing new. It
// returns engine.ErrBusy while the session runs.
func (s *Service) Continue(ctx context.Context, botID string, sessionID int64, requestID string) error {
	return s.runAction(ctx, botID, sessionID, requestID, nil)
}

// Compact summarizes the older context of a writable session. It also works while the session runs; the
// summary joins the context at the run's next boundary. The transcript shows the progress and the
// outcome. Instructions say what the summary must keep. An ACP session uses the compact command of its
// CLI, because the CLI owns its context.
func (s *Service) Compact(ctx context.Context, botID string, sessionID int64, instructions, requestID string) error {
	return s.compactAs(ctx, botID, sessionID, instructions, requestID, true)
}

// compactAs compacts a session on behalf of a caller. An ACP compaction reaches the CLI as an input
// of its session, so only an Owner input may ask for it: that input runs the next turn, and the next
// turn must not hold more authority than the turn that asked. A delegated caller would otherwise turn
// a child's next turn into an Owner turn, with the Owner tools that follow from it.
func (s *Service) compactAs(ctx context.Context, botID string, sessionID int64, instructions, requestID string, owner bool) error {
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return err
	}
	if options.ACP {
		if !owner {
			return ErrAcpCompactOwner
		}
		return s.submitAcpCompact(ctx, conv, options, instructions, requestID)
	}
	return s.runAction(ctx, botID, sessionID, requestID, &instructions)
}

// Only Continue starts new work. Compact can summarize an existing delivery,
// including when the Owner supplied no instructions.
func (s *Service) runAction(ctx context.Context, botID string, sessionID int64, requestID string, compact *string) error {
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	release, err := s.enterNative(botID)
	if err != nil {
		return fmt.Errorf("%w: %w", engine.ErrBusy, err)
	}
	defer release()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	conv, err := s.nonDreamSession(ctx, botID, sessionID)
	if err != nil {
		return err
	}
	if compact == nil {
		if scoped, err := inDelivery(ctx, s.q, conv); err != nil || scoped {
			return cmp.Or(err, ErrTaskConflict)
		}
	}
	if conv.AbortPending != 0 {
		return ErrSessionBusy
	}
	if !conv.ExecutionID.Valid {
		if compact == nil {
			return ErrNothingToContinue
		}
		return ErrNothingToCompact
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	input, err := s.apiActionInput(ctx, bot, conv)
	if err != nil {
		return err
	}
	ref := engine.Ref{BotID: botID, ID: conv.ExecutionID.Int64}
	if compact == nil {
		input.Changed = s.activityChanged
		err = s.engine.Continue(ctx, ref, requestID, input)
	} else {
		instructions := *compact
		if requestID != "" {
			result, err := json.Marshal(compactResult{Instructions: instructions})
			if err != nil {
				return err
			}
			created, err := s.q.CreateOperation(ctx, sqlc.CreateOperationParams{Key: requestID, BotID: botID, SessionID: sessionID, Action: "compact", Result: string(result)})
			if err != nil {
				return err
			}
			if created == 0 {
				receipt, err := s.q.GetOperation(ctx, requestID)
				if err != nil {
					return err
				}
				var prior compactResult
				if receipt.Action != "compact" || receipt.SessionID != sessionID ||
					json.Unmarshal([]byte(receipt.Result), &prior) != nil || prior.Instructions != instructions {
					return ErrOperationID
				}
			}
		}
		err = s.engine.Compact(ctx, ref, instructions, requestID, input)
	}
	if err == nil {
		s.signal(sessionID)
	}
	return err
}

func (s *Service) apiActionInput(ctx context.Context, bot sqlc.Bot, conv sqlc.Session) (engine.Input, error) {
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return engine.Input{}, err
	}
	if options.ACP {
		return engine.Input{}, ErrAcpAction
	}
	input, err := inputForSession(ctx, s.q, conv, options)
	input.Kind, input.Origin = "message", "web"
	return input, err
}

// compactResult is the operation result of a compaction, keyed by the request ID.
type compactResult struct {
	Instructions string `json:"instructions"`
}
