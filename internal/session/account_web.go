package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/task"
)

type AccountWebGrant struct {
	Options    engine.Options
	Grant      string
	Task       bool
	DreamEpoch *int64 `json:",omitzero"`
}

type AccountWebExecution struct {
	Check             func(context.Context, *sqlc.Queries, sqlc.Session, string, AccountWebGrant) error
	LegacyPin         func(context.Context, *sqlc.Queries, sqlc.Session) (AccountWebGrant, error)
	Submit            func(context.Context, sqlc.Session, engine.Input) (*engine.Submission, error)
	CheckHostMonitor  func(context.Context, *sqlc.Queries, sqlc.Session, AccountWebGrant) error
	RunnerOffline     func(ctx context.Context, botID, runnerID string) bool
	CheckCLIProviders func(ctx context.Context, conv sqlc.Session, options engine.Options, createdAt int64) error
	RunHostMonitor    func(context.Context, sqlc.Session, AccountWebGrant, string, map[string]string, bool, func(context.Context) error) (string, bool, error)
}

// SetAccountTurnOffline marks whether an admitted account CLI turn is waiting on a Runner.
func (s *Service) SetAccountTurnOffline(id int64, waiting bool) {
	s.showRunnerWait(id, &s.sessionGate(id).turnOffline, waiting)
}

func (s *Service) ConfigureAccountWeb(execution AccountWebExecution) {
	s.accountWeb = &execution
}

// AccountWebReceiptID keeps the original installation's receipt IDs readable
// by older versions and separates other accounts' native request IDs.
func AccountWebReceiptID(user string, id int64, request string) string {
	if user == "owner" {
		return request
	}
	return fmt.Sprintf("web:%d:%s", id, request)
}

func (s *Service) SendAccountWeb(ctx context.Context, user, bot string, id int64, message Message, pin func(context.Context, *sqlc.Queries, sqlc.Session, string, bool) (AccountWebGrant, error)) error {
	key := AccountWebReceiptID(user, id, message.ID)
	if err := s.saveAccountWeb(ctx, user, bot, id, key, message, pin); err != nil {
		return err
	}
	s.signal(id)
	s.Wake()
	unlock, err := s.lockSession(ctx, id)
	if err != nil {
		// The receipt is already committed and the worker owns its delivery.
		return nil
	}
	defer unlock()
	s.deliverSession(ctx, id, key)
	row, err := s.q.GetSubmission(ctx, key)
	if err != nil {
		s.retrySession(ctx, id)
		return nil
	}
	if !row.AdmittedAt.Valid && row.Status == "unanswered" && row.Reason.String == s.accountTasks.Denied.Error() {
		return s.accountTasks.Denied
	}
	return receiptError(row)
}

