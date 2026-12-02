package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dream"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/notify"
)

func boolPtrOrTrue(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

// PublishedArtifact contains the link and the same bytes that the publisher stored.
type PublishedArtifact struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
	Body []byte `json:"-"`
}

// ConfigureArtifactPublisher binds the workspace publisher before recovery.
func (s *Service) ConfigureArtifactPublisher(publish func(context.Context, engine.TaskContext, string) (PublishedArtifact, error)) {
	s.publishArtifact = publish
}

// ToolPublishArtifact publishes a file without writing an Outbox message.
func (s *Service) ToolPublishArtifact(ctx context.Context, r engine.TaskContext, path string) (PublishedArtifact, error) {
	conv, _, err := s.artifactSource(ctx, s.q, r)
	if err != nil {
		return PublishedArtifact{}, err
	}
	if strings.HasPrefix(conv.ChannelKey, dream.Channel) {
		return PublishedArtifact{}, errors.New("dream sessions cannot publish artifacts")
	}
	return s.copyArtifact(ctx, r, path)
}

func (s *Service) copyArtifact(ctx context.Context, r engine.TaskContext, path string) (PublishedArtifact, error) {
	if s.publishArtifact == nil {
		return PublishedArtifact{}, errors.New("artifact service is unavailable")
	}
	return s.publishArtifact(ctx, r, path)
}

func (s *Service) artifactSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, source, err := liveToolSource(ctx, q, r)
	if err != nil {
		return conv, source, err
	}
	if source.ChannelRevoked != 0 {
		return conv, source, ErrChannelUnauthorized
	}
	if source.Producer == ProducerUser && isChannelOrigin(source.Origin) {
		var input ChannelContext
		if err := json.Unmarshal([]byte(source.ChannelContext), &input); err != nil {
			return conv, source, err
		}
		if err := s.checkChannelInput(ctx, q, conv.BotID, source.Origin, input); err != nil {
			return conv, source, err
		}
	}
	return conv, source, nil
}

func (s *Service) notifyDestination(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission, channel string) (string, ChannelContext, bool, error) {
	writeWeb := channel == "" && (source.Origin == "web" || source.Producer != ProducerUser)
	peer, route, err := s.notificationRoute(ctx, q, conv, channel)
	if errors.Is(err, errLatestChannelUnauthorized) && writeWeb {
		// Never fall back to an older channel or the static default. Keep the Web notice only.
		peer, err = "", nil
	}
	if err == nil && peer == "" && !writeWeb {
		err = errors.New("no default notification channel is configured")
	}
	return peer, route, writeWeb, err
}

// CheckNotifySend returns the reason a caller cannot send, before a tool policy can ask for approval.
func (s *Service) CheckNotifySend(ctx context.Context, r engine.TaskContext) (string, error) {
	conv, source, err := toolSource(ctx, s.q, r)
	if err != nil {
		return "", err
	}
	return notifySendDenial(conv, source), nil
}

func notifySendDenial(conv sqlc.Session, source sqlc.Submission) string {
	if conv.ParentID.Valid || source.Origin == "automation" || strings.HasPrefix(conv.ChannelKey, "automation:") {
		return "this session can only use notify_user with publishOnly: true"
	}
	if strings.HasPrefix(conv.ChannelKey, dream.Channel) {
		return "dream sessions cannot notify the user"
	}
	return ""
}

