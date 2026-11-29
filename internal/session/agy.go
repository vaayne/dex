package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

const (
	agyRuntime  = "agy"
	agyStoreErr = "could not save or read the local agy turn outcome"
)

var (
	ErrAgyControl  = errors.New("the binding of an agy child cannot change; send a new text message to continue")
	ErrAgyDisabled = errors.New("local agy child sessions are disabled")
	errAgyOwner    = errors.New("agy requires a live owner message in a separate Web session")
)

func requireAgyEnabled(ctx context.Context, q *sqlc.Queries) error {
	enabled, err := q.LocalAgyEnabled(ctx)
	if err == nil && enabled != 1 {
		return ErrAgyDisabled
	}
	return err
}

func directAgyInput(p sqlc.Submission) bool {
	return p.Kind == "message" && p.Origin == "web" && p.Producer == ProducerUser && !p.SourceKey.Valid && p.ReplyChannel == "" && p.ReplyPeer == ""
}

// Main mixes channel and Web context. A fork can also carry channel history.
// Neither can give a local CLI work. Check every input placed in the caller's
// run, since native steering can add another source to that run.
func authorizeAgySource(ctx context.Context, q *sqlc.Queries, parent sqlc.Session, r engine.TaskContext) error {
	if !strings.HasPrefix(parent.ChannelKey, sessionPrefix) || parent.ParentID.Valid || parent.ForkedFrom.Valid ||
		len(r.RunInputIDs) == 0 || r.RunInputIDs[0] != r.SourceRequestID {
		return errAgyOwner
	}
	for _, id := range r.RunInputIDs {
		p, err := q.GetSubmission(ctx, id)
		if err != nil || p.SessionID != parent.ID || p.Status != "pending" || p.StopRequested != 0 || !directAgyInput(p) {
			return errAgyOwner
		}
	}
	return nil
}

func authorizeAgy(ctx context.Context, q *sqlc.Queries, parent sqlc.Session, r engine.TaskContext) error {
	if err := requireAgyEnabled(ctx, q); err != nil {
		return err
	}
	return authorizeAgySource(ctx, q, parent, r)
}

func eligibleAgyInput(p sqlc.Submission) bool {
	if p.Attachments != "null" && p.Attachments != "[]" {
		return false
	}
	return directAgyInput(p) || (p.Kind == "message" && p.Origin == "task" && p.Producer == ProducerSubSession && p.ParentRequestID.Valid)
}

func agyMessage(ctx context.Context, q *sqlc.Queries, m Message, origin string, channelInput, deferred bool) error {
	if err := requireAgyEnabled(ctx, q); err != nil {
		return err
	}
	if origin != "web" || channelInput || deferred {
		return errAgyOwner
	}
	if len(m.Attachments) != 0 || m.AnswersQuestion != "" || m.TaskID != "" || m.Settings != (Settings{}) {
		return fmt.Errorf("%w: agy accepts plain text and does not support steering", engine.ErrInvalidInput)
	}
	if err := checkMessage(m.Content); err != nil {
		return errors.Join(engine.ErrInvalidInput, err)
	}
	return nil
}

