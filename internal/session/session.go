// Package session owns business receipts and native execution admission.
package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/recally-io/dex/internal/artifact"
	"github.com/recally-io/dex/internal/background"
	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dream"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// Session is one conversation on one channel.
type Session struct {
	Cwd string
	// RunnerID is the explicit environment of the session, or empty when it follows its bot.
	RunnerID       string
	RunnerEditable bool
	ID             int64
	ChannelKey     string
	Title          string
	CreatedAt      int64
	UpdatedAt      int64 // latest conversation or input activity
	Busy           bool  // a message has no answer yet
	RunningSince   int64 // when the oldest running input was admitted; zero when no input runs
	// Ended names how the input that ended last ended (see turnOutcome), at EndedAt. It is empty
	// before the first input ends.
	Ended             string
	EndedAt           int64
	SeenAt            int64 // when the Owner last saw the session
	Settings          Settings
	effectiveProvider string
	effectiveRunnerID string
	// Writable is true when the web UI can send input to the session now. Main, Session and child
	// sessions are always writable.
	Writable bool
	// ParentID is the session that created this child session. It is zero for any other session.
	IsChild  bool
	ParentID int64
	// HasOwnerMessage is true when the Session list finds a Web Owner message receipt.
	HasOwnerMessage bool
	// BotID and BotName name the bot of the session. Only a child session in another bot than
	// the bot that was asked for has them: the list of a parent shows it.
	BotID, BotName string
	// ParentBotID and ParentBotName name the bot of the parent, when it is not the bot that was
	// asked for.
	ParentBotID, ParentBotName string
	// ExecutionID is zero until native execution creates the conversation.
	ExecutionID int64
	// Question is the question that waits for the user, or whose answer waits in the queue.
	Question *Question
	// ForkedFrom is the source of a fork. Get sets it; list rows leave it nil.
	ForkedFrom *Origin
}

