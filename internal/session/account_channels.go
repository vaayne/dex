package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
)

// AccountChannelExecution binds channel receipts and replies to their initiating account.
type AccountChannelExecution struct {
	Check  func(context.Context, *sqlc.Queries, sqlc.Session, string, string, ChannelContext, string) error
	Submit func(context.Context, sqlc.Session, engine.Input, string) (*engine.Submission, error)
	Denied error
}

func (s *Service) ConfigureAccountChannels(execution AccountChannelExecution) {
	s.accountChannels = &execution
}

func (s *Service) AcceptAccountChannelMessage(ctx context.Context, user, bot, runtime, peer, source, grant string, message Message) error {
	if s.accountChannels == nil || source == "" || message.ChannelContext.AccountID == "" || !isChannelOrigin(peer) ||
		len(message.Attachments) > 10 || (strings.TrimSpace(message.Content) == "" && len(message.Attachments) == 0 && strings.TrimSpace(message.ChannelNote) == "") {
		return ErrChannelUnauthorized
	}
	if message.ReplyTo != "" && message.AnswersQuestion == "" {
		switch id, err := s.q.GetQuestionByMessage(ctx, sqlc.GetQuestionByMessageParams{BotID: bot, Peer: peer, RemoteID: message.ReplyTo}); {
		case err == nil:
			message.AnswersQuestion = id
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	err := s.acceptAccountChannelMessage(ctx, user, bot, runtime, peer, source, grant, message)
	if errors.Is(err, ErrQuestionClosed) && message.AnswersQuestion != "" && !message.QuestionOnly {
		message.AnswersQuestion = ""
		err = s.acceptAccountChannelMessage(ctx, user, bot, runtime, peer, source, grant, message)
	}
	return err
}

func (s *Service) acceptAccountChannelMessage(ctx context.Context, user, bot, runtime, peer, source, grant string, message Message) error {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	identity := sqlc.Session{UserID: user, BotID: bot}
	if err := s.accountChannels.Check(ctx, q, identity, runtime, peer, message.ChannelContext, grant); err != nil {
		return err
	}
	if id, err := SubmissionSourceIn(ctx, q, user, source); err != nil || id != "" {
		return err
	}
	now := s.now().UnixMilli()
	var conv sqlc.Session
	if message.AnswersQuestion != "" {
		_, targetConv, err := s.QuestionAnswerableFromChannel(ctx, q, bot, peer, message.ChannelContext, message.AnswersQuestion)
		if err != nil {
			return err
		}
		if targetConv.UserID != user {
			return s.accountChannels.Denied
		}
		conv = targetConv
	} else {
		conv, err = q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: bot, UserID: user, ChannelKey: MainKey, CreatedAt: now})
		if err != nil {
			return err
		}
	}
	if message.SpeechSource != "" || message.AlbumSource != "" {
		if s.checkStagedInputIn == nil {
			return fmt.Errorf("%w: staged input check is unavailable", errSessionInvalid)
		}
		if err := s.checkStagedInputIn(ctx, q, runtime, peer, message); err != nil {
			return err
		}
	}
	content := message.Content
	if message.AnswersQuestion == "" && message.ChannelNote != "" {
		content = strings.TrimSpace(content + "\n\n" + message.ChannelNote)
	}
	var decision answerDecision
	answers := false
	if message.AnswersQuestion != "" {
		decision, err = s.answerContent(ctx, tx, q, conv.BotID, conv.ID, message.AnswersQuestion, message.Content, peer, deleteReservation{})
		if err != nil {
			return err
		}
		content = decision.Content
		answers = true
	}
	files, err := json.Marshal(message.Attachments)
	if err != nil {
		return err
	}
	actor, err := json.Marshal(message.ChannelContext)
	if err != nil {
		return err
	}
	id := uuid.NewV7().String()
	received := now
	earlier := ChannelReceiptAt(ctx)
	if message.SpeechSource != "" || message.AlbumSource != "" {
		earlier = cmp.Or(message.ReceivedAt, earlier)
	}
	if earlier > 0 && earlier < received {
		received = earlier
	}
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: id, SessionID: conv.ID, Content: content, Attachments: string(files), Origin: peer,
		SourceKey: sql.NullString{String: source, Valid: true}, Source: db.SourceUser, ChannelContext: string(actor),
		WhenBusy: message.WhenBusy, CreatedAt: now, ReceivedAt: received,
	}); err != nil {
		return err
	}
	if answers {
		bound, err := q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{ID: message.AnswersQuestion, BotID: conv.BotID, SessionID: conv.ID, SubmissionID: sql.NullString{String: id, Valid: true}, Outcome: decision.Outcome})
		if err != nil {
			return err
		}
		if bound == 0 {
			return ErrQuestionClosed
		}
		if err := q.CancelPendingQuestionOutboxBySource(ctx, sql.NullString{String: decision.SourceSubmissionID, Valid: true}); err != nil {
			return err
		}
	}
	if err := q.SaveAccountChannelInput(ctx, sqlc.SaveAccountChannelInputParams{SubmissionID: id, RuntimeID: runtime, AccountGrant: grant}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.channelIntake != nil && source != "" && message.ChannelContext.MessageID != "" && !message.QuestionOnly {
		s.channelIntake(runtime, peer, id, message.ChannelContext)
	}
	s.WakeSession(conv.ID)
	return nil
}

