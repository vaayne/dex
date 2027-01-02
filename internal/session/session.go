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

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/background"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dream"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// Session is one conversation on one channel.
type Session struct {
	ProjectID                    string
	ProjectRunnerID, ProjectPath string
	SubscriptionID               string
	ReadOnly                     bool
	Cwd                          string
	// RunnerID is the explicit environment of the session, or empty when it inherits a location.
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
	LastSource        string
	EndedAt           int64
	SeenAt            int64 // when the Owner last saw the session
	Settings          Settings
	effectiveProvider string
	effectiveModelID  string

	// AutomationID names the Automation that owns this Session, or empty for ordinary chats.
	AutomationID string
	// ParentID is the session that created this child session. It is zero for any other session.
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
	// TaskKey and TaskTitle identify the Task currently or most recently associated with this Session.
	TaskKey, TaskTitle string
	// Attribution carries the validated grouping root and conflict status resolved by ResolveAttributions.
	Attribution Attribution
}

// Settings are the settings that one session overrides. An empty field follows the bot's setting.
// Provider and ModelID are both empty or both set; internal/settings validates them.
type Settings struct {
	Provider      string `json:"provider,omitempty"`
	ModelID       string `json:"modelId,omitempty"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

// ChannelContext records the platform identity that authorized channel input.
type ChannelContext struct {
	UploadBot      string `json:"uploadBot,omitempty"`
	ChannelID      string `json:"channelId,omitempty"`
	TargetID       int64  `json:"targetId,omitzero"`
	BindingVersion int64  `json:"bindingVersion,omitzero"`
	AccountID      string `json:"accountId,omitempty"`
	SenderID       string `json:"senderId,omitempty"`
	MessageID      string `json:"messageId,omitempty"`
	Edited         bool   `json:"edited,omitzero"`
	MediaKind      string `json:"mediaKind,omitempty"`
	MediaGroup     string `json:"mediaGroup,omitempty"`
}

// Message is direct input from Web or a paired channel.
type Message struct {
	ChannelContext ChannelContext
	ChannelNote    string
	AlbumSource    string
	SpeechSource   string
	ID             string
	Content        string
	Attachments    []engine.Attachment
	// AnswersQuestion is the ID of the open question that this message answers. A message with
	// this ID is an answer to that question; any other message leaves a question open.
	AnswersQuestion string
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
	cliMCP               *engine.CLIMCP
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
	liveChanged          func(sessionID int64)
	// StartBotDeletion transfers the committed reservation to an asynchronous cleanup.
	// False leaves the durable receipt for the next reconciliation.
	StartBotDeletion   func(context.Context, db.DeletedBot, *engine.DeleteLease, func()) bool
	ReclaimBotDeletion func(context.Context, db.DeletedBot)
	Changes            *change.Broker // Set before use.

	// The database holds work. A wake can coalesce without losing a submission.
	wake            chan struct{}
	waiting         sync.Map // deduplicates Wait goroutines; PiG owns execution state
	cliTurns        sync.Map // execution Ref -> turn cleanup channel
	applying        sync.Map // session ID -> the worker that applies its queued actions
	ctx             context.Context
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	db              *sql.DB
	monitorFireMu   sync.Mutex // one active scheduler batch; SQLite claims survive restart
	writeMu         sync.Mutex // writer-first control transactions; per bot if throughput matters
	resolveSettings func(context.Context, Settings) (Settings, error)
	background      *background.Manager
	tasks           *tasksvc.Service

	admissionMu    sync.RWMutex             // receipt changes, withdrawals and maintenance lease confirmation
	delivery       map[int64]*deliveryGate  // One entry per Session that used a gate since startup.
	botFences      map[string]*sync.RWMutex // One fence per bot; see botFence.
	coordinationMu sync.Mutex               // delivery registry, worker registration, and Run shutdown
	runnerOnline   chan struct{}            // broadcast under coordinationMu to admitted CLI turns

	admissionTimeout time.Duration
	dispatchRetry    retryBackoff

	maintenanceMu    sync.Mutex
	maintenanceTimer *time.Timer
	leaseUntil       atomic.Int64

	runningCheck atomic.Pointer[runningCheck] // at most one check under monitorFireMu
}

// New connects durable business receipts to native execution.
func New(db *sql.DB, bots *engine.Bots, now func() time.Time, notify func(string), changed func(int64)) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{db: db, q: sqlc.New(db), engine: bots, now: now, notify: notify, changed: changed, wake: make(chan struct{}, 1), ctx: ctx, cancel: cancel, delivery: make(map[int64]*deliveryGate), botFences: make(map[string]*sync.RWMutex)}
}

// Run reconciles receipts at startup and after a failed cross-store write.
func (s *Service) Run(ctx context.Context) {
	defer func() {
		s.coordinationMu.Lock()
		s.cancel()
		s.resetRetries()
		s.coordinationMu.Unlock()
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
			s.scheduleRetry(&s.dispatchRetry)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	}
}

// RetryNow restarts the retry delay and wakes admission. Call it when a resource that blocked
// admission, such as the session of a machine, is back.
func (s *Service) RetryNow() {
	s.coordinationMu.Lock()
	s.resetRetries()
	if s.runnerOnline != nil {
		close(s.runnerOnline)
		s.runnerOnline = nil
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

// ConfigureLiveChanged separates streaming transcript updates from durable board signals.
func (s *Service) ConfigureLiveChanged(fn func(int64)) { s.liveChanged = fn }

// reconcileSession runs with only the target Session's delivery gate held.
func (s *Service) reconcileSession(ctx context.Context, id int64, until string) error {
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	if err := s.reconcileStop(ctx, id); err != nil {
		return err
	}
	gate := s.sessionGate(id)
	pending, err := s.q.ListPendingSubmissions(ctx, id)
	if err != nil {
		return err
	}
	hasWaiting := false
	for _, p := range pending {
		if _, ok := s.waiting.Load(p.ID); ok {
			hasWaiting = true
			break
		}
	}
	var parked error
	for _, p := range pending {
		if p.WhenBusy == "steer" {
			if gate.steerBlocked.Load() {
				continue
			}
		} else if gate.queueBlocked.Load() {
			continue
		}
		if _, ok := s.waiting.Load(p.ID); !ok {
			if err := s.admitPending(ctx, p, hasWaiting); err != nil {
				if !errors.Is(err, errParkedBusy) || p.WhenBusy == "steer" {
					return err
				}
				parked = err
			} else if _, ok := s.waiting.Load(p.ID); ok {
				hasWaiting = true
			}
		}
		if p.ID == until {
			break
		}
	}
	return parked
}

// ErrMessageID means a message ID was reused for a different request.
var ErrMessageID = errors.New("the message ID belongs to another input")

// Send accepts Web input only. A destination key never supplies an identity.
// Non-chat keys (such as historical channel sessions) must already exist.
func (s *Service) Send(ctx context.Context, botID, channelKey string, m Message) (int64, error) {
	if strings.HasPrefix(channelKey, eventSessionPrefix) {
		return s.sendEventTuning(ctx, botID, channelKey, m)
	}
	if strings.HasPrefix(channelKey, eventResearchPrefix) {
		return 0, eventScopeError()
	}
	if channelKey != MainKey && !strings.HasPrefix(channelKey, sessionPrefix) {
		if _, err := s.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: botID, ChannelKey: channelKey}); errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		} else if err != nil {
			return 0, err
		}
	}
	return s.enqueue(ctx, botID, channelKey, "", db.SourceUser, "web", m, false)
}

// EnqueueDream isolates the digest and its tools from ordinary user input. The
// Dream owns the new Session through its input, whose ID is the Dream ID.
func (s *Service) EnqueueDream(ctx context.Context, botID, id, content string) error {
	_, err := s.enqueue(ctx, botID, sessionPrefix+id, "", db.SourceDream, "", Message{ID: id, Content: content}, false)
	return err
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
func (s *Service) SubmitMessage(ctx context.Context, channelID, peer, sourceKey string, m Message) error {
	return s.submitMessage(ctx, channelID, peer, sourceKey, m, false)
}

// AcceptMessage returns when the source receipt commits, without waiting for native admission.
func (s *Service) AcceptMessage(ctx context.Context, channelID, peer, sourceKey string, m Message) error {
	return s.submitMessage(ctx, channelID, peer, sourceKey, m, true)
}

func (s *Service) submitMessage(ctx context.Context, channelID, peer, sourceKey string, m Message, deferAdmission bool) error {
	if err := s.checkChannelPeer(peer); err != nil {
		return err
	}
	if channelID == "" || m.ChannelContext.ChannelID != channelID {
		return ErrChannelUnauthorized
	}
	m.ID = uuid.NewV7().String()
	if m.ReplyTo != "" {
		switch id, err := s.q.GetQuestionByMessage(ctx, sqlc.GetQuestionByMessageParams{ChannelID: channelID, Peer: peer, RemoteID: m.ReplyTo}); {
		case err == nil:
			m.AnswersQuestion = id
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	if m.AnswersQuestion == "" && m.ChannelNote != "" {
		m.Content = strings.TrimSpace(m.Content + "\n\n" + m.ChannelNote)
	}
	_, err := s.enqueue(ctx, m.ChannelContext.UploadBot, MainKey, sourceKey, db.SourceUser, peer, m, deferAdmission)
	if errors.Is(err, ErrQuestionClosed) && m.AnswersQuestion != "" && !m.QuestionOnly {
		return nil
	}
	return err
}

func (s *Service) enqueue(ctx context.Context, botID, channelKey, sourceKey, source, origin string, m Message, deferAdmission bool) (int64, error) {
	channelInput := sourceKey != "" || isChannelOrigin(origin)
	channelID := m.ChannelContext.ChannelID
	complete := false
	var deleted *db.DeletedBot
	reservation := s.reserveAnswerDelete(ctx, botID, sourceKey, origin, m)
	defer func() { reservation.finish() }()
	receiptCtx := ctx
	if reservation.lease != nil {
		receiptCtx = reservation.lease.Context() //nolint:contextcheck // Derived from ctx by ReserveDelete; shutdown cancels it.
	}
	createdReceipt := false
	boundTask := false
	sessionID, err := func() (int64, error) {
		ctx := receiptCtx
		s.admissionMu.RLock()
		defer s.admissionMu.RUnlock()
		// Known maintenance rejection must not create a web receipt that executes later.
		if origin == "web" && s.leaseUntil.Load() != 0 {
			return 0, engine.ErrMaintenance
		}
		// A platform source identifies an update across retries, even if its Bot
		// changed. Reuse the original receipt without deciding an action again.
		replay := func(prior sqlc.Submission) (int64, error) {
			m.ID = prior.ID
			complete = prior.Status != "pending" || prior.AdmittedAt.Valid
			if complete && !deferAdmission {
				return prior.SessionID, receiptError(prior)
			}
			return prior.SessionID, nil
		}
		// SQLite row order defines input order, including callers waiting for delivery.
		submittedAt := s.now().UnixMilli()
		tx, q, err := s.writeTransaction(ctx)
		if err != nil {
			return 0, err
		}
		defer func() { _ = tx.Rollback() }()
		var bot sqlc.Bot
		var conv sqlc.Session
		if channelInput {
			if m.ChannelContext.TargetID == 0 || channelID == "" {
				return 0, ErrChannelUnauthorized
			}
			conv, err = q.GetSession(ctx, m.ChannelContext.TargetID)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, ErrChannelUnauthorized
			}
			if err != nil {
				return 0, err
			}
			botID, channelKey = conv.BotID, conv.ChannelKey
		}
		sessionTitle := title(m.Content)
		if sessionTitle == "" && len(m.Attachments) > 0 {
			sessionTitle = title(m.Attachments[0].Name)
		}
		if channelInput && m.AnswersQuestion != "" {
			if err := s.checkChannelInput(ctx, q, channelID, origin, m.ChannelContext); err != nil {
				return 0, err
			}
			if sourceKey != "" {
				id, err := SubmissionSourceIn(ctx, q, sourceKey)
				if err != nil {
					return 0, err
				}
				if id != "" {
					prior, err := q.GetSubmission(ctx, id)
					if err != nil {
						return 0, err
					}
					if err := s.checkChannelCommand(ctx, q, sourceKey, botID, prior.SessionID); err != nil {
						return 0, err
					}
					return replay(prior)
				}
			}
			question, targetConv, err := s.channelQuestion(ctx, q, channelID, origin, m.ChannelContext, m.AnswersQuestion)
			if err != nil {
				return 0, err
			}
			if question.Status != "open" {
				// Only a fresh quote in this Main can become ordinary input.
				if question.Status != "consumed" || m.QuestionOnly || m.ReplyTo == "" || targetConv.ID != conv.ID {
					return 0, ErrQuestionClosed
				}
				m.AnswersQuestion = ""
			}
			conv = targetConv
			channelKey = conv.ChannelKey
			bot, err = q.GetBot(ctx, conv.BotID)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, db.ErrBotMissing
			}
			if err != nil {
				return 0, err
			}
			if err := s.checkChannelCommand(ctx, q, sourceKey, botID, conv.ID); err != nil {
				return 0, err
			}
		} else {
			// Input first makes deletion fail as busy; deletion first ends here.
			bot, err = q.GetBot(ctx, botID)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, db.ErrBotMissing
			}
			if err != nil {
				return 0, err
			}
			if conv.ID == 0 {
				if channelKey == MainKey {
					// Keep Main creation in the receipt transaction so a rejected input leaves no session.
					sessionTitle = bot.Name
				}
				conv, err = q.EnsureSession(ctx, sqlc.EnsureSessionParams{
					BotID: botID, ChannelKey: channelKey, Title: sessionTitle,
					CreatedAt: submittedAt,
				})
				if err != nil {
					return 0, err
				}
			}
			if channelInput {
				if err := s.checkChannelInput(ctx, q, channelID, origin, m.ChannelContext); err != nil {
					return 0, err
				}
				if err := m.ChannelContext.CheckBinding(ctx, q, channelID, origin); err != nil {
					return 0, err
				}
				if err := s.checkChannelCommand(ctx, q, sourceKey, botID, conv.ID); err != nil {
					return 0, err
				}
			}
		}
		if conv.ProjectID.Valid {
			if source != db.SourceUser && source != db.SourceEvent || (channelInput && conv.ID != m.ChannelContext.TargetID) {
				return 0, errProjectExecution
			}
			if _, err := projectContext(ctx, q, conv); err != nil {
				return 0, err
			}
		}
		bot, err = executionProfile(ctx, q, conv, bot)
		if err != nil {
			return 0, err
		}
		if source == db.SourceEvent {
			if err := checkSortingInput(ctx, q, conv, sqlc.Submission{ID: m.ID, Source: source}); err != nil {
				return 0, err
			}
			if _, err := s.eventOptions(ctx, q, bot, conv); err != nil {
				return 0, err
			}
		}
		if source == db.SourceUser {
			if dreaming, err := InDream(ctx, q, conv); err != nil || dreaming {
				return 0, cmp.Or(err, ErrNotFound)
			}
		}
		if !channelInput && source != db.SourceEvent && bot.ModelID == "" && conv.ModelID == "" {
			return 0, ErrNoModel
		}
		if m.SpeechSource != "" || m.AlbumSource != "" {
			if s.checkStagedInputIn == nil {
				return 0, fmt.Errorf("%w: staged input check is unavailable", errSessionInvalid)
			}
			if err := s.checkStagedInputIn(ctx, q, channelID, origin, m); err != nil {
				return 0, err
			}
		}
		attachments, err := json.Marshal(m.Attachments)
		if err != nil {
			return 0, err
		}
		delivery, scoped, err := tasksvc.ActiveDeliveryTask(ctx, q, conv.ID)
		if err != nil {
			return 0, err
		}
		if channelInput && m.AnswersQuestion == "" {
			if ok, err := acceptsScheduledInput(ctx, q, conv); err != nil || !ok {
				return 0, cmp.Or(err, ErrTaskConflict)
			}
		}

		content, answers := m.Content, false
		var decision answerDecision

		if sourceKey != "" {
			id, err := SubmissionSourceIn(ctx, q, sourceKey)
			if err != nil {
				return 0, err
			}
			if id != "" {
				prior, err := q.GetSubmission(ctx, id)
				if err != nil {
					return 0, err
				}
				return replay(prior)
			}
		}
		if m.AnswersQuestion != "" {
			// A retry of an answer that is stored already must not bind or wrap it again.
			switch _, err := q.GetSubmission(ctx, m.ID); {
			case errors.Is(err, sql.ErrNoRows):
				if decision, err = s.answerContent(ctx, tx, q, conv.BotID, conv.ID, m.AnswersQuestion, m.Content, origin, reservation); err != nil {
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
			Source:         source,
			WhenBusy:       m.WhenBusy,
			CreatedAt:      submittedAt,
		})
		if err != nil {
			return 0, err
		}
		if created == 0 {
			prior, err := q.GetSubmission(ctx, m.ID)
			if err != nil {
				return 0, err
			}
			if prior.SessionID != conv.ID || prior.Source != source || prior.Origin != origin || prior.Attachments != string(attachments) || cmp.Or(prior.WhenBusy, "followUp") != cmp.Or(m.WhenBusy, "followUp") {
				return 0, ErrMessageID
			}
			if scoped && delivery.Status == tasksvc.StatusInProgress {
				priorTask, err := taskForInput(ctx, q, m.ID)
				if err != nil {
					return 0, err
				}
				if priorTask != delivery.ID {
					return 0, ErrMessageID
				}
			}
			original, err := originalMessageContent(ctx, q, prior, m.AnswersQuestion)
			if err != nil {
				return 0, err
			}
			if original != m.Content {
				return 0, ErrMessageID
			}
			return replay(prior)
		}
		if err := checkInheritedTaskWorkdir(ctx, q, conv); err != nil {
			return 0, err
		}
		if answers {
			bound, err := q.AnswerQuestion(ctx, sqlc.AnswerQuestionParams{ID: m.AnswersQuestion, BotID: conv.BotID, SessionID: conv.ID, SubmissionID: sql.NullString{String: m.ID, Valid: true}, Outcome: decision.Outcome})
			if err != nil {
				return 0, err
			}
			if bound == 0 {
				return 0, ErrQuestionClosed
			}
			if err := q.CancelPendingQuestionOutboxBySource(ctx, sql.NullString{String: decision.SourceSubmissionID, Valid: true}); err != nil {
				return 0, err
			}
		}
		if scoped && delivery.Status == tasksvc.StatusInProgress {
			if err := tasksvc.BindInput(ctx, q, m.ID); err != nil {
				return 0, err
			}
			boundTask = true
		}
		if channelKey != MainKey && !isProjectMain(conv) && source != db.SourceDream {
			if err := q.SetFirstSessionTitle(ctx, sqlc.SetFirstSessionTitleParams{ID: conv.ID, Title: sessionTitle}); err != nil {
				return 0, err
			}
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		createdReceipt = true
		deleted = decision.deletion
		if s.channelIntake != nil && sourceKey != "" && m.ChannelContext.MessageID != "" && !m.QuestionOnly {
			s.channelIntake(channelID, origin, m.ID, m.ChannelContext)
		}
		return conv.ID, nil
	}()
	if createdReceipt && boundTask {
		s.Changes.Publish(change.TopicBoard)
	}
	// Isolate the deleted Bot before the receipt returns. Cleanup may join the
	// channel processing this answer, so it must run on a different stack.
	if deleted != nil {
		s.engine.MarkDeleted(deleted.BotID)
		s.engine.ForgetConversations(deleted.BotID, deleted.ConversationIDs)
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

// isPayloadTitle reports whether content is a machine envelope (tool JSON,
// task brief, code fence) rather than a readable first message. Such
// inputs never become session titles; the position stays open so a later
// readable message can still name the session. Keep the web mirror in
// apps/web/src/lib/session-title.ts in sync.
func isPayloadTitle(t string) bool {
	switch {
	case t == "":
		return true
	case strings.HasPrefix(t, "Dex Task: {"):
		return true
	case strings.HasPrefix(t, "<tool") || strings.HasPrefix(t, "<function") || strings.HasPrefix(t, "<invoke"):
		return true
	case strings.HasPrefix(t, "```"):
		return true
	}
	return isJSONEnvelope(t)
}

