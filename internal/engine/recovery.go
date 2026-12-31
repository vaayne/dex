package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/vaayne/dex/harness/durable"
)

// RecoveryState is how far native execution got with one input.
type RecoveryState string

const (
	// RecoveryAbsent means native execution has no input with this request ID.
	RecoveryAbsent RecoveryState = "absent"
	// RecoveryQueued means the input waits in the inbox and never ran.
	RecoveryQueued RecoveryState = "queued"
	// RecoveryPlaced means the input entered a run that has not ended.
	RecoveryPlaced RecoveryState = "placed"
	// RecoverySettled means the input has an outcome.
	RecoverySettled RecoveryState = "settled"
)

// Recovered is the committed native state of one input. Outcome is set only when State is
// RecoverySettled.
type Recovered struct {
	State   RecoveryState
	Outcome Outcome
}

// RecoveryOutcome reads a committed input before any Harness can resume. It never admits work.
func (a *Bots) RecoveryOutcome(ctx context.Context, ref Ref, requestID string) (_ Recovered, resultErr error) {
	if !botIDPattern.MatchString(ref.BotID) || ref.ID <= 0 || requestID == "" {
		return Recovered{}, fmt.Errorf("%w: recovery input", ErrInvalidInput)
	}
	if err := a.begin(""); err != nil {
		return Recovered{}, err
	}
	defer a.end("")
	a.mu.Lock()
	if len(a.resources) != 0 || len(a.opening) != 0 {
		a.mu.Unlock()
		return Recovered{}, errors.New("recovery must precede opening bots")
	}
	a.mu.Unlock()
	store, _, err := a.ensureShared(ctx)
	if err != nil {
		return Recovered{}, err
	}
	owner, err := a.owner(ctx, durable.ConversationID(ref.ID))
	switch {
	case errors.Is(err, errOwnerNotFound):
		return Recovered{State: RecoveryAbsent}, nil
	case err != nil:
		return Recovered{}, err
	case owner != ref.BotID:
		return Recovered{State: RecoveryAbsent}, nil
	}
	record, err := store.SubmissionByRequest(ctx, durable.ConversationID(ref.ID), requestID)
	if err != nil {
		return Recovered{}, err
	}
	if record == nil {
		return Recovered{State: RecoveryAbsent}, nil
	}
	if record.Status == durable.SubmissionQueued {
		return Recovered{State: RecoveryQueued}, nil
	}
	if record.Status == durable.SubmissionPlaced {
		return Recovered{State: RecoveryPlaced}, nil
	}
	outcome := Outcome{Status: string(record.Status)}
	if record.Reason != nil {
		outcome.Reason = *record.Reason
	}
	if record.Status == durable.SubmissionDone && record.Type == durable.SubmissionTypeInput {
		if record.Answer == nil {
			return Recovered{}, errors.New("completed native input has no answer")
		}
		outcome.AnswerID = int64(*record.Answer)
		entry, err := store.Entry(ctx, *record.Answer)
		if err != nil {
			return Recovered{}, err
		}
		if entry == nil {
			return Recovered{}, errors.New("completed native input has no answer entry")
		}
		outcome.Answer = answerText(entry.Entry.Model)
		runInputs, err := runInputIDsForAnswer(storeEntryScanner{ctx: ctx, store: store}, durable.ConversationID(ref.ID), *record.Answer)
		if err != nil {
			slog.Warn("resolve recovered run input membership", "agent", ref.BotID, "conversation", ref.ID, "answer_id", *record.Answer, "error", err)
			runInputs = nil
		}
		outcome.RunInputIDs = runInputs
	}
	return Recovered{State: RecoverySettled, Outcome: outcome}, nil
}

type storeEntryScanner struct {
	ctx   context.Context
	store durable.Storage
}

func (s storeEntryScanner) ScanEntries(q durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	return s.store.ScanEntries(s.ctx, q, limit, cursor)
}

func (s storeEntryScanner) SubmissionByRequest(convID durable.ConversationID, reqID string) (*durable.SubmissionRecord, error) {
	return s.store.SubmissionByRequest(s.ctx, convID, reqID)
}
