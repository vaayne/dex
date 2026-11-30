package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// ErrAlreadyStarted means the input entered native execution, or it finished. It keeps running.
var ErrAlreadyStarted = errors.New("the message already started")

// ErrNotBeforeAdmission means a withdrawal before admission did not take the message: native
// execution can have a record of it, dex could not check, or a Stop or the session holds it.
// Nothing changed.
var ErrNotBeforeAdmission = errors.New("the message is not waiting before admission now; open the session to see it")

// WithdrawnMessage is the content of an input that did not run. The caller can send it again.
type WithdrawnMessage struct {
	ID          string
	Content     string
	Attachments []engine.Attachment
}

// Withdraw removes one queued message of a writable session. Native execution decides whether the
// input is still queued; the receipt then settles as withdrawn and keeps its request ID and
// source key. A repeated call returns the same message.
func (s *Service) Withdraw(ctx context.Context, botID string, sessionID int64, id string) (WithdrawnMessage, error) {
	return s.withdrawInput(ctx, botID, sessionID, id, false)
}

// WithdrawBeforeAdmission is Withdraw for recovery. It takes only a pending message that native
// execution has no record of, and it never aborts native input. Under the delivery lock no
// admission can start, so the native check stays true until the receipt write. Any other state,
// or a failed check, returns ErrNotBeforeAdmission and changes nothing. A repeated call returns
// the same message.
func (s *Service) WithdrawBeforeAdmission(ctx context.Context, botID string, sessionID int64, id string) (WithdrawnMessage, error) {
	return s.withdrawInput(ctx, botID, sessionID, id, true)
}

func (s *Service) withdrawInput(ctx context.Context, botID string, sessionID int64, id string, beforeAdmission bool) (WithdrawnMessage, error) {
	c, err := s.Get(ctx, botID, sessionID)
	if err != nil {
		return WithdrawnMessage{}, err
	}
	if !c.Writable {
		return WithdrawnMessage{}, ErrNotFound
	}
	unlock, err := s.lockSession(ctx, sessionID)
	if err != nil {
		return WithdrawnMessage{}, err
	}
	defer unlock()
	// Lease confirmation waits for the withdrawal, including its receipt update.
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	if s.leaseUntil.Load() != 0 {
		return WithdrawnMessage{}, engine.ErrMaintenance
	}
	sub, err := s.q.GetSubmission(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (sub.SessionID != sessionID || sub.Kind != "message")) {
		return WithdrawnMessage{}, ErrNotFound
	}
	if err != nil {
		return WithdrawnMessage{}, err
	}
	switch {
	case sub.Status == "unanswered" && sub.Reason.String == "withdrawn":
		return s.withdrawnMessage(ctx, sub)
	case sub.Status != "pending" && (sub.Status != "unanswered" || sub.Reason.String != "aborted"):
		return WithdrawnMessage{}, ErrAlreadyStarted
	case beforeAdmission && sub.Status != "pending":
		// A native abort settled the receipt, so native execution has a record of it.
		return WithdrawnMessage{}, ErrNotBeforeAdmission
	}
	// A decided action question already ran its action or refused it. Withdrawal cannot undo that.
	switch decided, err := s.q.GetQuestionByAnswer(ctx, sql.NullString{String: id, Valid: true}); {
	case err == nil && decided.Outcome.Valid:
		return WithdrawnMessage{}, ErrAlreadyStarted
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return WithdrawnMessage{}, err
	}
	// Without a native conversation the input cannot have been admitted. The delivery lock keeps
	// admission from starting meanwhile.
	conv, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return WithdrawnMessage{}, err
	}
	if beforeAdmission {
		ok, err := s.withdrawableBeforeAdmission(ctx, botID, sub, conv)
		if err != nil {
			return WithdrawnMessage{}, err
		}
		if !ok {
			return WithdrawnMessage{}, ErrNotBeforeAdmission
		}
		if recorded, err := s.nativeRecord(ctx, conv, id); err != nil || recorded {
			reason := "native_record"
			if err != nil {
				reason = admissionRetryReason(err)
			}
			receiptTrace(sessionID, id).InfoContext(ctx, "session input", "phase", "withdrawal_refused", "reason", reason)
			return WithdrawnMessage{}, ErrNotBeforeAdmission
		}
	} else if conv.ExecutionID.Valid {
		outcome, err := s.engine.Withdraw(ctx, engine.Ref{BotID: botID, ID: conv.ExecutionID.Int64}, id)
		if err != nil {
			return WithdrawnMessage{}, err
		}
		if outcome == engine.Placed {
			return WithdrawnMessage{}, ErrAlreadyStarted
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WithdrawnMessage{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	now := sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}
	var changed int64
	if beforeAdmission {
		changed, err = q.WithdrawSubmissionBeforeAdmission(ctx, sqlc.WithdrawSubmissionBeforeAdmissionParams{ID: id, Now: now})
	} else {
		changed, err = q.WithdrawSubmission(ctx, sqlc.WithdrawSubmissionParams{ID: id, Now: now})
	}
	if err != nil {
		return WithdrawnMessage{}, err
	}
	switch {
	case changed == 0 && beforeAdmission:
		// A Stop or a settlement took the input first.
		return WithdrawnMessage{}, ErrNotBeforeAdmission
	case changed == 0:
		// A settlement that raced with the withdrawal ran the input.
		return WithdrawnMessage{}, ErrAlreadyStarted
	}
	if conv.ParentID.Valid {
		if err := q.ProjectTaskChildSession(ctx, conv.ID); err != nil {
			return WithdrawnMessage{}, err
		}
	}
	if err := reopenQuestion(ctx, q, id); err != nil {
		return WithdrawnMessage{}, err
	}
	if err := tx.Commit(); err != nil {
		return WithdrawnMessage{}, err
	}
	receiptTrace(sessionID, id).InfoContext(ctx, "session input", "phase", "settled", "reason", "withdrawn")
	s.sessionGate(sessionID).acpBlocked.Store(false)
	s.signal(sessionID)
	return s.withdrawnMessage(ctx, sub)
}

// withdrawnMessage returns what the user typed. An answer drops the question wrapper that the
// model reads.
func (s *Service) withdrawnMessage(ctx context.Context, sub sqlc.Submission) (WithdrawnMessage, error) {
	out := WithdrawnMessage{ID: sub.ID, Content: sub.Content}
	switch question, err := s.q.GetQuestionByAnswer(ctx, sql.NullString{String: sub.ID, Valid: true}); {
	case err == nil:
		out.Content = strings.TrimPrefix(sub.Content, answerPrefix+question.Text+"\n")
	case !errors.Is(err, sql.ErrNoRows):
		return WithdrawnMessage{}, err
	}
	if err := json.Unmarshal([]byte(sub.Attachments), &out.Attachments); err != nil {
		return WithdrawnMessage{}, err
	}
	return out, nil
}
