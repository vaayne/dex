package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"strings"
	"uuid"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner/outbound"
)

// Ledger applies Task changes inside an existing write transaction. The caller
// must hold the writer before it reads a Task and abort the transaction on error.
// Call Service.Notify only after the transaction commits.
type Ledger struct {
	sessionsChanged, workdirChanged bool
	Artifacts                       *artifact.Service
	q                               *sqlc.Queries
	lastEntryID                     int64
	wakeSessions                    []int64
}

func NewLedger(q *sqlc.Queries) *Ledger { return &Ledger{q: q} }

func (l *Ledger) append(ctx context.Context, actor Actor, task sqlc.Task, status, title string, entry sqlc.InsertTaskEntryParams) (sqlc.Task, sqlc.TaskEntry, error) {
	updated, err := l.q.AdvanceTask(ctx, sqlc.AdvanceTaskParams{
		ID: task.ID, Revision: task.Revision, At: entry.CreatedAt, Status: status, Title: title,
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrConflict
	}
	if err != nil {
		return sqlc.Task{}, sqlc.TaskEntry{}, err
	}
	entry.TaskID = task.ID
	entry.Seq = task.NextEntrySeq
	entry.ActorKind = actor.kind
	entry.ActorBotID = actor.botID
	switch actor.kind {
	case ActorBot, ActorSystem:
		entry.Trust = TrustAgent
	case ActorExternal:
		entry.Trust = TrustExternal
	default:
		entry.Trust = TrustOwner
	}
	if entry.MetaJson == "" {
		entry.MetaJson = "{}"
	}
	row, err := l.q.InsertTaskEntry(ctx, entry)
	if err != nil {
		return sqlc.Task{}, sqlc.TaskEntry{}, err
	}
	l.lastEntryID = row.ID
	return updated, row, nil
}

func (l *Ledger) record(ctx context.Context, actor Actor, task sqlc.Task, entry sqlc.InsertTaskEntryParams) (sqlc.TaskEntry, error) {
	_, row, err := l.append(ctx, actor, task, task.Status, task.Title, entry)
	return row, err
}

type CreateTaskParams struct {
	Workdir            *Workdir
	Prepared           *WorkdirChange
	Selection          db.ProjectChoice
	AssigneeBotID      string
	Title              string
	AcceptanceCriteria string
	Note               string
	Status             string
}

func (l *Ledger) CreateTask(ctx context.Context, actor Actor, source string, p CreateTaskParams, now int64) (sqlc.Task, error) {
	if !actor.canWriteTask(source) || actor.kind != ActorOwner && !p.Selection.Matches(actor.projectID) {
		return sqlc.Task{}, ErrForbidden
	}
	return l.createTask(ctx, actor, p, now)
}

func (l *Ledger) createTask(ctx context.Context, actor Actor, p CreateTaskParams, now int64) (sqlc.Task, error) {
	var err error
	if p.Title, err = Title(p.Title); err != nil {
		return sqlc.Task{}, err
	}
	if p.Note != "" {
		if p.Note, err = Content(p.Note); err != nil {
			return sqlc.Task{}, err
		}
	}
	switch p.Status {
	case "":
		p.Status = StatusReady
	case StatusReady, StatusInProgress:
	default:
		return sqlc.Task{}, ErrInvalid
	}
	if actor.kind == ActorOwner {
		actor.projectID, err = p.Selection.OwnerProject(ctx, l.q)
		if errors.Is(err, sql.ErrNoRows) {
			return sqlc.Task{}, ErrInvalid
		} else if err != nil {
			return sqlc.Task{}, err
		}
	}
	var binding sqlc.SessionStorage
	if actor.botID == "coordinator" && actor.projectID.Valid {
		binding, err = l.q.SessionStorage(ctx, actor.sessionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return sqlc.Task{}, err
		}
		if binding.StorageKey != "" && p.AssigneeBotID == binding.StorageKey {
			p.AssigneeBotID = actor.botID
		}
	}
	task, err := l.createProjection(ctx, sqlc.CreateTaskParams{
		ID: uuid.NewV7().String(), BotID: p.AssigneeBotID, Title: p.Title, At: now, Status: p.Status,
		ProjectID: actor.projectID, CreatorKind: actor.kind, CreatorID: actor.botID,
	})
	if err != nil {
		return sqlc.Task{}, err
	}
	if binding.StorageKey != "" && task.AssigneeBotID == "coordinator" {
		if err := l.q.BindCreatedTask(ctx, sqlc.BindCreatedTaskParams{TaskID: task.ID, StorageKey: binding.StorageKey, ProjectID: binding.ProjectID}); err != nil {
			return sqlc.Task{}, err
		}
	}
	entry := sqlc.InsertTaskEntryParams{Kind: KindStatus, MetaJson: statusMeta(task.Status), CreatedAt: now}
	if p.Note != "" {
		entry.Kind, entry.Content, entry.MetaJson = KindBrief, p.Note, ""
	}
	updated, _, err := l.append(ctx, actor, task, task.Status, task.Title, entry)
	if err != nil {
		return updated, err
	}
	criteria := p.AcceptanceCriteria
	if criteria != "" {
		criteria, err = Content(criteria)
		if err != nil {
			return updated, err
		}
	}
	updated, err = l.q.SetTaskBrief(ctx, sqlc.SetTaskBriefParams{
		ID: task.ID, AcceptanceCriteria: criteria, At: now,
	})
	if err != nil {
		return updated, err
	}
	if p.Prepared != nil {
		if err := p.Prepared.checkRunner(ctx, l.q); err != nil {
			return updated, err
		}
		updated, err = l.q.PinTaskWorkdir(ctx, sqlc.PinTaskWorkdirParams{ID: updated.ID, RunnerID: p.Prepared.RunnerID, Cwd: p.Prepared.Path})
		if err != nil {
			return updated, err
		}
	}
	// The creation receipt is written only after this call returns.
	if actor.sourceID != "" {
		return l.startDeliveryFrom(ctx, updated, actor.sourceID, now)
	}
	return l.startDelivery(ctx, updated, now)
}

func (l *Ledger) createProjection(ctx context.Context, p sqlc.CreateTaskParams) (sqlc.Task, error) {
	// Check the Assignee before allocating a Task number.
	if _, err := l.q.GetActiveTaskAssignee(ctx, p.BotID); err != nil {
		return sqlc.Task{}, err
	}
	if !p.ProjectID.Valid {
		if _, err := l.requireOwnerMain(ctx, sqlc.Task{AssigneeBotID: p.BotID}, p.At); err != nil {
			return sqlc.Task{}, err
		}
		p.OwnerBotID = sql.NullString{String: p.BotID, Valid: true}
	}
	n, err := l.q.AllocateTaskNumber(ctx)
	if err != nil {
		return sqlc.Task{}, err
	}
	p.Number = n
	return l.q.CreateTask(ctx, p)
}

// statusMeta takes only canonical status constants.
func statusMeta(status string) string { return `{"status":"` + status + `"}` }

// MaxAttachmentBytes lets Task attachments travel to any supported Runner.
const MaxAttachmentBytes = outbound.MaxFileBytes

func CheckAttachmentSize(file engine.Attachment) error {
	if file.Size > MaxAttachmentBytes {
		return fmt.Errorf("%w: %q exceeds the Task attachment limit of 16 MiB. Upload a smaller file", ErrInvalid, file.Name)
	}
	return nil
}

// EntryAttachments records the upload namespace at the time the entry is written.
type EntryAttachments struct {
	AttachmentBotID string              `json:"attachmentBotId,omitempty"`
	Attachments     []engine.Attachment `json:"attachments,omitempty"`
}

func ReadEntryAttachments(meta string) (EntryAttachments, error) {
	var files EntryAttachments
	err := json.Unmarshal([]byte(meta), &files)
	return files, err
}

type PostEntryParams struct {
	Review        *Review
	ReviewEntryID int64
	Items         []FeedbackItem
	EntryAttachments
	Kind              string
	Content           string
	AnswersQuestionID *string
}

const maxAgentSteerRunes = 4000

func renderSteerEntry(actor Actor, task sqlc.Task, entry sqlc.TaskEntry, content string) string {
	if actor.kind == ActorOwner {
		return fmt.Sprintf("Owner wrote on Task %s (seq %d):\n%s", FormatKey(task.Number), entry.Seq, content)
	}
	label := actor.kind
	if actor.botID != "" {
		label += ":" + actor.botID
	}
	runes := []rune(content)
	if len(runes) > maxAgentSteerRunes {
		content = string(runes[:maxAgentSteerRunes])
	}
	return fmt.Sprintf(`<task-entry seq="%d" actor="%s" trust="agent">%s</task-entry>`,
		entry.Seq, html.EscapeString(label), html.EscapeString(content))
}

func (l *Ledger) PostEntry(ctx context.Context, actor Actor, source string, task sqlc.Task, p PostEntryParams, now int64) (sqlc.TaskEntry, error) {
	role, err := CanAct(ctx, l.q, actor, source, task)
	if err != nil {
		return sqlc.TaskEntry{}, err
	}
	if !actor.canWriteTask(source) {
		return sqlc.TaskEntry{}, ErrForbidden
	}
	switch p.Kind {
	case "":
		p.Kind = KindNote
	case KindNote, KindDecision, KindArtifact:
	default:
		return sqlc.TaskEntry{}, ErrInvalid
	}
	content := strings.TrimSpace(p.Content)
	var meta string
	if p.Review != nil {
		if role != RoleDelivery {
			return sqlc.TaskEntry{}, ErrForbidden
		}
		if p.AnswersQuestionID != nil {
			return sqlc.TaskEntry{}, ErrInvalid
		}
		p.Kind = KindDecision
		meta, err = l.reviewMeta(ctx, task, p.Review, true)
		if err != nil {
			return sqlc.TaskEntry{}, err
		}
	}
	if p.ReviewEntryID != 0 || p.Items != nil {
		if actor.kind != ActorOwner || role != RoleManager {
			return sqlc.TaskEntry{}, ErrForbidden
		}
		if p.AnswersQuestionID != nil || len(p.Attachments) > 0 || content != "" || p.Kind != KindNote {
			return sqlc.TaskEntry{}, ErrInvalid
		}
		content, meta, err = l.feedback(ctx, task, p)
		if err != nil {
			return sqlc.TaskEntry{}, err
		}
	}
	if len(p.Attachments) > 0 {
		if actor.kind != ActorOwner {
			return sqlc.TaskEntry{}, ErrForbidden
		}
		if task.AssigneeBotID != p.AttachmentBotID {
			return sqlc.TaskEntry{}, ErrRevision
		}
		for _, file := range p.Attachments {
			if err := CheckAttachmentSize(file); err != nil {
				return sqlc.TaskEntry{}, err
			}
		}
		data, err := json.Marshal(p.EntryAttachments)
		if err != nil {
			return sqlc.TaskEntry{}, err
		}
		meta = string(data)
	}
	if len(p.Attachments) == 0 || content != "" {
		if _, err := Content(content); err != nil {
			return sqlc.TaskEntry{}, err
		}
	}
	if p.AnswersQuestionID != nil {
		if role != RoleManager {
			return sqlc.TaskEntry{}, ErrForbidden
		}
		if !task.ResponsibleSessionID.Valid || (task.Status != StatusInProgress && task.Status != StatusInReview) {
			return sqlc.TaskEntry{}, fmt.Errorf("%w: the Task has no active delivery", ErrInvalid)
		}
		n, err := l.q.ConsumeTaskQuestion(ctx, sqlc.ConsumeTaskQuestionParams{
			ID: *p.AnswersQuestionID, TaskID: task.ID, Generation: task.Generation, Now: sql.NullInt64{Int64: now, Valid: true},
		})
		if err != nil {
			return sqlc.TaskEntry{}, err
		}
		if n == 0 {
			return sqlc.TaskEntry{}, fmt.Errorf("%w: choose an open, non-action question from the current Task delivery", ErrInvalid)
		}
	}
	updated, entry, err := l.append(ctx, actor, task, task.Status, task.Title, sqlc.InsertTaskEntryParams{Kind: p.Kind, Content: content, MetaJson: meta, CreatedAt: now})
	if err != nil {
		return sqlc.TaskEntry{}, err
	}
	if role == RoleDelivery {
		_, err = TouchProgress(ctx, l.q, updated, now)
		return entry, err
	}
	if role != RoleManager {
		return entry, nil
	}
	// Manager Timeline entries steer an active delivery Session.
	if updated.Status == StatusInReview && updated.ResponsibleSessionID.Valid {
		updated, err = l.q.ClearTaskAcceptance(ctx, sqlc.ClearTaskAcceptanceParams{ID: updated.ID, Generation: updated.Generation})
		if err != nil {
			return sqlc.TaskEntry{}, err
		}
		updated, _, err = l.changeStatusEntry(ctx, actor, updated, StatusInProgress, now)
		if err != nil {
			return sqlc.TaskEntry{}, err
		}
	}
	if updated.Status == StatusInProgress && updated.ResponsibleSessionID.Valid {
		if _, err := l.queueDecision(ctx, updated.AssigneeBotID, updated, WakeItem{
			Reason:  WakeTimelineEntry,
			CauseID: fmt.Sprintf("entry:%d", entry.ID),
			Output:  renderSteerEntry(actor, updated, entry, content),
		}, "steer", now); err != nil {
			return sqlc.TaskEntry{}, err
		}
	}
	return entry, nil
}

func (l *Ledger) changeStatusEntry(ctx context.Context, actor Actor, task sqlc.Task, status string, now int64) (sqlc.Task, sqlc.TaskEntry, error) {
	return l.append(ctx, actor, task, status, task.Title,
		sqlc.InsertTaskEntryParams{Kind: KindStatus, MetaJson: statusMeta(status), CreatedAt: now})
}

func (l *Ledger) changeStatus(ctx context.Context, actor Actor, task sqlc.Task, status string, now int64) (sqlc.Task, error) {
	updated, _, err := l.changeStatusEntry(ctx, actor, task, status, now)
	return updated, err
}

// Rename changes the title without changing the Task status.
func (l *Ledger) Rename(ctx context.Context, actor Actor, source string, task sqlc.Task, title string, now int64) (sqlc.Task, error) {
	role, err := CanAct(ctx, l.q, actor, source, task)
	if err != nil {
		return sqlc.Task{}, err
	}
	if !actor.canWriteTask(source) {
		return sqlc.Task{}, ErrForbidden
	}
	updated, _, err := l.append(ctx, actor, task, task.Status, title,
		sqlc.InsertTaskEntryParams{Kind: KindStatus, MetaJson: statusMeta(task.Status), Content: title, CreatedAt: now})
	if err != nil {
		return sqlc.Task{}, err
	}
	if role == RoleDelivery {
		return TouchProgress(ctx, l.q, updated, now)
	}
	return updated, nil
}

func (l *Ledger) recordExternal(ctx context.Context, task sqlc.Task, content, eventID string, now int64) (sqlc.Task, error) {
	entry := sqlc.InsertTaskEntryParams{
		Kind: KindExternal, Content: content, CreatedAt: now, EventID: sql.NullString{String: eventID, Valid: true},
	}
	updated, _, err := l.append(ctx, Source, task, task.Status, task.Title, entry)
	return updated, err
}

// LinkSession links an authorized Session to a Task as history. The link
// grants no scope; the responsible Session alone defines the delivery. A new
// link is a Timeline fact; a replay changes nothing.
func (l *Ledger) LinkSession(ctx context.Context, actor Actor, task sqlc.Task, sessionID int64, now int64) error {
	n, err := l.q.LinkTaskSession(ctx, sqlc.LinkTaskSessionParams{TaskID: task.ID, SessionID: sessionID, LinkedAt: now})
	if err != nil || n == 0 {
		return err
	}
	meta, err := json.Marshal(struct {
		SessionID int64 `json:"conversationID"`
	}{sessionID})
	if err != nil {
		return err
	}
	_, err = l.record(ctx, actor, task, sqlc.InsertTaskEntryParams{Kind: KindExecution, MetaJson: string(meta), CreatedAt: now})
	return err
}