// isJSONEnvelope reports whether text is one whole JSON object or array, or a
// tool-input payload such as `bash {"command":"…"}`. Bracketed prose such as
// "[iOS] fix the settings page" is not an envelope, so readable titles that
// merely start with a bracket stay titles.
func isJSONEnvelope(t string) bool {
	if isJSONValue(t) {
		return true
	}
	head, rest, ok := strings.Cut(t, " ")
	return ok && isToolName(head) && isJSONValue(rest)
}

func isJSONValue(t string) bool {
	t = strings.TrimSpace(t)
	if t == "" || (t[0] != '{' && t[0] != '[') {
		return false
	}
	var value any
	return json.Unmarshal([]byte(t), &value) == nil
}

func isToolName(s string) bool {
	for i, r := range s {
		switch {
		case r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z'):
		case i > 0 && (('0' <= r && r <= '9') || r == '.' || r == '-'):
		default:
			return false
		}
	}
	return s != ""
}

func title(content string) string {
	t := strings.Join(strings.Fields(content), " ")
	if isPayloadTitle(t) {
		return ""
	}
	if utf8.RuneCountInString(t) <= titleLength {
		return t
	}
	return string([]rune(t)[:titleLength-1]) + "…"
}

// List returns the sessions of botID, newest activity first.
func (s *Service) List(ctx context.Context, botID string) ([]Session, error) {
	return s.list(ctx, botID, false)
}