func (s *Service) saveAccountWeb(ctx context.Context, user, bot string, id int64, key string, message Message, pin func(context.Context, *sqlc.Queries, sqlc.Session, string, bool) (AccountWebGrant, error)) error {
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	var reservation deleteReservation
	if message.AnswersQuestion != "" {
		reservation = s.reserveAnswerDelete(ctx, bot, "", "web", message)
		defer func() { reservation.finish() }()
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: bot, SessionID: id})
	if err != nil {
		return err
	}
	taskBinding, active, err := task.ActiveDeliveryTask(ctx, q, id)
	if err != nil {
		return err
	}
	inDelivery := active && taskBinding.UserID == user && taskBinding.ResponsibleSessionID.Int64 == id
	attachments, err := json.Marshal(message.Attachments)
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	mode := cmp.Or(message.WhenBusy, "followUp")
	duplicate, err := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: key, SessionID: id, UserID: user})
	if err == nil {
		if duplicate.RequestID != message.ID {
			return ErrMessageID
		}
		prior, err := q.GetSubmission(ctx, key)
		if err != nil {
			return err
		}
		original, err := originalMessageContent(ctx, q, prior, message.AnswersQuestion)
		if err != nil {
			return err
		}
		if original != message.Content || cmp.Or(prior.WhenBusy, "followUp") != mode || prior.Attachments != string(attachments) {
			return ErrMessageID
		}
		return s.checkAccountWeb(ctx, q, conv, key, duplicate.Grant)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	content := message.Content
	var decision answerDecision
	if message.AnswersQuestion != "" {
		question, err := q.GetQuestion(ctx, message.AnswersQuestion)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (question.SessionID != conv.ID || question.BotID != conv.BotID || question.Status != "open") {
			return ErrQuestionClosed
		}
		if err != nil {
			return err
		}
		if question.Action.Valid {
			if _, err := q.AccountAdminEpoch(ctx, user); err != nil {
				return ErrQuestionClosed
			}
			decision, err = s.answerContent(ctx, tx, q, conv.BotID, conv.ID, message.AnswersQuestion, message.Content, "web", reservation)
			if err != nil {
				return err
			}
			content = decision.Content
		} else {
			content = answerPrefix + question.Text + "\n" + message.Content
			decision.SourceSubmissionID = question.SourceSubmissionID
		}
	}
	n, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: key, SessionID: id, Content: content, Attachments: string(attachments),
		Source: db.SourceUser, Origin: "web", WhenBusy: mode, CreatedAt: now,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrMessageID
	}
	if message.AnswersQuestion != "" {
		n, err := q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{
			ID: message.AnswersQuestion, SessionID: conv.ID, BotID: conv.BotID,
			SubmissionID: sql.NullString{String: key, Valid: true}, Outcome: decision.Outcome,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrQuestionClosed
		}
		if err := q.CancelPendingQuestionOutboxBySource(ctx, sql.NullString{String: decision.SourceSubmissionID, Valid: true}); err != nil {
			return err
		}
	}
	if inDelivery {
		if err := task.BindInput(ctx, q, key); err != nil {
			return err
		}
	}
	pinned, err := pin(ctx, q, conv, key, inDelivery)
	if err != nil {
		return err
	}
	if pinned.Options.CLI && len(message.Attachments) != 0 {
		return engine.ErrInvalidInput
	}
	encoded, err := json.Marshal(pinned)
	if err != nil {
		return err
	}
	if err := q.SaveAccountWebInput(ctx, sqlc.SaveAccountWebInputParams{SubmissionID: key, RequestID: message.ID, Grant: string(encoded)}); err != nil {
		return err
	}
	if conv.ChannelKey != MainKey {
		if err := q.SetFirstSessionTitle(ctx, sqlc.SetFirstSessionTitleParams{ID: id, Title: MessageTitle(message)}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if decision.deletion != nil {
		s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
		s.Wake()
		if s.StartBotDeletion != nil {
			if s.StartBotDeletion(ctx, *decision.deletion, reservation.lease, reservation.finish) {
				reservation = deleteReservation{}
			}
		}
	}
	return nil
}

func (s *Service) checkAccountRunnerOnline(ctx context.Context, conv sqlc.Session, options engine.Options, createdAt int64) error {
	runnerID := options.RunnerID
	if runnerID == "" {
		runnerID = conv.RunnerID
	}
	if runnerID == "" {
		if b, bErr := s.q.GetBot(ctx, conv.BotID); bErr == nil {
			runnerID = b.RunnerID
		}
	}
	if runnerID != "" && runnerID != runner.LocalID {
		if err := runner.CheckRunnerAccess(ctx, s.q, conv.BotID, runnerID); err != nil {
			return err
		}
		changedAt, pErr := s.q.GetRunnerPairingTime(ctx, sqlc.GetRunnerPairingTimeParams{
			RunnerID: runnerID, CreatedAt: createdAt,
		})
		switch {
		case errors.Is(pErr, sql.ErrNoRows):
		case pErr != nil:
			return pErr
		case changedAt > createdAt:
			return errRunnerPairingChanged
		case s.accountWeb.RunnerOffline != nil && s.accountWeb.RunnerOffline(ctx, conv.BotID, runnerID):
			s.showRunnerWait(conv.ID, &s.sessionGate(conv.ID).queuedOffline, true)
			return outbound.ErrOffline
		}
	}
	if options.CLI && s.accountWeb != nil && s.accountWeb.CheckCLIProviders != nil {
		if err := s.accountWeb.CheckCLIProviders(ctx, conv, options, createdAt); err != nil {
			s.showRunnerWait(conv.ID, &s.sessionGate(conv.ID).queuedOffline, errors.Is(err, outbound.ErrOffline))
			return err
		}
	}
	s.showRunnerWait(conv.ID, &s.sessionGate(conv.ID).queuedOffline, false)
	return nil
}

func (s *Service) checkAccountWeb(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id, grant string) error {
	var pinned AccountWebGrant
	if err := json.Unmarshal([]byte(grant), &pinned); err != nil {
		return s.accountTasks.Denied
	}
	return s.accountWeb.Check(ctx, q, conv, id, pinned)
}

func (s *Service) admitAccountWeb(parent context.Context, pending sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	current, err := pendingInput(ctx, s.q, pending.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, current.SessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return nil
	}
	binding, err := s.q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: current.ID, UserID: conv.UserID, SessionID: conv.ID})
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	var pinned AccountWebGrant
	if err := json.Unmarshal([]byte(binding.Grant), &pinned); err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, s.accountTasks.Denied)
	}
	check := func(ctx context.Context) error {
		if err := checkAdmission(ctx, s.q, current.ID); err != nil {
			return err
		}
		if err := s.checkAccountWeb(ctx, s.q, conv, current.ID, binding.Grant); err != nil {
			return err
		}
		return s.checkAccountRunnerOnline(ctx, conv, pinned.Options, current.CreatedAt)
	}
	if err := check(ctx); err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	input := engine.Input{
		RequestID: binding.RequestID, Content: current.Content, Options: pinned.Options,
		Kind: "message", Origin: "web", WhenBusy: current.WhenBusy, ChatGrant: pinned.Grant,
		BeforeAdmission: check,
		Changed: func() {
			s.Changes.PublishFor(conv.UserID, change.TopicSessions, change.TopicBoard)
		},
		TaskDelivery: pinned.Task, FrontDesk: conv.ChannelKey == MainKey,
	}
	if current.Source == db.SourceDream {
		input.Origin = "dream"
	}
	if err := json.Unmarshal([]byte(current.Attachments), &input.Attachments); err != nil {
		return err
	}
	if pinned.Task {
		active, err := s.q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: current.ID, SessionID: conv.ID})
		if err != nil {
			return s.accountTaskAdmissionError(parent, current.ID, err)
		}
		input.TaskContext, err = task.DecisionContext(ctx, s.q, active)
		if err != nil {
			return err
		}
	}
	sub, err := s.accountWeb.Submit(ctx, conv, input)
	if current.WhenBusy == "reject" && errors.Is(err, engine.ErrBusy) {
		return s.settle(parent, current.ID, engine.Outcome{Status: "unanswered", Reason: rejectedBusy})
	}
	if errors.Is(err, engine.ErrCLIQueueFull) {
		s.sessionGate(conv.ID).cliBlocked.Store(true)
		return nil
	}
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	if err := s.markAdmitted(ctx, current.ID); err != nil {
		return err
	}
	s.signal(conv.ID)
	s.waitForNative(conv.ID, current.ID, sub)
	return nil
}
