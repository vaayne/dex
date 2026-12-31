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
	"time"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
)

func (s *Service) artifactSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, source, err := liveWorkSource(ctx, q, r)
	if err != nil {
		return conv, source, err
	}
	if source.Source == db.SourceUser && isChannelOrigin(source.Origin) {
		var input ChannelContext
		if err := json.Unmarshal([]byte(source.ChannelContext), &input); err != nil {
			return conv, source, err
		}
		if err := s.checkChannelInput(ctx, q, cmp.Or(input.OwnerID, conv.BotID), source.Origin, input); err != nil {
			return conv, source, err
		}
	}
	return conv, source, nil
}

func (s *Service) notifyDestination(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission, channel string) (string, ChannelContext, bool, error) {
	writeWeb := channel == "" && (source.Origin == "web" || source.Source != db.SourceUser)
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

func notifySendDenial(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission) (string, error) {
	if source.SessionSenderID.Valid {
		return "the outcome of an independent request goes to its submitting Main", nil
	}
	o, err := q.GetSessionOwner(ctx, conv.ID)
	if err != nil {
		return "", err
	}
	if source.Source == db.SourceAutomation {
		return "this session cannot notify the user. Use artifact_publish to share a file; Dex attaches the last published file to the automation notification.", nil
	}
	if o.DreamID != "" {
		return "dream sessions cannot notify the user", nil
	}
	return "", nil
}

// NotifyResult is the outcome of a queued notice. Artifact names the Version that this call sent.
// A replay of a committed call has no Artifact.
type NotifyResult struct {
	OutboxID string
	Artifact *ArtifactRef
}

// ToolNotify queues a notice. A call with an Artifact reads that published Version. The order is:
// return an existing receipt; check the source and route; read the Version outside the
// transaction; check again and enqueue inside it.
func (s *Service) ToolNotify(ctx context.Context, r engine.TaskContext, a NotifyUserArgs) (NotifyResult, error) {
	if strings.TrimSpace(a.Content) == "" {
		return NotifyResult{}, errors.New("notify_user requires non-empty content to send")
	}
	hasFile := a.ArtifactID != "" || a.Version != 0
	if hasFile && (a.ArtifactID == "" || a.Version < 1) {
		return NotifyResult{}, errors.New("notify_user requires both artifactId and version to attach a file")
	}
	eventID := "notify:" + r.Key
	final := boolDefaultTrue(a.Final)
	var attachment *notify.Attachment
	var ref *ArtifactRef
	if hasFile {
		// A committed call does not depend on the Artifact still existing.
		if existing, err := s.q.FindNotificationReceipt(ctx, eventID); !errors.Is(err, sql.ErrNoRows) {
			return NotifyResult{OutboxID: existing}, err
		}
		conv, source, err := s.notifySource(ctx, s.q, r, true)
		if err != nil {
			return NotifyResult{}, err
		}
		if _, _, _, err := s.notifyDestination(ctx, s.q, conv, source, a.Channel); err != nil {
			return NotifyResult{}, err
		}
		// Filesystem reads must not hold SQLite's writer.
		attachment, ref, err = s.notifyArtifact(a.ArtifactID, a.Version, r.Key)
		if err != nil {
			return NotifyResult{}, err
		}
	}

	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return NotifyResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if existing, err := q.FindNotificationReceipt(ctx, eventID); !errors.Is(err, sql.ErrNoRows) {
		return NotifyResult{OutboxID: existing}, err
	}
	conv, source, err := s.notifySource(ctx, q, r, hasFile)
	if err != nil {
		return NotifyResult{}, err
	}
	peer, route, writeWeb, err := s.notifyDestination(ctx, q, conv, source, a.Channel)
	if err != nil {
		return NotifyResult{}, err
	}
	identity, err := json.Marshal(route)
	if err != nil {
		return NotifyResult{}, err
	}
	sourceID := sql.NullString{String: source.ID, Valid: true}
	deferrable := !a.Urgent
	if final && peer != "" {
		// Count the required replies before choosing the delivery time. The receipt
		// ID is fixed, and these updates roll back if enqueue fails.
		for _, id := range r.RunInputIDs {
			n, err := q.SetRequiredChannelReply(ctx, sqlc.SetRequiredChannelReplyParams{SubmissionID: id, OutboxID: eventID})
			if err != nil {
				return NotifyResult{}, err
			}
			deferrable = deferrable && n == 0
		}
	}
	result, err := notify.EnqueueInTx(ctx, q, notify.Message{
		ID: eventID, EventID: eventID, BotID: cmp.Or(route.OwnerID, conv.BotID), WebBotID: conv.BotID, SessionID: conv.ID,
		SourceSubmissionID: sourceID, Kind: "proactive", Peer: peer, ChannelContext: string(identity),
		TopicKey: a.TopicKey, Body: a.Content, Attachment: attachment, ShapeAttachment: s.channelPolicy.ShapeAttachment,
		Now: s.now(), WriteWeb: writeWeb, AllowSupersede: true, Deferrable: deferrable,
	})
	if err != nil {
		return NotifyResult{}, err
	}
	if final {
		for _, id := range r.RunInputIDs {
			if err := q.SetSubmissionExitAction(ctx, sqlc.SetSubmissionExitActionParams{ID: id, ExitAction: "notify_user"}); err != nil {
				return NotifyResult{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return NotifyResult{}, err
	}
	if peer != "" && s.notify != nil {
		s.notify(peer)
	}
	s.signal(conv.ID)
	return NotifyResult{OutboxID: result.ID, Artifact: ref}, nil
}

func (s *Service) notifySource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, hasFile bool) (sqlc.Session, sqlc.Submission, error) {
	lookup := ToolSource
	if hasFile {
		lookup = s.artifactSource
	}
	conv, source, err := lookup(ctx, q, r)
	if err != nil {
		return conv, source, err
	}
	if !hasFile {
		if conv.ProjectID.Valid {
			if _, err = projectContext(ctx, q, conv); err == nil {
				err = checkLiveToolInput(ctx, q, conv, source)
			}
		} else {
			err = CheckToolWrite(ctx, q, conv, source)
		}
		if err != nil {
			return conv, source, err
		}
	}
	reason, err := notifySendDenial(ctx, q, conv, source)
	if err == nil && reason != "" {
		err = errors.New(reason)
	}
	return conv, source, err
}

// The last user in native placement order chooses the reply route. Keep
// question buttons on the first input when it shares that destination.
func ownsReply(ctx context.Context, q *sqlc.Queries, sub sqlc.Submission, event engine.Outcome) (bool, error) {
	ids := event.RunInputIDs
	if len(ids) == 0 {
		// Never guess the route of a native Answer without its input order.
		return event.AnswerID == 0, nil
	}
	var first, last sqlc.Submission
	for i, id := range ids {
		row := sub
		if id != sub.ID {
			var err error
			row, err = q.GetSubmission(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
		}
		if row.SessionID != sub.SessionID {
			return false, nil
		}
		if row.Source == db.SourceUser {
			if i == 0 {
				first = row
			}
			last = row
		}
	}
	if first.Origin == last.Origin {
		return first.ID == sub.ID, nil
	}
	return last.ID == sub.ID, nil
}

const maxLineageDepth = 16

// InBotTree reports whether sessionID belongs to botID or has an ancestor owned by botID.
func InBotTree(ctx context.Context, q *sqlc.Queries, botID string, sessionID int64) (bool, error) {
	seen := make(map[int64]bool, 4)
	id := sessionID
	for range maxLineageDepth {
		if seen[id] {
			return false, nil
		}
		seen[id] = true
		conv, err := q.GetSession(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if conv.BotID == botID {
			return true, nil
		}
		if !conv.ParentID.Valid {
			return false, nil
		}
		id = conv.ParentID.Int64
	}
	return false, nil
}

func rootSession(ctx context.Context, q *sqlc.Queries, conv sqlc.Session) (sqlc.Session, error) {
	seen := make(map[int64]bool, 4)
	cur := conv
	for range maxLineageDepth {
		if !cur.ParentID.Valid || seen[cur.ID] {
			return cur, nil
		}
		seen[cur.ID] = true
		parent, err := q.GetSession(ctx, cur.ParentID.Int64)
		if errors.Is(err, sql.ErrNoRows) {
			return cur, nil
		}
		if err != nil {
			return sqlc.Session{}, err
		}
		cur = parent
	}
	return cur, nil
}

type channelRouteTarget struct {
	botID          string
	peer           string
	channelContext string
	revoked        bool
	direct         bool
	questionID     string
}

// resolveChannelRoute resolves the external channel destination for a submission.
// Direct channel user inputs route back to their origin (using the root session's bot for
// cross-bot children). Delegated parent turns route only when they ask an open question and
// trace back through parent_request_id to an authorized, unrevoked channel user input.
func (s *Service) resolveChannelRoute(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, sub sqlc.Submission) (channelRouteTarget, error) {
	if sub.Source == db.SourceUser && isChannelOrigin(sub.Origin) {
		root, err := rootSession(ctx, q, conv)
		var identity ChannelContext
		if e := json.Unmarshal([]byte(sub.ChannelContext), &identity); e != nil {
			return channelRouteTarget{}, e
		}
		if err != nil {
			return channelRouteTarget{}, err
		}
		return channelRouteTarget{
			botID:          cmp.Or(identity.OwnerID, root.BotID),
			peer:           sub.Origin,
			channelContext: sub.ChannelContext,
			revoked:        sub.ChannelRevoked != 0,
			direct:         true,
		}, nil
	}
	if sub.Source != db.SourceParent || sub.SessionSenderID.Valid {
		return channelRouteTarget{}, nil
	}
	qRow, err := q.GetQuestionBySource(ctx, sub.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && qRow.Status != "open") {
		return channelRouteTarget{}, nil
	}
	if err != nil {
		return channelRouteTarget{}, err
	}
	seen := make(map[string]bool, 4)
	cur := sub
	for range maxLineageDepth {
		if cur.Source == db.SourceUser {
			break
		}
		if !cur.ParentRequestID.Valid || cur.SessionSenderID.Valid || seen[cur.ID] {
			return channelRouteTarget{}, nil
		}
		seen[cur.ID] = true
		parent, err := q.GetSubmission(ctx, cur.ParentRequestID.String)
		if errors.Is(err, sql.ErrNoRows) {
			return channelRouteTarget{}, nil
		}
		if err != nil {
			return channelRouteTarget{}, err
		}
		cur = parent
	}
	if cur.Source != db.SourceUser || !isChannelOrigin(cur.Origin) || cur.ChannelRevoked != 0 {
		return channelRouteTarget{}, nil
	}
	rootConv, err := q.GetSession(ctx, cur.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return channelRouteTarget{}, nil
	}
	if err != nil {
		return channelRouteTarget{}, err
	}
	rootConv, err = rootSession(ctx, q, rootConv)
	if err != nil {
		return channelRouteTarget{}, err
	}
	var rootChCtx ChannelContext
	if err := json.Unmarshal([]byte(cur.ChannelContext), &rootChCtx); err != nil {
		return channelRouteTarget{}, err
	}
	if err := s.checkChannelInput(ctx, q, rootConv.BotID, cur.Origin, rootChCtx); errors.Is(err, ErrChannelUnauthorized) {
		return channelRouteTarget{}, nil
	} else if err != nil {
		return channelRouteTarget{}, err
	}
	return channelRouteTarget{
		botID:          rootConv.BotID,
		peer:           cur.Origin,
		channelContext: cur.ChannelContext,
		questionID:     qRow.ID,
	}, nil
}

func (s *Service) writeOutboxOnSettle(ctx context.Context, q *sqlc.Queries, sub sqlc.Submission, conv sqlc.Session, event engine.Outcome, now int64) (string, error) {
	route, err := s.resolveChannelRoute(ctx, q, conv, sub)
	if err != nil || route.peer == "" {
		return "", err
	}
	if !route.direct {
		if event.Status != "done" || sub.ExitAction == "notify_user" {
			return "", nil
		}
		msg := notify.Message{
			ID:                 "question:" + route.questionID,
			EventID:            "question:" + route.questionID,
			BotID:              route.botID,
			SessionID:          conv.ID,
			SourceSubmissionID: sql.NullString{String: sub.ID, Valid: true},
			Kind:               "question",
			Peer:               route.peer,
			ChannelContext:     route.channelContext,
			Body:               event.Answer,
			Now:                time.UnixMilli(now),
		}
		if _, err := notify.EnqueueInTx(ctx, q, msg); err != nil {
			return "", err
		}
		return route.peer, nil
	}
	peer := route.peer
	msg := notify.Message{
		ID: sub.ID, EventID: "reply:" + route.botID + ":" + sub.ID, BotID: route.botID, SessionID: conv.ID,
		SourceSubmissionID: sql.NullString{String: sub.ID, Valid: true}, Kind: "reply", Peer: peer,
		ChannelContext: route.channelContext, Now: time.UnixMilli(now),
	}
	if event.Status == "done" {
		if sub.ExitAction == "notify_user" {
			return "", nil
		}
		if owns, err := ownsReply(ctx, q, sub, event); err != nil || !owns {
			return "", err
		}
		msg.Body = event.Answer
		if sub.ExitAction == "ask_user" {
			msg.Kind = "question"
		} else {
			reply, err := q.GetSubmissionReply(ctx, sub.ID)
			if err != nil {
				return "", err
			}
			if reply.HasQuestion {
				msg.Kind = "question"
			} else if reply.Answer.Valid {
				// An explicit empty answer is silent. NULL keeps the native answer.
				msg.Body = reply.Answer.String
				if strings.TrimSpace(msg.Body) == "" {
					return "", nil
				}
			}
		}
		if event.AnswerID > 0 {
			msg.EventID = fmt.Sprintf("reply:%s:%d:%d", route.botID, conv.ID, event.AnswerID)
		}
		if route.revoked {
			msg.Status = "failed"
		}
	} else {
		if event.Reason == "withdrawn" || event.Reason == "stopped" || event.Reason == "aborted" || route.revoked {
			return "", nil
		}
		msg.Reason = event.Reason
	}
	result, err := notify.EnqueueInTx(ctx, q, msg)
	if err != nil {
		return "", err
	}
	if event.Status == "done" {
		if _, err := q.SetRequiredChannelReply(ctx, sqlc.SetRequiredChannelReplyParams{SubmissionID: sub.ID, OutboxID: result.ID}); err != nil {
			return "", err
		}
	}
	if route.revoked {
		return "", nil
	}
	return peer, nil
}

var errLatestChannelUnauthorized = errors.New("the latest channel input is no longer authorized; specify a paired channel")

// notificationRoute selects the destination of notify_user. An explicit channel must be paired.
// With no channel, the Bot's latest direct channel input wins, whatever started this turn. Only a
// Bot with no channel input uses the primary notification target. The route keeps the sender, so
// a later revocation of that sender still cancels the pending delivery.
func (s *Service) notificationRoute(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, channel string) (string, ChannelContext, error) {
	var main int64
	if conv.ProjectID.Valid {
		project, err := projectContext(ctx, q, conv)
		if err != nil {
			return "", ChannelContext{}, err
		}
		main = project.MainSessionID
	} else {
		row, err := q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: conv.BotID, ChannelKey: MainKey})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", ChannelContext{}, err
		}
		main = row.ID
	}
	if channel == "" {
		latest, err := q.GetLatestChannelIngress(ctx, sqlc.GetLatestChannelIngressParams{BotID: conv.BotID, MainID: main})
		if err == nil {
			var input ChannelContext
			if err := json.Unmarshal([]byte(latest.ChannelContext), &input); err != nil {
				return "", ChannelContext{}, err
			}
			if latest.ChannelRevoked != 0 || (input.TargetID != 0 && input.TargetID != main) {
				return "", ChannelContext{}, errLatestChannelUnauthorized
			}
			owner := cmp.Or(input.OwnerID, conv.BotID)
			if err := input.CheckBinding(ctx, q, owner, latest.Peer); err != nil {
				return "", ChannelContext{}, err
			}
			if err := s.checkChannelInput(ctx, q, owner, latest.Peer, input); errors.Is(err, ErrChannelUnauthorized) {
				return "", ChannelContext{}, errLatestChannelUnauthorized
			} else if err != nil {
				return "", ChannelContext{}, err
			}
			return latest.Peer, ChannelContext{OwnerID: input.OwnerID, BindingVersion: input.BindingVersion, TargetID: main, AccountID: input.AccountID, SenderID: input.SenderID}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", ChannelContext{}, err
		}
	}
	targets, err := q.ScopedChannelAddresses(ctx, sqlc.ScopedChannelAddressesParams{BotID: conv.BotID, MainID: main, Destination: channel})
	if err != nil {
		return "", ChannelContext{}, err
	}
	switch len(targets) {
	case 0:
		if channel == "" {
			return "", ChannelContext{}, nil
		}
		return "", ChannelContext{}, errors.New("notification channel is not paired")
	case 1:
		target := targets[0]
		input := ChannelContext{AccountID: target.AccountID, TargetID: main, BindingVersion: target.Version}
		if target.Version != 0 {
			input.OwnerID = target.OwnerID
		}
		return target.Peer, input, nil
	default:
		return "", ChannelContext{}, errors.New("multiple targets are paired; specify the channel and target")
	}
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

// automationAttachment reads the last Artifact Version published by runID outside any SQLite write
// transaction. Any missing or unreadable artifact degrades to a plain-text notification so settlement
// never fails or loops.
func (s *Service) automationAttachment(ctx context.Context, runID string, event engine.Outcome) *notify.Attachment {
	if s.artifacts == nil || s.channelPolicy.ShapeAttachment == nil || event.Status != "done" {
		return nil
	}
	run, err := s.q.GetAutomationRun(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		slog.WarnContext(ctx, "read automation run for attachment", "run_id", runID, "error", err)
		return nil
	}
	if run.Outcome != "changed" || run.Duplicate != 0 {
		return nil
	}
	artifactID, v, err := s.artifacts.LatestFromRequest(runID)
	if errors.Is(err, artifact.ErrNotFound) {
		return nil
	}
	if err != nil {
		slog.WarnContext(ctx, "scan automation artifacts", "run_id", runID, "error", err)
		return nil
	}
	att, _, err := s.notifyArtifact(artifactID, v.Number, "automation:"+runID)
	if err != nil {
		slog.WarnContext(ctx, "read automation artifact for delivery", "run_id", runID, "artifact_id", artifactID, "version", v.Number, "error", err)
		return nil
	}
	return att
}

func queueAutomationOutbox(ctx context.Context, q *sqlc.Queries, runID string, convID int64, now int64, attachment *notify.Attachment, shapeAttachment notify.ShapeAttachment) error {
	run, err := q.GetAutomationRun(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // Other inputs also use settlement.
	}
	if err != nil {
		return err
	}
	failure := routineFailure(run)
	if failure {
		attachment = nil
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
	body := info.Name + ": " + outcome + "\n" + cmp.Or(strings.TrimSpace(info.Answer), run.Summary, run.Reason.String)
	// A failure alert is not a replaceable result summary. A different reason (or the
	// same reason after a success) must not supersede an alert still waiting to send.
	var topicKey string
	if !failure {
		topicKey = "automation:" + run.AutomationID
	}
	platform, _, _ := strings.Cut(info.Peer, ":")
	target, err := db.ChannelTarget(ctx, q, info.BotID, platform)
	if errors.Is(err, db.ErrChannelTarget) || target.IsProject != 0 {
		return q.SetAutomationRunNotificationNote(ctx, sqlc.SetAutomationRunNotificationNoteParams{ID: runID, NotificationNote: "not delivered: target outside bot scope"})
	}
	if err != nil {
		return err
	}
	chCtx, err := json.Marshal(ChannelContext{AccountID: info.AccountID, BindingVersion: target.Version, TargetID: target.TargetSessionID})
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
		Attachment:         attachment,
		ShapeAttachment:    shapeAttachment,
		Now:                time.UnixMilli(now),
		AllowSupersede:     !failure,
		Deferrable:         true,
	})
	return err
}