// ListWork returns each Session once and identifies both sides of a cross-Bot link.
func (s *Service) ListWork(ctx context.Context, botID string) ([]Session, error) {
	return s.list(ctx, botID, true)
}

func (s *Service) list(ctx context.Context, botID string, work bool) ([]Session, error) {
	all := work && botID == ""
	rows, err := s.q.ListSessionSummaries(ctx, sqlc.ListSessionSummariesParams{BotID: botID, AllBots: boolInt(all)})
	if err != nil {
		return nil, err
	}
	questions, err := s.q.ListCurrentQuestions(ctx, sqlc.ListCurrentQuestionsParams{BotID: botID, AllBots: boolInt(all)})
	if err != nil {
		return nil, err
	}
	bySession := make(map[int64]*Question, len(questions))
	for _, row := range questions {
		if bySession[row.Question.SessionID], err = questionWithAnswer(row.Question, row.AnswerContent); err != nil {
			return nil, err
		}
	}
	sessions := make([]Session, 0, len(rows))
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		if isolatedEventSession(r.ChannelKey) {
			continue
		}
		item := Session{
			ProjectID: r.ProjectID.String, ProjectRunnerID: r.ProjectRunnerID, ProjectPath: r.ProjectPath, Cwd: r.Cwd, RunnerID: r.RunnerID, ID: r.ID, ChannelKey: r.ChannelKey, Title: r.Title, CreatedAt: r.CreatedAt, UpdatedAt: r.LastActivityAt,
			HasOwnerMessage: r.HasOwnerMessage != 0,
			Busy:            r.Pending > 0, Settings: Settings{Provider: r.ModelProvider, ModelID: r.ModelID, ThinkingLevel: r.ThinkingLevel},
			AutomationID: r.AutomationID, RunnerEditable: r.RunnerEditable != 0, ParentID: r.ParentID.Int64, Question: bySession[r.ID],
			ExecutionID: r.ExecutionID.Int64, RunningSince: r.RunningSince, SeenAt: r.SeenAt, effectiveProvider: r.EffectiveProvider, effectiveModelID: r.EffectiveModelID,
		}
		item.Ended, item.EndedAt = lastEnd(r.LastStatus, r.LastReason, r.LastSettledAt)
		item.LastSource = r.LastSource.String
		if work || r.BotID != botID {
			item.BotID, item.BotName = r.BotID, r.BotName
		}
		item.ParentBotID, item.ParentBotName = otherBot(botID, r.ParentBotID, r.ParentBotName)
		sessions = append(sessions, item)
		ids = append(ids, r.ID)
	}
	attrs, err := s.ResolveAttributions(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range sessions {
		applySessionAttribution(&sessions[i], attrs[sessions[i].ID])
	}
	return sessions, nil
}