func (s *Service) accountChannelGrant(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id string) (string, error) {
	binding, err := q.AccountChannelInput(ctx, sqlc.AccountChannelInputParams{ID: id, SessionID: conv.ID, UserID: conv.UserID})
	if errors.Is(err, sql.ErrNoRows) {
		return "", s.accountChannels.Denied
	}
	if err != nil {
		return "", err
	}
	sub, err := q.GetSubmission(ctx, id)
	if err != nil {
		return "", err
	}
	var actor ChannelContext
	if err := json.Unmarshal([]byte(sub.ChannelContext), &actor); err != nil {
		return "", err
	}
	return binding.AccountGrant, s.accountChannels.Check(ctx, q, conv, binding.RuntimeID, sub.Origin, actor, binding.AccountGrant)
}

func (s *Service) admitAccountChannel(parent context.Context, pending sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	sub, err := pendingInput(ctx, s.q, pending.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, sub.SessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return errStopPending
	}
	grant, err := s.accountChannelGrant(ctx, s.q, conv, sub.ID)
	if err != nil {
		return s.accountTaskAdmissionError(parent, sub.ID, err)
	}
	input := engine.Input{
		RequestID: sub.ID, Content: sub.Content, Kind: "message", Origin: sub.Origin, AccountChannel: true,
		Source: "dex:" + conv.BotID + "/channel", WhenBusy: sub.WhenBusy, ModelSuffix: ChannelReplySuffix,
		BeforeAdmission: func(ctx context.Context) error {
			if _, err := s.accountChannelGrant(ctx, s.q, conv, sub.ID); err != nil {
				return err
			}
			return checkAdmission(ctx, s.q, sub.ID)
		},
	}
	if err := json.Unmarshal([]byte(sub.Attachments), &input.Attachments); err != nil {
		return err
	}
	native, err := s.accountChannels.Submit(ctx, conv, input, grant)
	if err != nil {
		return s.accountTaskAdmissionError(parent, sub.ID, err)
	}
	if err := s.markAdmitted(ctx, sub.ID); err != nil {
		return err
	}
	if s.channelAdmission != nil {
		if binding, err := s.q.AccountChannelInput(ctx, sqlc.AccountChannelInputParams{ID: sub.ID, SessionID: conv.ID, UserID: conv.UserID}); err == nil {
			s.channelAdmission(binding.RuntimeID, sub.Origin, sub.ID, native)
		}
	}
	s.signal(conv.ID)
	s.waitForNative(conv.ID, sub.ID, native)
	return nil
}