func (s *Service) ToolNotifyUser(ctx context.Context, r engine.TaskContext, a NotifyUserArgs) (string, error) {
	if strings.TrimSpace(a.Content) == "" || a.PublishOnly {
		return "", errors.New("notify_user requires non-empty content to send")
	}
	conv, source, err := toolSource(ctx, s.q, r)
	if err != nil {
		return "", err
	}
	if reason := notifySendDenial(conv, source); reason != "" {
		return "", errors.New(reason)
	}
	eventID := "notify:" + r.Key
	final := boolPtrOrTrue(a.Final)
	var artifact PublishedArtifact
	if a.Path != "" {
		// A committed call does not depend on the workspace or artifact still existing.
		if existing, err := s.q.FindNotificationReceipt(ctx, eventID); !errors.Is(err, sql.ErrNoRows) {
			return existing, err
		}
		if _, _, err := s.artifactSource(ctx, s.q, r); err != nil {
			return "", err
		}
		if _, _, _, err := s.notifyDestination(ctx, s.q, conv, source, a.Channel); err != nil {
			return "", err
		}
		// Runner reads and filesystem writes must not hold SQLite's writer.
		artifact, err = s.copyArtifact(ctx, r, a.Path)
		if err != nil {
			return "", err
		}
	}

	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if existing, err := q.FindNotificationReceipt(ctx, eventID); !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	if a.Path != "" {
		conv, source, err = s.artifactSource(ctx, q, r)
	} else {
		conv, source, err = toolSource(ctx, q, r)
	}
	if err != nil {
		return "", err
	}
	peer, route, writeWeb, err := s.notifyDestination(ctx, q, conv, source, a.Channel)
	if err != nil {
		return "", err
	}
	identity, err := json.Marshal(route)
	if err != nil {
		return "", err
	}
	sourceID := sql.NullString{String: source.ID, Valid: true}
	bindFiles := final && peer != "" && peer == source.Origin && sameChannelAccount(source.ChannelContext, route) && s.channelRoute(peer).Files
	deferrable := !a.Urgent
	if final && peer != "" {
		// Count the required replies before choosing the delivery time. The receipt
		// ID is fixed, and these updates roll back if enqueue fails.
		for _, id := range r.RunInputIDs {
			n, err := q.SetRequiredChannelReply(ctx, sqlc.SetRequiredChannelReplyParams{SubmissionID: id, OutboxID: eventID})
			if err != nil {
				return "", err
			}
			deferrable = deferrable && n == 0
		}
		if deferrable && bindFiles {
			hasFiles, err := q.HasUnboundOutboxFiles(ctx, sourceID)
			if err != nil {
				return "", err
			}
			deferrable = !hasFiles
		}
	}
	var webBody string
	body := a.Content
	// Keep empty artifacts in Dex. An empty workspace read may yield nil bytes,
	// and a native upload need not accept a zero-byte file.
	nativeFile := a.Path != "" && len(artifact.Body) > 0 && peer != "" && s.channelRoute(peer).Files
	if a.Path != "" {
		webBody = "[Download artifact](<" + artifact.URL + ">)\n\n" + a.Content
		if !nativeFile {
			// Keep the reference first so it survives truncation. A relative URL
			// is not a link outside Dex, and Dex has no trusted public base URL.
			body = "Open Dex and select Artifacts to download the file.\nDex reference: " + artifact.URL + "\n\n" + a.Content
		}
	}
	result, err := notify.EnqueueInTx(ctx, q, notify.Message{
		ID: eventID, EventID: eventID, BotID: conv.BotID, SessionID: conv.ID,
		SourceSubmissionID: sourceID, Kind: "proactive", Peer: peer, ChannelContext: string(identity),
		TopicKey: a.TopicKey, Body: body, WebBody: webBody, Now: s.now(), WriteWeb: writeWeb, AllowSupersede: true, Deferrable: deferrable,
	})
	if err != nil {
		return "", err
	}
	if nativeFile {
		if err := enqueueNotificationFile(ctx, q, result.ID, conv.BotID, sourceID, r.Key, artifact); err != nil {
			return "", err
		}
	}
	if final {
		if bindFiles {
			if err := bindFileDeliveries(ctx, q, result.ID, source.ID); err != nil {
				return "", err
			}
		} else if err := q.DeleteUnboundOutboxFiles(ctx, sourceID); err != nil {
			return "", err
		}
		for _, id := range r.RunInputIDs {
			if err := q.SetSubmissionExitAction(ctx, sqlc.SetSubmissionExitActionParams{ID: id, ExitAction: "notify_user"}); err != nil {
				return "", err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if peer != "" && s.notify != nil {
		s.notify(peer)
	}
	s.signal(conv.ID)
	return result.ID, nil
}

func enqueueNotificationFile(ctx context.Context, q *sqlc.Queries, notificationID, botID string, source sql.NullString, key string, artifact PublishedArtifact) error {
	n, err := q.CountOutboxFileSnapshots(ctx, source)
	if err != nil {
		return err
	}
	if n >= 10 {
		return errors.New("10 files are already queued for this input")
	}
	if err := q.CreateNotificationFile(ctx, sqlc.CreateNotificationFileParams{NotificationID: notificationID, Name: artifact.Name}); err != nil {
		return err
	}
	id := "file:" + notificationID
	inserted, err := q.InsertNotificationFileSnapshot(ctx, sqlc.InsertNotificationFileSnapshotParams{
		ID: id, BotID: botID, SubmissionID: source, OutboxID: sql.NullString{String: id, Valid: true},
		OperationKey: key, Name: artifact.Name, MimeType: http.DetectContentType(artifact.Body), Body: artifact.Body,
	})
	if err != nil {
		return err
	}
	if inserted == 0 {
		return errors.New("native attachment route was denied")
	}
	return nil
}

// ToolReportParent writes a report wake for the direct parent session.
func (s *Service) ToolReportParent(ctx context.Context, r engine.TaskContext, a ReportParentArgs) (string, error) {
	if strings.TrimSpace(a.Content) == "" {
		return "", errors.New("session_report requires non-empty content")
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	conv, err := toolCallerIn(ctx, q, r)
	if err != nil {
		return "", err
	}
	source, err := q.GetSubmission(ctx, r.SourceRequestID)
	if err != nil {
		return "", err
	}
	bodyText, cut := cutRunes(a.Content, textLimit)
	if cut {
		bodyText += fmt.Sprintf("\n[The report is cut. Read the child session with session_read: id %d.]", conv.ID)
	}
	if !conv.ParentID.Valid {
		return "", errors.New("only child sessions can report to a parent")
	}
	if archived, err := q.SessionBotArchived(ctx, conv.ParentID.Int64); err != nil {
		return "", err
	} else if archived != 0 {
		return "", errors.New("parent session bot is archived")
	}
	body := sessionResult{
		Session: strconv.FormatInt(conv.ID, 10),
		Title:   conv.Title,
		Turn:    source.ID,
		Outcome: "done",
		Answer:  bodyText,
	}
	content, err := json.Marshal(struct {
		Result sessionResult `json:"session-result"`
	}{body})
	if err != nil {
		return "", err
	}
	// A replay uses the original tool task key. The insert ignores that same ID.
	resultID := "report:" + r.Key
	now := s.now().UnixMilli()
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID:          resultID,
		SessionID:   conv.ParentID.Int64,
		Content:     string(content),
		Attachments: "null",
		Origin:      cmp.Or(source.Origin, "web"),
		Producer:    ProducerSubSession,
		Kind:        "session_result",
		CreatedAt:   now,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.activityChanged()
	s.signal(conv.ParentID.Int64)
	s.Wake()
	return resultID, nil
}

func (s *Service) ToolRecentOutbox(ctx context.Context, ref engine.Ref) ([]OutboxSummary, error) {
	conv, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{
		BotID: ref.BotID,

		ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true},
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListRecentDeliveredOutbox(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	out := make([]OutboxSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, OutboxSummary{
			ID:          row.ID,
			Kind:        row.Kind,
			Peer:        row.Peer,
			TopicKey:    row.TopicKey,
			Body:        cmp.Or(row.Body, row.Reason),
			DeliveredAt: row.DeliveredAt.Int64,
		})
	}
	return out, nil
}

// OutboxEntry is one outbound delivery record visible to the Web UI for a conversation.
type OutboxEntry struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Peer        string `json:"peer"`
	TopicKey    string `json:"topicKey"`
	Body        string `json:"body"`
	Reason      string `json:"reason"`
	Status      string `json:"status"`
	Error       string `json:"error"`
	RetryAt     int64  `json:"retryAt"`
	CreatedAt   int64  `json:"createdAt"`
	DeliveredAt int64  `json:"deliveredAt"`
}

// ListOutbox returns recent outbound messages for a conversation.
func (s *Service) ListOutbox(ctx context.Context, botID string, sessionID int64) ([]OutboxEntry, error) {
	if _, err := s.Get(ctx, botID, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListOutboxBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]OutboxEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, OutboxEntry{
			ID:          row.ID,
			Kind:        row.Kind,
			Peer:        row.Peer,
			TopicKey:    row.TopicKey,
			Body:        row.Body,
			Reason:      row.Reason,
			Status:      row.Status,
			Error:       row.Error,
			RetryAt:     row.RetryAt,
			CreatedAt:   row.CreatedAt,
			DeliveredAt: row.DeliveredAt.Int64,
		})
	}
	return out, nil
}

func writeOutboxOnSettle(ctx context.Context, q *sqlc.Queries, sub sqlc.Submission, conv sqlc.Session, event engine.Outcome, now int64) (string, error) {
	if conv.ParentID.Valid {
		return "", nil
	}
	if sub.ExitAction == "ask_user" {
		question, err := q.GetQuestionBySource(ctx, sub.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if question.Queued != 0 {
			return "", nil
		}
	}
	// Priority 1: delegated child inputs only report back to their parent session, never directly to a channel.
	if sub.ParentRequestID.Valid {
		return "", nil
	}
	if event.Status == "done" {
		if sub.Kind != "message" {
			return "", nil
		}
		runIDs := event.RunInputIDs
		if len(runIDs) == 0 {
			if event.AnswerID > 0 {
				// Run membership/order cannot be verified for this native answer; never guess a destination.
				if err := q.DeleteUnboundOutboxFiles(ctx, sql.NullString{String: sub.ID, Valid: true}); err != nil {
					return "", err
				}
				return "", nil
			}
			runIDs = []string{sub.ID}
		}
		var firstRow *sqlc.Submission
		var lastUser *sqlc.Submission
		for i, rid := range runIDs {
			row, err := q.GetSubmission(ctx, rid)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return "", err
			}
			if i == 0 {
				cp := row
				firstRow = &cp
			}
			if row.Producer == ProducerUser && row.Kind == "message" {
				cp := row
				lastUser = &cp
			}
		}
		// Pure background runs (no user input) never auto-send to channels; only the last user input
		// placed in the answering run decides whether the final reply goes to Web or a Channel.
		// When the Run's source input shares the winning channel destination, let it own the
		// Outbox row so send_file and ask_user side effects bound to Inputs[0] stay attached.
		var owner *sqlc.Submission
		if lastUser != nil && lastUser.ReplyChannel != "" && lastUser.ReplyPeer != "" {
			owner = lastUser
			if firstRow != nil && firstRow.Producer == ProducerUser && firstRow.Kind == "message" &&
				firstRow.ReplyChannel == lastUser.ReplyChannel && firstRow.ReplyPeer == lastUser.ReplyPeer {
				owner = firstRow
			}
		}
		if owner == nil || owner.ID != sub.ID {
			if err := q.DeleteUnboundOutboxFiles(ctx, sql.NullString{String: sub.ID, Valid: true}); err != nil {
				return "", err
			}
			return "", nil
		}
		if sub.ExitAction == "notify_user" {
			if err := q.DeleteUnboundOutboxFiles(ctx, sql.NullString{String: sub.ID, Valid: true}); err != nil {
				return "", err
			}
			return "", nil
		}
		peer := owner.ReplyChannel + ":" + owner.ReplyPeer
		kind := "reply"
		if sub.ExitAction == "ask_user" {
			kind = "question"
		} else if _, err := q.GetQuestionBySource(ctx, sub.ID); err == nil {
			kind = "question"
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		identity := sub.ChannelContext
		eventID := "reply:" + conv.BotID + ":" + sub.ID
		if event.AnswerID > 0 {
			eventID = fmt.Sprintf("reply:%s:%d:%d", conv.BotID, conv.ID, event.AnswerID)
		}
		status, deliveredAt := outboxInitialStatus(peer, sub.ChannelRevoked, now)
		result, err := notify.EnqueueInTx(ctx, q, notify.Message{
			ID:                 sub.ID,
			EventID:            eventID,
			BotID:              conv.BotID,
			SessionID:          conv.ID,
			SourceSubmissionID: sql.NullString{String: sub.ID, Valid: true},
			Kind:               kind,
			Peer:               peer,
			ChannelContext:     identity,
			Body:               event.Answer,
			Status:             status,
			Now:                time.UnixMilli(now),
			DeliveredAt:        deliveredAt,
		})
		if err != nil {
			return "", err
		}
		if _, err := q.SetRequiredChannelReply(ctx, sqlc.SetRequiredChannelReplyParams{SubmissionID: sub.ID, OutboxID: result.ID}); err != nil {
			return "", err
		}
		if err := bindFileDeliveries(ctx, q, result.ID, sub.ID); err != nil {
			return "", err
		}
		if status == "pending" {
			return peer, nil
		}
		return "", nil
	}

	if sub.Kind == "message" && sub.Producer == ProducerUser && sub.ReplyChannel != "" && sub.ReplyPeer != "" {
		if event.Reason == "withdrawn" || event.Reason == "stopped" || event.Reason == "aborted" || sub.ChannelRevoked != 0 {
			return "", nil
		}
		peer := sub.ReplyChannel + ":" + sub.ReplyPeer
		status, deliveredAt := outboxInitialStatus(peer, sub.ChannelRevoked, now)
		if _, err := notify.EnqueueInTx(ctx, q, notify.Message{
			ID:                 sub.ID,
			EventID:            "reply:" + conv.BotID + ":" + sub.ID,
			BotID:              conv.BotID,
			SessionID:          conv.ID,
			SourceSubmissionID: sql.NullString{String: sub.ID, Valid: true},
			Kind:               "reply",
			Peer:               peer,
			ChannelContext:     sub.ChannelContext,
			Reason:             event.Reason,
			Status:             status,
			Now:                time.UnixMilli(now),
			DeliveredAt:        deliveredAt,
		}); err != nil {
			return "", err
		}
		if status == "pending" {
			return peer, nil
		}
		return "", nil
	}

	return "", nil
}

func outboxInitialStatus(peer string, channelRevoked int64, now int64) (string, sql.NullInt64) {
	if peer == "" {
		return "sent", sql.NullInt64{Int64: now, Valid: true}
	}
	if channelRevoked != 0 {
		return "failed", sql.NullInt64{}
	}
	return "pending", sql.NullInt64{}
}

var errLatestChannelUnauthorized = errors.New("the latest channel input is no longer authorized; specify a paired channel")

// notificationRoute selects the destination of notify_user. An explicit channel must be paired.
// With no channel, the Bot's latest direct channel input wins, whatever started this turn. Only a
// Bot with no channel input uses the primary notification target. The route keeps the sender, so
// a later revocation of that sender still cancels the pending delivery.
func (s *Service) notificationRoute(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, channel string) (string, ChannelContext, error) {
	if channel == "" {
		latest, err := latestChannelIngress(ctx, q, conv.BotID)
		if errors.Is(err, sql.ErrNoRows) {
			target, err := q.GetPrimaryNotificationTarget(ctx, conv.BotID)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ChannelContext{}, nil
			}
			if err != nil {
				return "", ChannelContext{}, err
			}
			return target.Peer, ChannelContext{AccountID: target.AccountID}, nil
		}
		if err != nil {
			return "", ChannelContext{}, err
		}
		var input ChannelContext
		if err := json.Unmarshal([]byte(latest.ChannelContext), &input); err != nil {
			return "", ChannelContext{}, err
		}
		if latest.ChannelRevoked != 0 {
			return "", ChannelContext{}, errLatestChannelUnauthorized
		}
		if err := s.checkChannelInput(ctx, q, conv.BotID, latest.Peer, input); errors.Is(err, ErrChannelUnauthorized) {
			return "", ChannelContext{}, errLatestChannelUnauthorized
		} else if err != nil {
			return "", ChannelContext{}, err
		}
		return latest.Peer, ChannelContext{AccountID: input.AccountID, SenderID: input.SenderID}, nil
	}
	platform, _, explicitPeer := strings.Cut(channel, ":")
	paired, err := q.ListPairedChannel(ctx, sqlc.ListPairedChannelParams{BotID: conv.BotID, Platform: platform})
	if err != nil {
		return "", ChannelContext{}, err
	}
	if !explicitPeer && len(paired) > 1 {
		return "", ChannelContext{}, errors.New("multiple targets are paired; specify the channel and target")
	}
	for _, p := range paired {
		if !explicitPeer || p.Peer == channel {
			return p.Peer, ChannelContext{AccountID: p.AccountID}, nil
		}
	}
	return "", ChannelContext{}, errors.New("notification channel is not paired")
}

// latestChannelIngress returns the newer of the latest direct channel message and the latest
// completed shared channel command. In the same millisecond, the message wins.
func latestChannelIngress(ctx context.Context, q *sqlc.Queries, botID string) (sqlc.GetLatestChannelMessageRow, error) {
	message, err := q.GetLatestChannelMessage(ctx, botID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return message, err
	}
	found := err == nil
	command, err := q.GetLatestChannelCommand(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		if !found {
			return message, sql.ErrNoRows
		}
		return message, nil
	}
	if err != nil {
		return message, err
	}
	if found && message.ReceivedAt >= command.ReceivedAt {
		return message, nil
	}
	return sqlc.GetLatestChannelMessageRow{ID: command.SourceKey, Peer: command.Peer, ChannelContext: command.ChannelContext, ReceivedAt: command.ReceivedAt}, nil
}

// sameChannelAccount reports whether the source input came through the account of the route.
// Files staged for one account must not follow a notification through another account.
func sameChannelAccount(source string, route ChannelContext) bool {
	var input ChannelContext
	return json.Unmarshal([]byte(source), &input) == nil && input.AccountID == route.AccountID
}

func bindFileDeliveries(ctx context.Context, q *sqlc.Queries, outboxID, sourceID string) error {
	source := sql.NullString{String: sourceID, Valid: true}
	if err := q.CreateFileDeliveries(ctx, sqlc.CreateFileDeliveriesParams{OutboxID: outboxID, SubmissionID: source}); err != nil {
		return err
	}
	if err := q.BindFileDeliveries(ctx, source); err != nil {
		return err
	}
	// An unpaired destination has no pending row to own the snapshot.
	return q.DeleteUnboundOutboxFiles(ctx, source)
}

// WakeAutomationOutbox nudges channel delivery after commit without waking any conversation.
func (s *Service) WakeAutomationOutbox(ctx context.Context, runID string) {
	if s.notify != nil {
		if peer, err := s.q.GetPendingAutomationOutboxPeer(ctx, "remind:"+runID); err == nil {
			s.notify(peer)
		}
	}
}

func routineFailure(run sqlc.AutomationRun) bool {
	if run.Status == "skipped" {
		switch run.Reason.String {
		case RoutineSkipNoModel, RoutineSkipMissed, routineSkipTargetSession:
			return true
		default:
			reason := run.Reason.String
			return strings.HasPrefix(reason, routineRunnerPrefix) &&
				(strings.HasSuffix(reason, routineUnavailableSuffix) || strings.HasSuffix(reason, routineRemovedSuffix))
		}
	}
	return run.Outcome == "failed"
}

func queueAutomationOutbox(ctx context.Context, q *sqlc.Queries, runID string, convID int64, now int64) error {
	run, err := q.GetAutomationRun(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // Other inputs also use settlement.
	}
	if err != nil {
		return err
	}
	failure := routineFailure(run)
	if failure {
		// Only the immediately preceding finished run can suppress a failure alert. Do not
		// use or update automation_report's business duplicate flag for this decision.
		prior, err := q.GetPreviousFinishedAutomationRun(ctx, runID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && routineFailure(prior.AutomationRun) && prior.AutomationRun.Reason.String == run.Reason.String &&
			!routineCanceled(prior.ExecutionStatus.String, prior.ExecutionReason.String) {
			return nil
		}
	} else if run.Outcome != "changed" || run.Duplicate != 0 {
		return nil
	}
	info, err := q.GetAutomationOutboxInfo(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return q.SetAutomationRunNotificationNote(ctx, sqlc.SetAutomationRunNotificationNoteParams{ID: runID, NotificationNote: "not delivered: no notification target"})
	}
	if err != nil {
		return err
	}
	source := sql.NullString{String: runID, Valid: convID != 0}
	if convID == 0 {
		convID, err = q.GetAutomationOutboxSession(ctx, info.BotID)
		if errors.Is(err, sql.ErrNoRows) {
			return q.SetAutomationRunNotificationNote(ctx, sqlc.SetAutomationRunNotificationNoteParams{ID: runID, NotificationNote: "not delivered: no existing bot conversation"})
		}
		if err != nil {
			return err
		}
	}
	outcome := run.Outcome
	if failure {
		outcome = "failed"
	}
	body := info.Name + ": " + outcome + "\n" + cmp.Or(run.Summary, run.Reason.String)
	// A failure alert is not a replaceable result summary. A different reason (or the
	// same reason after a success) must not supersede an alert still waiting to send.
	var topicKey string
	if !failure {
		topicKey = "automation:" + run.AutomationID
	}
	chCtx, err := json.Marshal(struct {
		AccountID string `json:"accountId"`
	}{AccountID: info.AccountID})
	if err != nil {
		return err
	}
	_, err = notify.EnqueueInTx(ctx, q, notify.Message{
		ID:                 "automation:" + runID,
		EventID:            "remind:" + runID,
		BotID:              info.BotID,
		SessionID:          convID,
		SourceSubmissionID: source,
		Kind:               "automation",
		Peer:               info.Peer,
		ChannelContext:     string(chCtx),
		TopicKey:           topicKey,
		Body:               body,
		Now:                time.UnixMilli(now),
		AllowSupersede:     !failure,
		Deferrable:         true,
	})
	return err
}