func applySessionAttribution(item *Session, attr Attribution) {
	item.Attribution = attr
	if attr.SessionID == 0 {
		return
	}
	item.ParentID = attr.EffectiveParentID
	if attr.EffectiveParentID == 0 {
		item.ParentBotID, item.ParentBotName = "", ""
	}
	if attr.Conflict {
		item.TaskKey, item.TaskTitle = "", ""
		return
	}
	item.TaskKey, item.TaskTitle = attr.TaskKey, attr.TaskTitle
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
		ProjectID: r.ProjectID.String, ProjectRunnerID: r.ProjectRunnerID, ProjectPath: r.ProjectPath, Cwd: r.Cwd, RunnerID: r.RunnerID, ID: r.ID, ChannelKey: r.ChannelKey, Title: r.Title, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		HasOwnerMessage: r.HasOwnerMessage != 0,
		Busy:            r.Pending > 0, Settings: Settings{Provider: r.ModelProvider, ModelID: r.ModelID, ThinkingLevel: r.ThinkingLevel},
		AutomationID: r.AutomationID, RunnerEditable: r.RunnerEditable != 0, ParentID: r.ParentID.Int64, ExecutionID: r.ExecutionID.Int64, Question: question,
		ForkedFrom:        forkOrigin(r),
		effectiveProvider: r.EffectiveProvider, effectiveModelID: r.EffectiveModelID,
		RunningSince: r.RunningSince, SeenAt: r.SeenAt,
	}
	if isolatedEventSession(c.ChannelKey) {
		c.RunnerEditable = false
	}
	if id, ok := eventSubscriptionID(c.ChannelKey); ok {
		src, err := s.q.GetEventSessionEventSubscription(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Session{}, err
		}
		c.SubscriptionID, c.ReadOnly = id, true
		if err == nil {
			ok, err := eventSessionMatches(ctx, s.q, sqlc.Session{ID: r.ID, BotID: botID, ProjectID: r.ProjectID, ChannelKey: r.ChannelKey}, src)
			if err != nil {
				return Session{}, err
			}
			c.ReadOnly = !ok
		}
	}
	c.Ended, c.EndedAt = lastEnd(r.LastStatus, r.LastReason, r.LastSettledAt)
	c.ParentBotID, c.ParentBotName = otherBot(botID, r.ParentBotID, r.ParentBotName)
	if attr, ok, err := s.ResolveAttribution(ctx, id); err != nil {
		return Session{}, err
	} else if ok {
		applySessionAttribution(&c, attr)
	}
	return c, nil
}