// Settings are the settings that one session overrides. An empty field follows the bot's setting.
// Provider and ModelID are both empty or both set; internal/settings validates them.
type Settings struct {
	Provider      string `json:"provider,omitempty"`
	ModelID       string `json:"modelId,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
	AcpMode       string `json:"acpMode,omitempty"`
}

// ChannelContext records the platform identity that authorized channel input.
type ChannelContext struct {
	AccountID  string `json:"accountId,omitempty"`
	SenderID   string `json:"senderId,omitempty"`
	MessageID  string `json:"messageId,omitempty"`
	Edited     bool   `json:"edited,omitzero"`
	MediaKind  string `json:"mediaKind,omitempty"`
	MediaGroup string `json:"mediaGroup,omitempty"`
}

// Message is a message to post. Title is the title of a new session; empty uses the start of Content,
// or the name of the first attachment. Settings apply only when the message creates the session.
type Message struct {
	ChannelContext ChannelContext
	ChannelNote    string
	AlbumSource    string
	SpeechSource   string
	ID             string
	Title          string
	Content        string
	Attachments    []engine.Attachment
	Settings       Settings
	// AnswersQuestion is the ID of the open question that this message answers. A message with
	// this ID is an answer to that question; any other message leaves a question open.
	AnswersQuestion string
	// TaskID selects the Task context for a Main message.
	TaskID string
	// QuestionOnly prevents a stale button answer from becoming an ordinary message.
	QuestionOnly bool
	// ReplyTo is the remote ID of the channel message that this message quotes. A quote of a message
	// that carries an open question answers it.
	ReplyTo string
	// WhenBusy is engine.Input.WhenBusy. Empty means followUp.
	WhenBusy string
	// ReceivedAt is the Unix millisecond time of the first durable platform receipt of staged
	// input (an album or speech note). Session uses it only with AlbumSource or SpeechSource.
	ReceivedAt int64
}

// ErrNoModel means that the bot has no model yet; the user chooses one in the settings.
var ErrNoModel = engine.ErrNoModel

// ErrNotFound means that the session does not exist.
var ErrNotFound = errors.New("session not found")

// ErrRejected identifies a saved input that native execution did not admit.
var ErrRejected = errors.New("input was rejected")

// The session list shows titles of at most this many characters.
const titleLength = 60

// Service stores receipts and projects native execution outcomes.
type Service struct {
	q                    *sqlc.Queries
	engine               *engine.Bots
	acpMCP               *engine.AcpMCP
	now                  func() time.Time
	notify               func(origin string)
	artifacts            *artifact.Service
	channelIntake        func(bot, origin, id string, source ChannelContext)
	channelAdmission     func(bot, origin, id string, sub *engine.Submission)
	channelPolicy        ChannelPolicy
	lookupStagedSourceIn func(context.Context, *sqlc.Queries, string, bool) (StagedSource, error)
	checkStagedInputIn   func(context.Context, *sqlc.Queries, string, string, Message) error
	discardStagedIn      func(context.Context, *sqlc.Queries, string) error
	changed              func(sessionID int64)
	// StartBotDeletion transfers the committed reservation to an asynchronous cleanup.
	// False leaves the durable receipt for the next reconciliation.
	StartBotDeletion   func(context.Context, db.DeletedBot, *engine.DeleteLease, func()) bool
	ReclaimBotDeletion func(context.Context, db.DeletedBot)
	Changes            *change.Broker // Set before use.

	// The database holds work. A wake can coalesce without losing a submission.
	wake          chan struct{}
	waiting       sync.Map // deduplicates Wait goroutines; PiG owns execution state
	acpSteers     sync.Map // execution Ref -> acpSteer of the active CLI prompt
	acpTurns      sync.Map // execution Ref -> turn cleanup channel
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	db            *sql.DB
	monitorFireMu sync.Mutex                   // one active scheduler batch; SQLite claims survive restart
	writeMu       sync.Mutex                   // writer-first control transactions; per bot if throughput matters
	runningCheck  atomic.Pointer[runningCheck] // at most one check under monitorFireMu
	monitorMu     sync.Mutex                   // serialize creation to enforce the shared active limit
	checkSettings func(context.Context, Settings) error
	background    *background.Manager
	tasks         *tasksvc.Service

	admissionMu    sync.RWMutex             // receipt changes, withdrawals and maintenance lease confirmation
	delivery       map[int64]*deliveryGate  // One entry per Session that used a gate since startup.
	rebind         map[string]*sync.RWMutex // One fence per bot; see botFence.
	coordinationMu sync.Mutex               // delivery registry, worker registration, and Run shutdown

	retryMu    sync.Mutex
	retryTimer *time.Timer
	retryDelay time.Duration

	maintenanceMu    sync.Mutex
	maintenanceTimer *time.Timer
	leaseUntil       atomic.Int64
}

// New connects durable business receipts to native execution.
func New(db *sql.DB, bots *engine.Bots, now func() time.Time, notify func(string), changed func(int64)) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{db: db, q: sqlc.New(db), engine: bots, now: now, notify: notify, changed: changed, wake: make(chan struct{}, 1), ctx: ctx, cancel: cancel, delivery: make(map[int64]*deliveryGate), rebind: make(map[string]*sync.RWMutex)}
}

// Run reconciles receipts at startup and after a failed cross-store write.
func (s *Service) Run(ctx context.Context) {
	defer func() {
		s.coordinationMu.Lock()
		s.cancel()
		for _, gate := range s.delivery {
			if gate.timer != nil {
				gate.timer.Stop()
			}
		}
		s.coordinationMu.Unlock()
		s.retryMu.Lock()
		if s.retryTimer != nil {
			s.retryTimer.Stop()
		}
		s.retryMu.Unlock()
		s.maintenanceMu.Lock()
		if s.maintenanceTimer != nil {
			s.maintenanceTimer.Stop()
		}
		s.maintenanceMu.Unlock()
		s.wg.Wait()
	}()
	for {
		err := s.dispatch(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("reconcile business receipts", "reason", admissionRetryReason(err))
			s.scheduleRetry()
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	}
}

func (s *Service) scheduleRetry() {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if s.ctx.Err() != nil || s.retryTimer != nil {
		return
	}
	if s.retryDelay == 0 {
		s.retryDelay = 100 * time.Millisecond
	}
	s.retryTimer = time.AfterFunc(s.retryDelay, func() { s.retryMu.Lock(); s.retryTimer = nil; s.retryMu.Unlock(); s.Wake() })
	s.retryDelay = min(s.retryDelay*2, 30*time.Second)
}

// RetryNow restarts the retry delay and wakes admission. Call it when a resource that blocked
// admission, such as the session of a machine, is back.
func (s *Service) RetryNow() {
	s.retryMu.Lock()
	s.retryDelay = 0
	s.retryMu.Unlock()
	s.coordinationMu.Lock()
	for _, gate := range s.delivery {
		if gate.timer != nil && gate.timer.Stop() {
			gate.timer = nil
		}
		gate.delay = 0
	}
	s.coordinationMu.Unlock()
	s.Wake()
}

func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// reconcileSession runs with only the target Session's delivery gate held.
func (s *Service) reconcileSession(ctx context.Context, id int64, until string) error {
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	if err := s.reconcileStop(ctx, id); err != nil {
		return err
	}
	gate := s.sessionGate(id)
	if gate.acpBlocked.Load() {
		return nil
	}
	pending, err := s.q.ListPendingSubmissions(ctx, id)
	if err != nil {
		return err
	}
	for _, p := range pending {
		if _, ok := s.waiting.Load(p.ID); !ok {
			if err := s.admit(ctx, p); err != nil {
				return err
			}
		}
		if p.ID == until || gate.acpBlocked.Load() {
			break
		}
	}
	return nil
}

// ErrMessageID means a message ID was reused for a different request.
var ErrMessageID = errors.New("the message ID belongs to another input")

// Post stores the message id with content on channelKey and returns the session ID. It does not wait
// for the answer. A new session gets the title title, or the start of content when title is empty.
// When the bot has no model, it stores nothing and returns ErrNoModel. A message with an ID that
// exists already is not stored again.
func (s *Service) Post(ctx context.Context, botID, channelKey, title, id, content string) (int64, error) {
	return s.Send(ctx, botID, channelKey, Message{ID: id, Title: title, Content: content})
}

// Send is Post for a message with attachments, or for a new session with its own settings. When
// neither the session nor the bot has a model, it stores nothing and returns ErrNoModel.
func (s *Service) Send(ctx context.Context, botID, channelKey string, m Message) (int64, error) {
	origin := inputOrigin(channelKey)
	if isChannelOrigin(origin) {
		if err := s.checkChannelPeer(origin); err != nil {
			return 0, err
		}
	}
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return 0, err
	}
	model := bot.ModelID
	switch c, err := s.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: botID, ChannelKey: channelKey}); {
	case errors.Is(err, sql.ErrNoRows):
		model = cmp.Or(m.Settings.ModelID, model)
	case err != nil:
		return 0, err
	default:
		model = cmp.Or(c.ModelID, model)
	}
	if model == "" {
		return 0, ErrNoModel
	}
	return s.enqueue(ctx, botID, channelKey, "", origin, m, false)
}

// ConfigureChannelStaging binds adapter storage before recovery or intake starts.
// The write hooks must use these queries without opening a transaction or calling the network.
func (s *Service) ConfigureChannelStaging(
	lookup func(ctx context.Context, q *sqlc.Queries, source string, includeUnreceived bool) (StagedSource, error),
	check func(ctx context.Context, q *sqlc.Queries, botID, peer string, input Message) error,
	discard func(ctx context.Context, q *sqlc.Queries, botID string) error,
) {
	s.lookupStagedSourceIn, s.checkStagedInputIn, s.discardStagedIn = lookup, check, discard
}

// ConfigureChannelReceipts connects best-effort observations before the service starts.
// Neither callback may wait on transport or execution.
func (s *Service) ConfigureChannelReceipts(intake func(string, string, string, ChannelContext), admission func(string, string, string, *engine.Submission)) {
	s.channelIntake, s.channelAdmission = intake, admission
}

// SubmitMessage stores a channel update and attempts native admission before returning.
func (s *Service) SubmitMessage(ctx context.Context, botID, peer, sourceKey string, m Message) error {
	return s.submitMessage(ctx, botID, peer, sourceKey, m, false)
}

// AcceptMessage returns when the source receipt commits, without waiting for native admission.
func (s *Service) AcceptMessage(ctx context.Context, botID, peer, sourceKey string, m Message) error {
	return s.submitMessage(ctx, botID, peer, sourceKey, m, true)
}

func (s *Service) submitMessage(ctx context.Context, botID, peer, sourceKey string, m Message, deferAdmission bool) error {
	if err := s.checkChannelPeer(peer); err != nil {
		return err
	}
	m.ID = uuid.NewV7().String()
	m.Settings = Settings{}
	if m.ReplyTo != "" {
		switch id, err := s.q.GetQuestionByMessage(ctx, sqlc.GetQuestionByMessageParams{BotID: botID, Peer: peer, RemoteID: m.ReplyTo}); {
		case err == nil:
			m.AnswersQuestion = id
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	content := m.Content
	addContext := func() {
		if m.ChannelNote != "" {
			m.Content = strings.TrimSpace(content + "\n\n" + m.ChannelNote)
		}
	}
	if m.AnswersQuestion == "" {
		addContext()
	}
	_, err := s.enqueue(ctx, botID, MainKey, sourceKey, peer, m, deferAdmission)
	if errors.Is(err, ErrQuestionClosed) && m.AnswersQuestion != "" && !m.QuestionOnly {
		// The question closed while the user wrote. The words still reach the bot as a plain message.
		m.AnswersQuestion = ""
		addContext()
		_, err = s.enqueue(ctx, botID, MainKey, sourceKey, peer, m, deferAdmission)
	}
	return err
}

func (s *Service) enqueue(ctx context.Context, botID, channelKey, sourceKey, origin string, m Message, deferAdmission bool) (int64, error) {
	channelInput := sourceKey != "" || isChannelOrigin(origin)
	complete := false
	var deleted *db.DeletedBot
	reservation := s.reserveAnswerDelete(ctx, botID, sourceKey, origin, m)
	defer func() { reservation.finish() }()
	receiptCtx := ctx
	if reservation.lease != nil {
		receiptCtx = reservation.lease.Context() //nolint:contextcheck // Derived from ctx by ReserveDelete; shutdown cancels it.
	}
	createdReceipt := false
	var ledger *tasksvc.Ledger
	sessionID, err := func() (int64, error) {
		ctx := receiptCtx
		s.admissionMu.RLock()
		defer s.admissionMu.RUnlock()
		// Known maintenance rejection must not create a web receipt that executes later.
		if origin == "web" && s.leaseUntil.Load() != 0 {
			return 0, engine.ErrMaintenance
		}
		// SQLite row order defines input order, including callers waiting for delivery.
		createdAt, submittedAt := s.now().UnixMilli(), s.now().UnixMilli()
		tx, q, err := s.writeTransaction(ctx)
		if err != nil {
			return 0, err
		}
		defer func() { _ = tx.Rollback() }()
		// Input first makes deletion fail as busy; deletion first ends here.
		if err := db.RequireBotExists(ctx, q, botID); err != nil {
			return 0, err
		}
		sessionTitle := cmp.Or(m.Title, title(m.Content))
		if sessionTitle == "" && len(m.Attachments) > 0 {
			sessionTitle = title(m.Attachments[0].Name)
		}
		if channelKey == MainKey && channelInput {
			// Keep Main creation in the receipt transaction so a rejected input leaves no session.
			bot, err := q.GetBot(ctx, botID)
			if err != nil {
				return 0, err
			}
			sessionTitle = bot.Name
		}
		conv, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			BotID: botID, ChannelKey: channelKey, Title: sessionTitle,
			ModelProvider: m.Settings.Provider, ModelID: m.Settings.ModelID, ThinkingLevel: m.Settings.ThinkingLevel, AcpMode: m.Settings.AcpMode,
			CreatedAt: createdAt,
		})
		if err != nil {
			return 0, err
		}
		if channelInput {
			if err := s.checkChannelCommand(ctx, q, sourceKey, botID, conv.ID); err != nil {
				return 0, err
			}
			if err := s.checkChannelInput(ctx, q, botID, origin, m.ChannelContext); err != nil {
				return 0, err
			}
		}
		if m.SpeechSource != "" || m.AlbumSource != "" {
			if s.checkStagedInputIn == nil {
				return 0, fmt.Errorf("%w: staged input check is unavailable", errSessionInvalid)
			}
			if err := s.checkStagedInputIn(ctx, q, botID, origin, m); err != nil {
				return 0, err
			}
		}
		attachments, err := json.Marshal(m.Attachments)
		if err != nil {
			return 0, err
		}
		taskID, err := taskForMessage(ctx, q, conv, m)
		if err != nil {
			return 0, err
		}
		if taskID != "" && conv.ScopeRole == "" && m.AnswersQuestion == "" {
			t, err := q.GetAssignedTask(ctx, sqlc.GetAssignedTaskParams{ID: taskID, BotID: botID})
			if err != nil {
				return 0, err
			}
			if conv.ChannelKey != MainKey || channelInput || t.Stopped != 0 || t.Status != tasksvc.StatusInProgress || !t.ResponsibleSessionID.Valid {
				return 0, ErrTaskConflict
			}
			conv, err = q.GetSession(ctx, t.ResponsibleSessionID.Int64)
			if err != nil {
				return 0, err
			}
		}
		if conv.ScopeRole != "" && (m.WhenBusy == "steer" || channelInput) {
			return 0, ErrTaskConflict
		}

		content, answers := m.Content, false
		var decision answerDecision

		duplicateSource := false
		if sourceKey != "" {
			_, err := q.GetSubmissionBySource(ctx, sql.NullString{String: sourceKey, Valid: true})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
			duplicateSource = err == nil
		}
		if m.AnswersQuestion != "" && !duplicateSource {
			// A retry of an answer that is stored already must not bind or wrap it again.
			switch _, err := q.GetSubmission(ctx, m.ID); {
			case errors.Is(err, sql.ErrNoRows):
				if decision, err = s.answerContent(ctx, tx, q, botID, conv.ID, m.AnswersQuestion, m.Content, origin, reservation); err != nil {
					return 0, err
				}
				content = decision.Content
				answers = true
			case err != nil:
				return 0, err
			}
		}
		channelContext, err := json.Marshal(m.ChannelContext)
		if err != nil {
			return 0, err
		}
		producer, replyChannel, replyPeer := inboxIdentity(origin)
		// Receipt order: the time under the writer, or an earlier durable platform receipt of this
		// validated channel input (a staged album or speech note, or a verified webhook row).
		receivedAt := s.now().UnixMilli()
		if channelInput {
			earlier := ChannelReceiptAt(ctx)
			if m.SpeechSource != "" || m.AlbumSource != "" {
				earlier = cmp.Or(m.ReceivedAt, earlier)
			}
			if earlier > 0 && earlier < receivedAt {
				receivedAt = earlier
			}
		}
		created, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ReceivedAt:     receivedAt,
			ChannelContext: string(channelContext),
			ID:             m.ID,
			SessionID:      conv.ID,
			Content:        content,
			Attachments:    string(attachments),
			SourceKey:      sql.NullString{String: sourceKey, Valid: sourceKey != ""},
			Origin:         origin,
			Producer:       producer,
			ReplyChannel:   replyChannel,
			ReplyPeer:      replyPeer,
			Kind:           "message",
			WhenBusy:       m.WhenBusy,
			CreatedAt:      submittedAt,
		})
		if err != nil {
			return 0, err
		}
		if created == 0 {
			prior, priorErr := q.GetSubmission(ctx, m.ID)
			if priorErr != nil && !errors.Is(priorErr, sql.ErrNoRows) {
				return 0, priorErr
			}
			if priorErr == nil {
				priorTask, err := taskForInput(ctx, q, m.ID)
				if err != nil {
					return 0, err
				}
				if priorTask != taskID {
					return 0, ErrMessageID
				}
				original, err := originalMessageContent(ctx, q, prior, m.AnswersQuestion)
				if err != nil {
					return 0, err
				}
				if prior.SessionID != conv.ID || prior.Kind != "message" || original != m.Content || prior.Attachments != string(attachments) || cmp.Or(prior.WhenBusy, "followUp") != cmp.Or(m.WhenBusy, "followUp") || prior.Producer != producer || prior.ReplyChannel != replyChannel || prior.ReplyPeer != replyPeer {
					return 0, ErrMessageID
				}
			}
		}
		if answers && created > 0 {
			bound, err := q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{ID: m.AnswersQuestion, BotID: botID, SessionID: conv.ID, SubmissionID: sql.NullString{String: m.ID, Valid: true}, Outcome: decision.Outcome})
			if err != nil {
				return 0, err
			}
			if bound == 0 {
				return 0, ErrQuestionClosed
			}
		}
		if created > 0 && taskID != "" {
			ledger = tasksvc.NewLedger(q)
			if err := recordTaskMessage(ctx, q, ledger, conv, taskID, m, submittedAt); err != nil {
				return 0, err
			}
		}
		if created > 0 && strings.HasPrefix(channelKey, sessionPrefix) {
			if err := q.SetFirstSessionTitle(ctx, sqlc.SetFirstSessionTitleParams{ID: conv.ID, Title: sessionTitle}); err != nil {
				return 0, err
			}
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		if created > 0 {
			createdReceipt = true
			deleted = decision.deletion
			if s.channelIntake != nil && sourceKey != "" && m.ChannelContext.MessageID != "" && !m.QuestionOnly {
				s.channelIntake(botID, origin, m.ID, m.ChannelContext)
			}
		}
		if created == 0 {
			id := m.ID
			if sourceKey != "" {
				id, err = s.q.GetSubmissionBySource(ctx, sql.NullString{String: sourceKey, Valid: true})
				if err != nil {
					return 0, err
				}
			}
			prior, err := s.q.GetSubmission(ctx, id)
			if err != nil {
				return 0, err
			}
			conv.ID = prior.SessionID
			m.ID = prior.ID
			if prior.Status != "pending" || prior.AdmittedAt.Valid {
				complete = true
				if deferAdmission {
					return conv.ID, nil
				}
				return conv.ID, receiptError(prior)
			}
		}
		return conv.ID, nil
	}()
	if createdReceipt && ledger != nil {
		s.tasks.Notify(ledger)
	}
	// Isolate the deleted Bot before the receipt returns. Cleanup may join the
	// channel processing this answer, so it must run on a different stack.
	if deleted != nil {
		s.engine.MarkDeleted(deleted.BotID)
		s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
		s.Wake()
		if s.StartBotDeletion != nil {
			if s.StartBotDeletion(ctx, *deleted, reservation.lease, reservation.finish) {
				reservation = deleteReservation{}
			}
		} else if err := reservation.lease.CommitClose(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("close deleted bot", "bot", deleted.BotID, "err", err)
		}
	}
	reservation.finish()
	reservation = deleteReservation{}
	if createdReceipt {
		s.activityChanged()
		receiptTrace(sessionID, m.ID).InfoContext(ctx, "session input", "phase", "enqueued", "agent", botID)
	}
	if err != nil || complete {
		return sessionID, err
	}

	s.signal(sessionID)
	if deferAdmission {
		s.Wake()
		return sessionID, nil
	}
	busy := len(s.sessionGate(sessionID).token) != 0
	waitingAt := time.Now()
	if busy {
		receiptTrace(sessionID, m.ID).InfoContext(ctx, "session input", "phase", "admission_wait", "reason", "session_busy")
	}
	unlock, err := s.lockSession(ctx, sessionID)
	if busy || err != nil {
		receiptTrace(sessionID, m.ID).InfoContext(ctx, "session input", "phase", "admission_wait_ended", "reason", admissionRetryReason(err), "elapsed_ms", time.Since(waitingAt).Milliseconds())
	}
	if err != nil {
		s.Wake()
		return sessionID, nil
	}
	defer unlock()
	s.deliverSession(ctx, sessionID, m.ID)
	sub, err := s.q.GetSubmission(ctx, m.ID)
	if err != nil {
		// The committed intent remains ours to reconcile if this read fails.
		s.retrySession(ctx, sessionID)
		return sessionID, nil
	}
	return sessionID, receiptError(sub)
}

// originalMessageContent removes the wrapper stored around an answer to a question.
func originalMessageContent(ctx context.Context, q *sqlc.Queries, prior sqlc.Submission, questionID string) (string, error) {
	question, err := q.GetQuestionByAnswer(ctx, sql.NullString{String: prior.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) && questionID != "" {
		question, err = q.GetQuestion(ctx, questionID)
		if err == nil && question.SessionID != prior.SessionID {
			err = sql.ErrNoRows
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		if questionID != "" {
			return "", ErrMessageID
		}
		return prior.Content, nil
	}
	if err != nil {
		return "", err
	}
	content, wasAnswer := strings.CutPrefix(prior.Content, answerPrefix+question.Text+"\n")
	if wasAnswer != (questionID != "") || (wasAnswer && question.ID != questionID) {
		return "", ErrMessageID
	}
	if question.Outcome.Valid && wasAnswer {
		content = strings.TrimSuffix(content, outcomeSeparator+question.Outcome.String)
	}
	return content, nil
}

// rejectedBusy is the receipt reason of a reject input that arrived while the session was busy.
const rejectedBusy = "busy"

func receiptError(sub sqlc.Submission) error {
	if !sub.AdmittedAt.Valid && sub.Status == "unanswered" && sub.Reason.String == rejectedBusy {
		return fmt.Errorf("%w: the message was not run", engine.ErrBusy)
	}
	if !sub.AdmittedAt.Valid && sub.Status == "unanswered" && sub.Reason.String != "stopped" && sub.Reason.String != "interrupted" && sub.Reason.String != "withdrawn" {
		return fmt.Errorf("%w: %s", ErrRejected, sub.Reason.String)
	}
	return nil
}

func title(content string) string {
	t := strings.Join(strings.Fields(content), " ")
	if utf8.RuneCountInString(t) <= titleLength {
		return t
	}
	return string([]rune(t)[:titleLength-1]) + "…"
}

// List returns the sessions of botID, newest activity first.
func (s *Service) List(ctx context.Context, botID string) ([]Session, error) {
	rows, err := s.q.ListSessionSummaries(ctx, botID)
	if err != nil {
		return nil, err
	}
	questions, err := s.q.ListCurrentQuestions(ctx, botID)
	if err != nil {
		return nil, err
	}
	bySession := make(map[int64]*Question, len(questions))
	for _, row := range questions {
		if bySession[row.SessionID], err = s.questionView(ctx, row); err != nil {
			return nil, err
		}
	}
	sessions := make([]Session, len(rows))
	for i, r := range rows {
		sessions[i] = Session{
			Cwd: r.Cwd, RunnerID: r.RunnerID, ID: r.ID, ChannelKey: r.ChannelKey, Title: r.Title, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			HasOwnerMessage: r.HasOwnerMessage != 0,
			Busy:            r.Pending > 0, Settings: Settings{Provider: r.ModelProvider, ModelID: r.ModelID, ThinkingLevel: r.ThinkingLevel, AcpMode: r.AcpMode},
			Writable: acceptsInput(r.ChannelKey, r.IsChild), RunnerEditable: r.RunnerEditable != 0, ParentID: r.ParentID.Int64, IsChild: r.IsChild != 0, Question: bySession[r.ID],
			ExecutionID: r.ExecutionID.Int64, RunningSince: r.RunningSince, SeenAt: r.SeenAt, effectiveProvider: r.EffectiveProvider, effectiveRunnerID: cmp.Or(r.RunnerID, r.BotRunnerID, runner.LocalID),
		}
		sessions[i].Ended, sessions[i].EndedAt = lastEnd(r.LastStatus, r.LastReason, r.LastSettledAt)
		if r.BotID != botID {
			sessions[i].BotID, sessions[i].BotName = r.BotID, r.BotName
		}
		sessions[i].ParentBotID, sessions[i].ParentBotName = otherBot(botID, r.ParentBotID, r.ParentBotName)
	}
	return sessions, nil
}

// otherBot returns the bot of a parent when it is not the bot that was asked for.
func otherBot(botID string, id, name sql.NullString) (string, string) {
	if !id.Valid || id.String == botID {
		return "", ""
	}
	return id.String, name.String
}

// Get returns session id of botID, or ErrNotFound.
func (s *Service) Get(ctx context.Context, botID string, id int64) (Session, error) {
	r, err := s.q.GetSessionDetails(ctx, sqlc.GetSessionDetailsParams{ID: id, BotID: botID})
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	question, err := s.currentQuestion(ctx, id)
	if err != nil {
		return Session{}, err
	}
	c := Session{
		Cwd: r.Cwd, RunnerID: r.RunnerID, ID: r.ID, ChannelKey: r.ChannelKey, Title: r.Title, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Busy: r.Pending > 0, Settings: Settings{Provider: r.ModelProvider, ModelID: r.ModelID, ThinkingLevel: r.ThinkingLevel, AcpMode: r.AcpMode},
		Writable: acceptsInput(r.ChannelKey, r.IsChild), RunnerEditable: r.RunnerEditable != 0, ParentID: r.ParentID.Int64, IsChild: r.IsChild != 0, ExecutionID: r.ExecutionID.Int64, Question: question,
		ForkedFrom:        forkOrigin(r),
		effectiveProvider: r.EffectiveProvider, effectiveRunnerID: cmp.Or(r.RunnerID, r.BotRunnerID, runner.LocalID),
		RunningSince: r.RunningSince, SeenAt: r.SeenAt,
	}
	c.Ended, c.EndedAt = lastEnd(r.LastStatus, r.LastReason, r.LastSettledAt)
	c.ParentBotID, c.ParentBotName = otherBot(botID, r.ParentBotID, r.ParentBotName)
	return c, nil
}

func forkOrigin(r sqlc.GetSessionDetailsRow) *Origin {
	if !r.ForkedFrom.Valid {
		return nil
	}
	return &Origin{ID: r.ForkedFrom.Int64, Title: r.ForkedFromTitle.String, Main: r.ForkedFromKey.String == MainKey}
}

// admit crosses the durable admission boundary with a stable request ID.
func (s *Service) admit(ctx context.Context, p sqlc.ListPendingSubmissionsRow) (resultErr error) {
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	// The fence covers the bot read, native creation, preparation, and the admission marker, so
	// a change of the default Runner never sees this input half admitted. The retry after a
	// change wakes it again.
	release, err := s.enterNative(p.BotID)
	if err != nil {
		return err
	}
	defer release()
	bot, err := s.q.GetBot(ctx, p.BotID)
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, p.SessionID)
	if err != nil {
		return err
	}
	var trace *slog.Logger
	var admissionErr error
	if p.Kind == "message" {
		environment := effectiveRunner(bot, conv.RunnerID)
		trace = receiptTrace(p.SessionID, p.ID).With("agent", p.BotID, "native_namespace", "private", "environment", environment)
		reason := "unknown"
		switch {
		case p.AdmittedAt.Valid:
			reason = "recovery"
		case !conv.ExecutionID.Valid:
			reason = "initialization"
		}
		started := time.Now()
		trace.InfoContext(ctx, "session input", "phase", "admission_attempt", "reason", reason, "queued_ms", max(0, s.now().UnixMilli()-p.CreatedAt))
		defer func() {
			err := cmp.Or(admissionErr, resultErr)
			trace.InfoContext(ctx, "session input", "phase", "admission_attempt_ended", "reason", admissionRetryReason(err), "elapsed_ms", time.Since(started).Milliseconds())
		}()
	}
	if conv.AbortPending != 0 {
		return errStopPending
	}
	options, err := s.admissionOptions(ctx, s.q, bot, conv)
	if err != nil {
		return s.admissionError(ctx, p.ID, err)
	}
	if strings.HasPrefix(p.ChannelKey, dream.Channel) {
		options.Instructions = dream.Instructions(p.BotID, options.Instructions)
	}
	ref, err := s.execution(ctx, conv.ID, p.BotID, options)
	if err != nil {
		return err
	}
	current, err := s.q.GetSubmission(ctx, p.ID)
	if err != nil {
		return err
	}
	if current.Status != "pending" {
		return nil
	}
	if current.StopRequested != 0 {
		return errStopPending
	}
	if p.Kind == "context_reset" {
		if err = s.engine.Reset(ctx, ref, p.ID, p.Content); err != nil {
			return s.admissionError(ctx, p.ID, err)
		}
		if err = s.markAdmitted(ctx, p.ID); err != nil {
			return err
		}
		return s.settle(ctx, p.ID, engine.Outcome{Status: "done"})
	}
	var attachments []engine.Attachment
	if err = json.Unmarshal([]byte(p.Attachments), &attachments); err != nil {
		return s.settle(ctx, p.ID, engine.Outcome{Status: "unanswered", Reason: err.Error()})
	}
	input := inputForSession(conv, options)
	input.RequestID, input.Content, input.Kind, input.Origin = p.ID, p.Content, p.Kind, p.Origin
	input.Attachments, input.WhenBusy = attachments, p.WhenBusy
	steerAcp := input.ACP && !input.Restricted && input.WhenBusy == "steer" && p.Origin == "web" && p.Kind == "message" &&
		len(attachments) == 0 && !strings.HasPrefix(p.Content, "/")
	if input.ACP && input.WhenBusy == "steer" {
		input.WhenBusy = "followUp"
	}
	input.BeforeAdmission = func(ctx context.Context) error { return s.checkAdmission(ctx, p.ID) }
	taskWake := p.Kind == "task_wake"
	if taskWake {
		// Keep the mutable wake in control storage while Main is busy.
		input.WhenBusy = "reject"
		input.Content = current.Content
		input.RefreshContent = func(ctx context.Context) (string, error) { return s.snapshotTaskWake(ctx, p.ID) }
	}
	switch {
	case taskWake && !input.ACP:
		input.ModelSuffix = systemTurnSuffix + taskWakeSuffix
	case !input.ACP && (input.Kind == "session_result" || input.Kind == "wake"):
		input.ModelSuffix = systemTurnSuffix
	case input.Origin == "automation" && input.Kind == "message" && !input.Automation:
		input.ModelSuffix = BoundRoutineCheckSuffix
	case isChannelOrigin(input.Origin) && input.Kind == "message":
		input.ModelSuffix = ChannelReplySuffix
	}
	if input.Kind == "wake" && isMonitorEvent(input.RequestID) {
		input.RequireRunner = true
		input.ValidateAdmission = func(ctx context.Context, ref engine.Ref) error {
			caller := engine.TaskContext{BotID: ref.BotID, ConversationID: ref.ID, SourceRequestID: p.ID}
			if err := s.authorizeMonitor(ctx, caller); err != nil {
				return fmt.Errorf("%w: monitor target is no longer valid", engine.ErrInvalidInput)
			}
			return nil
		}
	}
	if conv.ScopeRole != "" {
		input.Restricted = true
		input.ChildHasTask = input.Child
		input.WhenBusy = "reject"
		if t, err := s.q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: p.ID, SessionID: conv.ID}); err == nil {
			input.TaskContext, err = tasksvc.DecisionContext(ctx, s.q, t, conv.ScopeRole)
			if err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	if input.Child {
		input.Changed = func() { s.signal(conv.ID) }
	}
	sub, err := s.engine.Submit(ctx, ref, input)
	if errors.Is(err, engine.ErrAcpQueueFull) {
		admissionErr = err
		s.sessionGate(p.SessionID).acpBlocked.Store(true)
		return nil
	}
	if err != nil {
		admissionErr = err
		if errors.Is(err, errInputSettled) {
			return nil
		}
		if taskWake && errors.Is(err, ErrNoModel) {
			// Keep the pending wake slot so pointers survive until a model is configured.
			return err
		}
		if errors.Is(err, engine.ErrBusy) && (taskWake || input.Restricted && p.WhenBusy != "reject") {
			// Keep the receipt unadmitted, stop at the head of the queue, and let
			// the delivery backoff or active settlement wake us. Gate release
			// alone does not mean the native turn has finished.
			return err
		}
		if !taskWake && p.WhenBusy == "reject" && errors.Is(err, engine.ErrBusy) {
			// A rejected input is final. Retrying it would run it after the current run.
			return s.settle(ctx, p.ID, engine.Outcome{Status: "unanswered", Reason: rejectedBusy})
		}
		return s.admissionError(ctx, p.ID, err)
	}
	if taskWake {
		err = s.markTaskWakeAdmitted(ctx, p.ID)
	} else {
		if s.channelAdmission != nil {
			s.channelAdmission(p.BotID, p.Origin, p.ID, sub)
		}
		err = s.markAdmitted(ctx, p.ID)
	}
	if err != nil {
		return err
	}
	if steerAcp && sub.Text != "" {
		s.steerAcp(ctx, ref, p.SessionID, p.ID, input, sub.Text)
	}
	if !p.AdmittedAt.Valid {
		// Queued input runs now.
		s.activityChanged()
	}
	if trace != nil {
		trace.InfoContext(ctx, "session input", "phase", "admitted", "native_conversation_id", ref.ID, "native_submission_id", sub.ID, "prior_receipt", p.AdmittedAt.Valid)
	}
	if _, loaded := s.waiting.LoadOrStore(p.ID, struct{}{}); loaded {
		return nil
	}
	started := s.startWorker(func() {
		err := s.settleNative(p.SessionID, p.ID, sub, sub.ACP)
		s.waiting.Delete(p.ID)
		if err != nil && s.ctx.Err() == nil {
			receiptTrace(p.SessionID, p.ID).Warn("reconcile execution receipt", "reason", admissionRetryReason(err))
			s.retrySession(s.ctx, p.SessionID)
		}
	})
	if !started {
		receiptTrace(p.SessionID, p.ID).Warn("input worker did not start")
		s.waiting.Delete(p.ID)
	}
	return nil
}

var errInputSettled = errors.New("input is no longer pending")

// A cascading Stop can update this receipt during remote preparation. Check again
// before the native commit, without holding the control writer across either store.
func (s *Service) checkAdmission(ctx context.Context, id string) error {
	return s.checkAdmissionIn(ctx, s.q, id)
}

func (s *Service) checkAdmissionIn(ctx context.Context, q *sqlc.Queries, id string) error {
	source, err := q.GetSubmission(ctx, id)
	if err != nil {
		return err
	}
	if source.Status != "pending" {
		return errInputSettled
	}
	if source.StopRequested != 0 {
		return errStopPending
	}
	conv, err := q.GetSession(ctx, source.SessionID)
	if err != nil {
		return err
	}
	if conv.ScopeRole != "" {
		if _, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: id, SessionID: conv.ID}); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Task scope is no longer current", engine.ErrInvalidInput)
		} else if err != nil {
			return err
		}
	} else if source.Kind == "task_wake" {
		return fmt.Errorf("%w: legacy Task decision has no valid scope", engine.ErrInvalidInput)
	}

	return nil
}

// sessionOptions are the run settings of a session: its own model and thinking level, else the bot's.
func sessionOptions(bot sqlc.Bot, conv sqlc.Session) engine.Options {
	options := engine.Options{Cwd: conv.Cwd, Model: engine.ModelRef{Provider: bot.ModelProvider, ModelID: bot.ModelID}, ThinkingLevel: cmp.Or(conv.ThinkingLevel, bot.ThinkingLevel), Instructions: bot.Instructions, RunnerID: effectiveRunner(bot, conv.RunnerID), AcpMode: conv.AcpMode}
	if conv.ModelID != "" {
		options.Model = engine.ModelRef{Provider: conv.ModelProvider, ModelID: conv.ModelID}
	}
	return options
}

func (s *Service) markAdmitted(ctx context.Context, id string) error {
	return s.recordAdmission(ctx, s.q, id)
}

func (s *Service) recordAdmission(ctx context.Context, q *sqlc.Queries, id string) error {
	return q.AdmitSubmission(ctx, sqlc.AdmitSubmissionParams{ID: id, AdmittedAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}})
}

func (s *Service) admissionError(ctx context.Context, id string, err error) error {
	if errors.Is(err, engine.ErrInvalidInput) || errors.Is(err, engine.ErrNotFound) || errors.Is(err, ErrNoModel) {
		return s.settle(ctx, id, engine.Outcome{Status: "unanswered", Reason: err.Error()})
	}
	return err
}

// inputForSession supplies the session kind and scope used to select API extensions.
func inputForSession(conv sqlc.Session, options engine.Options) engine.Input {
	input := engine.Input{
		Options: options, Child: conv.IsChild != 0, Main: conv.ChannelKey == MainKey,
		Automation: strings.HasPrefix(conv.ChannelKey, "automation:"),
	}
	// Dream entries cite the sessions they read instead of using the chat source.
	if id, ok := strings.CutPrefix(conv.ChannelKey, dream.Channel); ok {
		input.Source = "dex:" + conv.BotID + "/dream/" + id
	} else {
		input.Source = fmt.Sprintf("dex:%s/chat/%d", conv.BotID, conv.ID)
	}
	input.Restricted = conv.ScopeRole != ""
	input.ChildHasTask = input.Child && input.Restricted
	return input
}

// settleNative records a native outcome. A native abort comes from Withdraw (Stop settles the receipt
// first). Withdraw holds the Session delivery lock from the abort to the receipt write, so waiting for
// the lock lets it finish first. The settlement then finds a withdrawn receipt and changes nothing,
// so no "No answer" reply goes to the channel. ACP settlement also holds the gate so it cannot
// release the queue slot before admission marks it full.
func (s *Service) settleNative(sessionID int64, id string, sub *engine.Submission, acp bool) error {
	event, err := sub.Wait(s.ctx)
	if acp || (event.Status == "unanswered" && event.Reason == "aborted") {
		unlock, err := s.lockSession(s.ctx, sessionID)
		if err != nil {
			return err
		}
		defer unlock()
		if acp {
			s.sessionGate(sessionID).acpBlocked.Store(false)
		}
	}
	if err != nil {
		return err
	}
	if event.Reason == "model_error" || event.Reason == "interrupted" {
		// An ACP receipt can predate native target metadata on a workspace upgrade.
		reason, err := s.acpTurnFailure(s.ctx, id)
		if err != nil {
			return err
		}
		if acp || reason != "" {
			event.Reason = cmp.Or(reason, acpNotRun)
		}
	}
	return s.settle(s.ctx, id, event)
}

func (s *Service) settle(ctx context.Context, id string, event engine.Outcome) error {
	event, err := s.withQuestion(ctx, id, event)
	if err != nil {
		return err
	}
	changed, parent, outboxPeer, err := s.settleInput(ctx, id, event)
	if err != nil || changed == 0 {
		return err
	}
	reply, err := s.q.GetSubmissionReply(ctx, id)
	if err != nil {
		return err
	}
	if reply.Origin == "automation" {
		s.Changes.Publish(change.TopicAutomations)
	}
	receiptTrace(reply.SessionID, id).InfoContext(ctx, "session input", "phase", "settled", "reason", settlementTraceReason(event))
	s.coordinationMu.Lock()
	if gate := s.delivery[reply.SessionID]; gate != nil {
		if gate.timer != nil && gate.timer.Stop() {
			gate.timer = nil
		}
		gate.delay = 0
	}
	s.coordinationMu.Unlock()
	s.signal(reply.SessionID)
	s.Wake()
	if parent != 0 {
		// The result is a new input of the parent session. Admission takes it from the database.
		s.signal(parent)
	}
	if s.notify != nil && outboxPeer != "" {
		s.notify(outboxPeer)
	}
	s.WakeAutomationOutbox(ctx, id)
	return nil
}

// activityChanged refreshes projections of committed input and question state.
func (s *Service) activityChanged() {
	s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard)
}

func (s *Service) signal(sessionID int64) {
	s.cancelStoppedCheck(sessionID)
	if s.changed != nil {
		s.changed(sessionID)
	}
}

// execution creates the native conversation once for the business record.
func (s *Service) execution(ctx context.Context, id int64, botID string, options engine.Options) (engine.Ref, error) {
	conv, err := s.q.GetSession(ctx, id)
	if err != nil {
		return engine.Ref{}, err
	}
	if conv.BotID != botID {
		return engine.Ref{}, errSessionInvalid
	}
	if conv.ExecutionID.Valid {
		return engine.Ref{BotID: botID, ID: conv.ExecutionID.Int64}, nil
	}
	ref, err := s.engine.Create(ctx, botID, options)
	if err != nil {
		return engine.Ref{}, err
	}
	err = s.q.SetExecution(ctx, sqlc.SetExecutionParams{ID: id, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if err == nil {
		s.signal(id)
	}
	return ref, err
}