func (s *Service) queueAccountChannelReply(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, sub sqlc.Submission, outcome engine.Outcome, now int64) (string, error) {
	if _, err := s.accountChannelGrant(ctx, q, conv, sub.ID); errors.Is(err, s.accountChannels.Denied) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	root, err := rootSession(ctx, q, conv)
	if err != nil {
		return "", err
	}
	msg := notify.Message{
		ID: sub.ID, EventID: "reply:" + sub.ID, BotID: root.BotID, SessionID: conv.ID,
		Kind: "reply", SourceSubmissionID: sql.NullString{String: sub.ID, Valid: true},
		Peer: sub.Origin, ChannelContext: sub.ChannelContext, Now: time.UnixMilli(now),
	}
	if outcome.Status == "done" {
		if sub.ExitAction == "notify_user" {
			return "", nil
		}
		if owns, err := ownsReply(ctx, q, sub, outcome); err != nil || !owns {
			return "", err
		}
		msg.Body = outcome.Answer
		if sub.ExitAction == "ask_user" {
			msg.Kind = "question"
		} else {
			reply, err := q.GetSubmissionReply(ctx, sub.ID)
			if err != nil {
				return "", err
			}
			switch {
			case reply.HasQuestion:
				msg.Kind = "question"
			case reply.Answer.Valid:
				msg.Body = reply.Answer.String
				if strings.TrimSpace(msg.Body) == "" {
					return "", nil
				}
			case strings.TrimSpace(msg.Body) == "":
				return "", nil
			}
		}
		if outcome.AnswerID > 0 {
			msg.EventID = fmt.Sprintf("reply:%s:%d:%d", conv.BotID, conv.ID, outcome.AnswerID)
		}
	} else {
		if outcome.Reason == "withdrawn" || outcome.Reason == "stopped" || outcome.Reason == "aborted" {
			return "", nil
		}
		msg.Reason = outcome.Reason
	}
	delivered, err := notify.EnqueueInTx(ctx, q, msg)
	if err != nil {
		return "", err
	}
	if outcome.Status == "done" {
		if _, err := q.SetRequiredChannelReply(ctx, sqlc.SetRequiredChannelReplyParams{SubmissionID: sub.ID, OutboxID: delivered.ID}); err != nil {
			return "", err
		}
	}
	return sub.Origin, nil
}

// CanSendAccountChannelReply checks the source grant and pairing in the outbox writer.
func (s *Service) CanSendAccountChannelReply(ctx context.Context, runtime, id string) (bool, error) {
	if s.accountChannels == nil {
		return false, ErrChannelUnauthorized
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	row, err := q.GetOutboxMessage(ctx, id)
	if err != nil || row.Status != "pending" || !row.SourceSubmissionID.Valid {
		return false, err
	}
	conv, err := q.GetSession(ctx, row.SessionID)
	if err != nil {
		return false, err
	}
	sourceID := row.SourceSubmissionID.String
	sourceConv := conv
	binding, err := q.AccountChannelInput(ctx, sqlc.AccountChannelInputParams{ID: sourceID, SessionID: sourceConv.ID, UserID: sourceConv.UserID})
	if errors.Is(err, sql.ErrNoRows) && row.Kind == "question" {
		if cur, sErr := q.GetSubmission(ctx, sourceID); sErr == nil {
			seen := make(map[string]bool, 4)
			for range maxLineageDepth {
				if cur.Source == db.SourceUser || !cur.ParentRequestID.Valid || seen[cur.ID] {
					break
				}
				seen[cur.ID] = true
				parent, pErr := q.GetSubmission(ctx, cur.ParentRequestID.String)
				if pErr != nil {
					break
				}
				cur = parent
			}
			if cur.Source == db.SourceUser && cur.UserID == conv.UserID {
				if rootConv, rErr := q.GetSession(ctx, cur.SessionID); rErr == nil && rootConv.UserID == conv.UserID {
					sourceID, sourceConv = cur.ID, rootConv
					binding, err = q.AccountChannelInput(ctx, sqlc.AccountChannelInputParams{ID: sourceID, SessionID: sourceConv.ID, UserID: sourceConv.UserID})
				}
			}
		}
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && binding.RuntimeID != runtime {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := s.accountChannelGrant(ctx, q, sourceConv, sourceID); errors.Is(err, s.accountChannels.Denied) {
		if err := q.FailOutboxMessage(ctx, sqlc.FailOutboxMessageParams{ID: id, Reason: s.accountChannels.Denied.Error()}); err != nil {
			return false, err
		}
		return false, tx.Commit()
	} else if err != nil {
		return false, err
	}
	return true, tx.Commit()
}