func forkOrigin(r sqlc.GetSessionDetailsRow) *Origin {
	if !r.ForkedFrom.Valid {
		return nil
	}
	return &Origin{ID: r.ForkedFrom.Int64, Title: r.ForkedFromTitle.String, Main: r.ForkedFromKey.String == MainKey}
}

// admit crosses the durable admission boundary with a stable request ID.
func (s *Service) admit(parent context.Context, p sqlc.ListPendingSubmissionsRow) error {
	return s.admitPending(parent, p, false)
}

func (s *Service) admitPending(parent context.Context, p sqlc.ListPendingSubmissionsRow, hasWaiting bool) (resultErr error) {
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, cmp.Or(s.admissionTimeout, 90*time.Second))
	defer cancel()
	startedAt := time.Now()
	var stage atomic.Value
	stage.Store("prepare")
	logAttempt := func(phase, reason string) {
		receiptTrace(p.SessionID, p.ID).WarnContext(ctx, "session input", "agent", p.BotID, "phase", phase, "stage", stage.Load(), "reason", reason, "elapsed_ms", time.Since(startedAt).Milliseconds())
	}
	slow := time.AfterFunc(5*time.Second, func() { logAttempt("admission_slow", "in_progress") })
	defer func() {
		slow.Stop()
		if ctx.Err() == context.DeadlineExceeded && parent.Err() == nil {
			logAttempt("admission_timeout", "deadline")
		}
	}()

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
	conv, err := botSession(ctx, s.q, p.BotID, p.SessionID)
	if err != nil {
		return err
	}
	if conv.ProjectID.Valid && conv.RunnerID == "" {
		conv, err = s.pinLocation(ctx, conv)
		if err != nil {
			return err
		}
	}
	var trace *slog.Logger
	var admissionErr error
	if nativeKind(p.Source) == "message" {
		environment := effectiveRunner(conv.RunnerID)
		trace = receiptTrace(p.SessionID, p.ID).With("agent", p.BotID, "native_namespace", "private", "environment", environment)
		reason := "unknown"
		switch {
		case p.AdmittedAt.Valid:
			reason = "recovery"
		case !conv.ExecutionID.Valid:
			reason = "initialization"
		}
		trace.InfoContext(ctx, "session input", "phase", "admission_attempt", "reason", reason, "queued_ms", max(0, s.now().UnixMilli()-p.CreatedAt))
		defer func() {
			err := cmp.Or(admissionErr, resultErr)
			trace.InfoContext(ctx, "session input", "phase", "admission_attempt_ended", "reason", admissionRetryReason(err), "elapsed_ms", time.Since(startedAt).Milliseconds())
		}()
	}
	if conv.AbortPending != 0 {
		return errStopPending
	}
	originReceipt := sqlc.Submission{ID: p.ID, Source: p.Source}
	eventOrigin := eventInputOrigin(conv, originReceipt)
	var options engine.Options
	var eventModelErr error
	if eventOrigin != "" {
		if err := checkSortingInput(ctx, s.q, conv, originReceipt); err != nil {
			return s.admissionError(parent, p.ID, err)
		}
		options, err = s.eventOptions(ctx, s.q, bot, conv)
		if errors.Is(err, ErrNoModel) || errors.Is(err, engine.ErrModelsPending) {
			if !conv.ExecutionID.Valid {
				return nil
			}
			// A saved native receipt still settles after a model is removed.
			// BeforeAdmission keeps an input with no native receipt in the Inbox.
			eventModelErr, err = err, nil
		}
	} else {
		options, err = s.admissionOptions(ctx, s.q, bot, conv)
	}
	if err != nil {
		return s.admissionError(parent, p.ID, err)
	}
	if p.Source == db.SourceDream {
		options.Instructions = dream.Instructions(p.BotID, bot.Instructions)
	}
	ref := engine.Ref{BotID: conv.BotID, ID: conv.ExecutionID.Int64}
	if !conv.ExecutionID.Valid {
		stage.Store("create_execution")
		ref, err = s.createExecution(ctx, conv.ID, conv.BotID, options)
		if err != nil {
			return err
		}
	}
	stage.Store("prepare_input")
	current, err := pendingInput(ctx, s.q, p.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Source == db.SourceReset {
		stage.Store("reset")
		if err = s.engine.Reset(ctx, ref, p.ID, current.Content); err != nil {
			return s.admissionError(parent, p.ID, err)
		}
		if err = s.markAdmitted(ctx, p.ID); err != nil {
			return err
		}
		return s.settle(parent, p.ID, engine.Outcome{Status: "done"})
	}
	if current.Source == db.SourceUser && current.Content == "" && current.Attachments == "null" && current.AdmittedAt.Valid {
		recovered, err := s.engine.RecoveryOutcome(ctx, ref, p.ID)
		if err != nil {
			return err
		}
		if recovered.State == engine.RecoveryAbsent {
			return s.settle(parent, p.ID, engine.Outcome{Status: "unanswered", Reason: "interrupted"})
		}
	}
	var attachments []engine.Attachment
	if err = json.Unmarshal([]byte(current.Attachments), &attachments); err != nil {
		return s.settle(parent, p.ID, engine.Outcome{Status: "unanswered", Reason: err.Error()})
	}
	input, err := inputForSession(ctx, s.q, conv, options)
	if err != nil {
		return err
	}
	input.OwnerInput = s.ownerInput(current)
	source := current.Source
	input.RequestID, input.Content, input.Kind, input.Origin = current.ID, current.Content, nativeKind(source), nativeOrigin(current)
	input.Attachments, input.WhenBusy = attachments, current.WhenBusy
	if eventOrigin != "" {
		input.Origin = eventOrigin
		input.WhenBusy = "reject"
	}
	taskWake := source == db.SourceTask
	_, scoped, err := tasksvc.ActiveDeliveryTask(ctx, s.q, conv.ID)
	if err != nil {
		return err
	}
	// A delivery waits in control storage, never in a native follow-up queue,
	// except when steered directly by a timeline wake or Owner input.
	switch {
	case taskWake && current.WhenBusy == "steer" && !input.CLI:
		input.WhenBusy = "steer"
	case taskWake || (scoped && (source != db.SourceUser || current.WhenBusy != "steer")):
		input.WhenBusy = "reject"
	case input.CLI && current.WhenBusy == "steer":
		input.WhenBusy = "followUp"
	}
	// The first check runs before preparation. Later checks can run inside
	// the native commit, where a network quota probe would hold the writer.
	providersChecked := false
	input.BeforeAdmission = func(ctx context.Context) error {
		if eventModelErr != nil {
			return eventModelErr
		}
		// Submit skips this hook for a saved native input. Never admit a new
		// generation for a request that already has a CLI receipt.
		if attempt, err := s.q.GetCliAttempt(ctx, p.ID); err == nil {
			return fmt.Errorf("%w: %s", engine.ErrInvalidInput, cmp.Or(attempt.Failure.String, engine.CLIUnknownOutcome))
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := checkAdmission(ctx, s.q, p.ID); err != nil {
			return err
		}
		var runnerErr error
		if input.CLI {
			runnerErr = s.checkCLIWorkdir(ctx, ref, options.RunnerID, options.CLIRunnerID, current.CreatedAt)
			if runnerErr == nil && !providersChecked {
				runnerErr = s.checkCLIProviders(ctx, ref, options, current.CreatedAt)
				providersChecked = runnerErr == nil
			}
		} else if options.RunnerID != runner.LocalID {
			// An explicit, paired Machine must wait too. Unpaired environments
			// keep their normal tool and configuration errors.
			changedAt, err := s.q.GetRunnerPairingTime(ctx, sqlc.GetRunnerPairingTimeParams{
				RunnerID: options.RunnerID, CreatedAt: current.CreatedAt,
			})
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return err
			case changedAt > current.CreatedAt:
				return errRunnerPairingChanged
			case s.engine.RunnerOffline(ctx, ref, options.RunnerID):
				runnerErr = outbound.ErrOffline
			}
		}
		s.showRunnerWait(conv.ID, &s.sessionGate(conv.ID).queuedOffline, errors.Is(runnerErr, outbound.ErrOffline))
		return runnerErr
	}
	if taskWake {
		// The wake stays mutable in control storage while its Session is busy.
		if !current.AdmittedAt.Valid {
			_, _, files, err := s.taskWakeSnapshot(ctx, s.q, current)
			if err != nil {
				return err
			}
			input.Attachments = files
		}
		input.RefreshContent = func(ctx context.Context) (string, error) {
			return s.freezeTaskWake(ctx, p.ID, input.Attachments)
		}
	}
	switch {
	case eventOrigin == EventReportOrigin:
		input.ModelSuffix = "\n\n[" + eventReportGuidance + "]"
	case eventOrigin != "":
	case !input.CLI && current.SessionSenderID.Valid:
		input.ModelSuffix = independentRequestSuffix
	case !input.CLI && (taskWake || source == db.SourceChild || source == db.SourceWake):
		input.ModelSuffix = systemTurnSuffix
	case !input.CLI && source == db.SourceAutomation:
		input.ModelSuffix = BoundRoutineCheckSuffix
	case source == db.SourceUser && isChannelOrigin(current.Origin):
		input.ModelSuffix = ChannelReplySuffix
	}
	if source == db.SourceWake && current.SourceKey.String == current.ID {
		input.RequireRunner = isMonitorEvent(input.RequestID)
		input.ValidateAdmission = func(ctx context.Context, ref engine.Ref) error {
			err := authorizeWake(ctx, s.q, current, ref)
			if errors.Is(err, errMonitorTarget) || errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: monitor target is no longer valid", engine.ErrInvalidInput)
			}
			return err
		}
	}
	if input.ReportToMain, err = reportsToMain(ctx, s.q, conv, current); err != nil {
		return err
	}
	if input.TaskDelivery {
		if t, err := s.q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: p.ID, SessionID: conv.ID}); err == nil {
			input.TaskContext, err = tasksvc.DecisionContext(ctx, s.q, t)
			if err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	if input.Child {
		input.Changed = func() { s.signalLive(conv.ID) }
	}
	if input.CLI && current.WhenBusy == "steer" && !p.AdmittedAt.Valid && !taskWake && (!scoped || source == db.SourceUser) {
		if err := input.BeforeAdmission(ctx); err != nil {
			if errors.Is(err, errInputSettled) {
				return nil
			}
			return s.admissionError(parent, p.ID, err)
		}
		stage.Store("steer")
		outcome, steerErr := s.engine.SteerDexOARInput(ctx, ref, input)
		accepted := steerErr == nil && outcome.Kind == "accepted"
		// A shutdown can cancel the attempt after the CLI receives the input.
		receiptCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer finish()
		if errors.Is(steerErr, engine.ErrSteerUnknown) {
			admissionErr = steerErr
			return s.settle(receiptCtx, p.ID, engine.Outcome{Status: "unanswered", Reason: engine.ErrSteerUnknown.Error()})
		}
		if accepted {
			if err := s.markAdmitted(receiptCtx, p.ID); err != nil {
				return err
			}
			s.activityChanged()
			return s.settle(receiptCtx, p.ID, engine.Outcome{Status: "done"})
		}
		input.WhenBusy = "followUp"
	}
	stage.Store("submit")
	markBlocked := func() {
		gate := s.sessionGate(p.SessionID)
		gate.queueBlocked.Store(true)
		if p.WhenBusy == "steer" {
			gate.steerBlocked.Store(true)
		}
	}
	sub, err := s.engine.Submit(ctx, ref, input)
	if errors.Is(err, engine.ErrCLIQueueFull) {
		admissionErr = err
		markBlocked()
		return nil
	}
	if err != nil {
		admissionErr = err
		if errors.Is(err, errInputSettled) || (eventModelErr != nil && errors.Is(err, eventModelErr)) {
			return nil
		}
		if taskWake && errors.Is(err, ErrNoModel) {
			return s.settle(parent, p.ID, engine.Outcome{Status: "unanswered", Reason: tasksvc.DeliveryModelMissing})
		}
		// Other busy inputs stay pending for settlement or the delivery backoff.
		if eventOrigin == "" && !taskWake && current.WhenBusy == "reject" && errors.Is(err, engine.ErrBusy) {
			// A rejected input is final. Retrying it would run it after the current run.
			return s.settle(parent, p.ID, engine.Outcome{Status: "unanswered", Reason: rejectedBusy})
		}
		if hasWaiting && (errors.Is(err, engine.ErrBusy) || errors.Is(err, engine.ErrOriginBusy) || errors.Is(err, engine.ErrCLITargetBusy)) {
			markBlocked()
			return errors.Join(errParkedBusy, err)
		}
		return s.admissionError(parent, p.ID, err)
	}
	stage.Store("record_receipt")
	if !taskWake && s.channelAdmission != nil {
		var route ChannelContext
		if isChannelOrigin(current.Origin) {
			if err := json.Unmarshal([]byte(current.ChannelContext), &route); err != nil {
				return err
			}
		}
		s.channelAdmission(route.ChannelID, current.Origin, p.ID, sub)
	}
	// RefreshContent already froze a Task wake and recorded its admission.
	if err = s.markAdmitted(ctx, p.ID); err != nil {
		return err
	}
	if !p.AdmittedAt.Valid {
		// Queued input runs now.
		s.activityChanged()
		s.signal(p.SessionID)
	}
	if trace != nil {
		trace.InfoContext(ctx, "session input", "phase", "admitted", "native_conversation_id", ref.ID, "native_submission_id", sub.ID, "prior_receipt", p.AdmittedAt.Valid)
	}
	if _, loaded := s.waiting.LoadOrStore(p.ID, struct{}{}); loaded {
		return nil
	}
	started := s.startWorker(func() {
		err := s.settleNative(p.SessionID, p.ID, sub)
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

func pendingInput(ctx context.Context, q *sqlc.Queries, id string) (sqlc.Submission, error) {
	source, err := q.GetSubmission(ctx, id)
	switch {
	case err != nil:
		return source, err
	case source.Status != "pending":
		return source, errInputSettled
	case source.StopRequested != 0:
		return source, errStopPending
	default:
		return source, nil
	}
}

// Stop can race preparation. Use the transaction of the caller at the
// last boundary before native admission or a CLI claim.
func checkAdmission(ctx context.Context, q *sqlc.Queries, id string) error {
	source, err := pendingInput(ctx, q, id)
	if err != nil {
		return err
	}
	conv, err := q.GetSession(ctx, source.SessionID)
	if err != nil {
		return err
	}
	if err := checkSortingInput(ctx, q, conv, source); err != nil {
		return err
	}
	if err := checkRunScope(ctx, q, conv, source); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: Task scope is no longer current", engine.ErrInvalidInput)
	} else if err != nil {
		return err
	}
	if source.Source == db.SourceTask {
		if scoped, err := inDelivery(ctx, q, conv); err != nil {
			return err
		} else if !scoped {
			return fmt.Errorf("%w: Task wake has no delivery scope", engine.ErrInvalidInput)
		}
	}

	return nil
}

// sessionOptions are the run settings of a session: its model, thinking level and resolved location.
func sessionOptions(bot sqlc.Bot, conv sqlc.Session) engine.Options {
	options := engine.Options{Cwd: conv.Cwd, Model: engine.ModelRef{Provider: bot.ModelProvider, ModelID: bot.ModelID}, ThinkingLevel: cmp.Or(conv.ThinkingLevel, bot.ThinkingLevel), Instructions: bot.Instructions, RunnerID: effectiveRunner(conv.RunnerID)}
	if conv.ModelID != "" {
		options.Model = engine.ModelRef{Provider: conv.ModelProvider, ModelID: conv.ModelID}
		options.ThinkingLevel = conv.ThinkingLevel
	}
	return options
}

func (s *Service) markAdmitted(ctx context.Context, id string) error {
	return s.q.AdmitSubmission(ctx, sqlc.AdmitSubmissionParams{ID: id, AdmittedAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}})
}

func (s *Service) admissionError(ctx context.Context, id string, err error) error {
	if errors.Is(err, engine.ErrInvalidInput) || errors.Is(err, engine.ErrNotFound) || errors.Is(err, ErrNoModel) {
		return s.settle(ctx, id, engine.Outcome{Status: "unanswered", Reason: err.Error()})
	}
	return err
}

// inputForSession derives extension capabilities from the destination, not input authority.
func inputForSession(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, options engine.Options) (engine.Input, error) {
	o, err := q.GetSessionOwner(ctx, conv.ID)
	if err != nil {
		return engine.Input{}, err
	}
	input := engine.Input{
		Options: options, ProjectMain: isProjectMain(conv), Child: conv.ParentID.Valid, FrontDesk: conv.ChannelKey == MainKey || isProjectMain(conv),
	}
	if !input.Child {
		delivery, scoped, err := tasksvc.ActiveDeliveryTask(ctx, q, conv.ID)
		if err != nil {
			return engine.Input{}, err
		}
		input.TaskDelivery = scoped && delivery.ResponsibleSessionID.Int64 == conv.ID
	}
	// Dream entries cite the sessions they read instead of using the chat source.
	if o.DreamID != "" {
		input.Source = "dex:" + conv.BotID + "/dream/" + o.DreamID
	} else {
		input.Source = fmt.Sprintf("dex:%s/chat/%d", conv.BotID, conv.ID)
	}
	return input, nil
}

// settleNative records a native outcome. It always holds the Session delivery
// lock so blocked queued inputs are cleared only after any in-flight admission
// finishes, and so a withdrawn receipt settles before a worker can reply.
func (s *Service) settleNative(sessionID int64, id string, sub *engine.Submission) error {
	event, err := sub.Wait(s.ctx)
	unlock, lockErr := s.lockSession(s.ctx, sessionID)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	s.sessionGate(sessionID).clearBlocked()
	if err != nil {
		return err
	}
	if sub.CLI && (event.Reason == "model_error" || event.Reason == "interrupted") {
		reason, err := s.cliTurnFailure(s.ctx, id)
		if err != nil {
			return err
		}
		event.Reason = cmp.Or(reason, cliNotRun)
	}
	return s.settle(s.ctx, id, event)
}

func (s *Service) settle(ctx context.Context, id string, event engine.Outcome) error {
	event, err := s.withQuestion(ctx, id, event)
	if err != nil {
		return err
	}
	result, err := s.settleInput(ctx, id, event)
	if err != nil || result.sessionID == 0 {
		return err
	}
	if result.eventBatch {
		s.Changes.Publish(change.TopicSettings)
	}
	if result.automation {
		s.Changes.Publish(change.TopicAutomations)
		s.WakeAutomationOutbox(ctx, id)
	}
	receiptTrace(result.sessionID, id).InfoContext(ctx, "session input", "phase", "settled", "reason", settlementTraceReason(event))
	s.coordinationMu.Lock()
	if gate := s.delivery[result.sessionID]; gate != nil {
		gate.retry.reset()
	}
	s.coordinationMu.Unlock()
	s.signal(result.sessionID)
	s.Wake()
	if result.parent != 0 {
		// The result is a new input of the parent session. Admission takes it from the database.
		s.signal(result.parent)
	}
	if s.notify != nil && result.outboxPeer != "" {
		s.notify(result.outboxPeer)
	}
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

func (s *Service) signalLive(sessionID int64) {
	if s.liveChanged != nil {
		s.liveChanged(sessionID)
		return
	}
	s.signal(sessionID)
}

// createExecution binds a new conversation while admission holds the Session gate.
func (s *Service) createExecution(ctx context.Context, id int64, botID string, options engine.Options) (engine.Ref, error) {
	options.SessionID = id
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