// RunAgyTurn receives the ID of one placed native input, not a model message.
// The attempt belongs to that input even if PiG runs its request hook again.
func (s *Service) RunAgyTurn(ctx context.Context, ref engine.Ref, id string) (answer, failure string) {
	conv, binding, receipt, err := s.claimAgyTurn(ctx, ref, id)
	if err != nil {
		switch {
		case errors.Is(err, ErrAgyDisabled), errors.Is(err, errAgyOwner):
			return "", err.Error()
		default:
			return "", agyStoreErr
		}
	}
	if receipt.SubmissionID != "" {
		return receipt.Answer.String, agyFailure(receipt)
	}
	p, err := s.q.GetSubmission(ctx, id)
	if err != nil {
		return "", agyStoreErr
	}
	pin := engine.AgyBinding{HostKey: binding.HostKey, Cwd: conv.Cwd, ExternalID: binding.ExternalID.String, CreationStarted: binding.CreationStarted != 0, ProcessGroup: int(binding.ProcessGroup)}
	setGroup := func(ctx context.Context, prior, next int) error {
		return requireAgyWrite(s.q.SetAgyProcessGroup(ctx, sqlc.SetAgyProcessGroupParams{
			SessionID: conv.ID, PriorGroup: int64(prior), NextGroup: int64(next),
		}))
	}
	answer, failure = s.engine.PromptAgy(ctx, pin, p.Content, setGroup, func(ctx context.Context) error {
		return requireAgyWrite(s.q.ClaimAgyCreation(ctx, conv.ID))
	}, func(ctx context.Context, externalID string) error {
		return requireAgyWrite(s.q.ConfirmAgyCreation(ctx, sqlc.ConfirmAgyCreationParams{
			SessionID: conv.ID, ExternalID: sql.NullString{String: externalID, Valid: true},
		}))
	})
	save := ctx
	if failure == "" {
		// end_turn confirmed the answer before cleanup. Stop still controls
		// the submission and its projection, not this record of the CLI outcome.
		var cancel context.CancelFunc
		save, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	} else if ctx.Err() != nil {
		return "", engine.AgyUnknownOutcome
	}
	if err := requireAgyWrite(s.q.FinishAgyAttempt(save, sqlc.FinishAgyAttemptParams{
		SubmissionID: id, Answer: sql.NullString{String: answer, Valid: failure == ""}, Failure: sql.NullString{String: failure, Valid: failure != ""},
	})); err != nil {
		return "", engine.AgyUnknownOutcome
	}
	return answer, failure
}

func requireAgyWrite(n int64, err error) error {
	if err == nil && n != 1 {
		err = errors.New(agyStoreErr)
	}
	return err
}

func agyFailure(receipt sqlc.AgyAttempt) string {
	if receipt.Answer.Valid {
		return ""
	}
	if receipt.Failure.Valid {
		return receipt.Failure.String
	}
	return engine.AgyUnknownOutcome
}

func (s *Service) agyTurnFailure(ctx context.Context, id string) (string, error) {
	receipt, err := s.q.GetAgyAttempt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "Local agy did not run this input.", nil
	}
	if err != nil {
		return "", err
	}
	if receipt.Answer.Valid {
		return "Dex could not project the confirmed agy answer.", nil
	}
	return agyFailure(receipt), nil
}

// A write transaction orders the claim with opt-out and Stop. No native or
// process calls run while the database writer is held.
func (s *Service) claimAgyTurn(ctx context.Context, ref engine.Ref, id string) (conv sqlc.Session, binding sqlc.AgyBinding, receipt sqlc.AgyAttempt, err error) {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return conv, binding, receipt, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err = q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if err != nil || conv.Runtime != agyRuntime || !conv.ParentID.Valid || conv.RunnerID != runner.LocalID {
		return conv, binding, receipt, errAgyOwner
	}
	p, err := q.GetSubmission(ctx, id)
	if err != nil || p.SessionID != conv.ID || p.Status != "pending" || p.StopRequested != 0 || !eligibleAgyInput(p) {
		return conv, binding, receipt, errAgyOwner
	}
	receipt, err = q.GetAgyAttempt(ctx, id)
	if !errors.Is(err, sql.ErrNoRows) {
		return conv, binding, receipt, err
	}
	if err = db.RequireActive(ctx, q, conv.BotID); err != nil {
		return conv, binding, receipt, errAgyOwner
	}
	if err = requireAgyEnabled(ctx, q); err != nil {
		return conv, binding, receipt, err
	}
	binding, err = q.GetAgyBinding(ctx, conv.ID)
	if err == nil {
		err = q.ClaimAgyAttempt(ctx, id)
	}
	if err == nil {
		err = tx.Commit()
	}
	return conv, binding, receipt, err
}
