package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Holder keeps a Task attended. Queued is true only for a pending input that
// has not been admitted. SessionID is zero for holders without a Session.
type Holder struct {
	Kind      string
	SessionID int64
	Queued    bool
}

// tasksOfInput derives attribution without extending Task tool permissions.
// Follow only durable causes, not Task links of the whole Session: a child can
// be asked to do unrelated work later in the same Session.
func tasksOfInput(ctx context.Context, q *sqlc.Queries, ids ...string) (map[string]struct{}, error) {
	found := make(map[string]struct{})
	seen := make(map[string]struct{})
	pending := append([]string(nil), ids...)
	for len(pending) > 0 {
		last := len(pending) - 1
		id := pending[last]
		pending = pending[:last]
		if _, ok := seen[id]; id == "" || ok {
			continue
		}
		seen[id] = struct{}{}
		sub, err := q.GetSubmission(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		attributed, err := q.ListTasksOfInput(ctx, id)
		if err != nil {
			return nil, err
		}
		if sub.Kind == "task_wake" {
			if err := collectWakeTasks(ctx, q, sub, attributed, found); err != nil {
				return nil, err
			}
			continue
		}
		for _, taskID := range attributed {
			found[taskID] = struct{}{}
		}
		if sub.ParentRequestID.Valid {
			pending = append(pending, sub.ParentRequestID.String)
		}
		switch sub.Kind {
		case "session_result":
			turn, err := resultSourceTurn(ctx, q, sub)
			if err != nil {
				return nil, err
			}
			if turn != "" {
				pending = append(pending, turn)
			}
		case "wake":
			prefix, event, _ := strings.Cut(id, ":")
			causeID, _, _ := strings.Cut(event, ":")
			switch prefix {
			case "background":
				p, err := q.GetBackgroundCommand(ctx, causeID)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return nil, err
				}
				pending = append(pending, p.SourceRequestID)
			case "monitor":
				m, err := q.GetMonitor(ctx, causeID)
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				if err != nil {
					return nil, err
				}
				pending = append(pending, m.SourceSubmissionID, m.RootRequestID)
			}
		}
	}
	return found, nil
}

// An old Main's unadmitted unattended item cannot hold up the current assignee.
// A durable association cannot restore that item; another reason can still hold it.
func collectWakeTasks(ctx context.Context, q *sqlc.Queries, sub sqlc.Submission, attributed []string, found map[string]struct{}) error {
	var wake WakePayload
	if err := json.Unmarshal([]byte(sub.Content), &wake); err != nil {
		return fmt.Errorf("decode Task wake %s: %w", sub.ID, err)
	}
	var main sqlc.Session
	var stale map[string]bool
	for _, item := range wake.Items {
		task, err := Lookup(ctx, q, item.TaskKey)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if item.Reason == WakeUnattended && sub.Status == "pending" && !sub.AdmittedAt.Valid {
			if main.ID == 0 {
				main, err = q.GetSession(ctx, sub.SessionID)
				if err != nil {
					return err
				}
			}
			if main.BotID != task.AssigneeBotID {
				if stale == nil {
					stale = make(map[string]bool)
				}
				stale[task.ID] = true
				continue
			}
		}
		found[task.ID] = struct{}{}
	}
	for _, id := range attributed {
		if !stale[id] {
			found[id] = struct{}{}
		}
	}
	return nil
}

// Only Dex's child result producer can point at an input using the result
// envelope. Verify the actual Session relationship in case the turn is stale
// or the stored result points at a different Session.
func resultSourceTurn(ctx context.Context, q *sqlc.Queries, sub sqlc.Submission) (string, error) {
	if sub.Producer != "sub_session" {
		return "", nil
	}
	prefix, turn, _ := strings.Cut(sub.ID, ":")
	switch prefix {
	case "result":
	case "report", "err":
		var envelope struct {
			Result struct {
				Turn string `json:"turn"`
			} `json:"session-result"`
		}
		if err := json.Unmarshal([]byte(sub.Content), &envelope); err != nil {
			return "", fmt.Errorf("decode Session result %s: %w", sub.ID, err)
		}
		turn = envelope.Result.Turn
	default:
		return "", nil
	}
	if turn == "" {
		return "", nil
	}
	direct, err := q.IsDirectChildTaskTurn(ctx, sqlc.IsDirectChildTaskTurnParams{TurnID: turn, ParentID: sub.SessionID})
	if !direct || err != nil {
		return "", err
	}
	return turn, nil
}

// Holders computes the live holders of the requested Tasks in the given read
// snapshot. No Task input or Session links are written by attribution.
func Holders(ctx context.Context, q *sqlc.Queries, tasks []sqlc.Task) (map[string][]Holder, error) {
	return holdersExcept(ctx, q, tasks, "")
}

func holdersExcept(ctx context.Context, q *sqlc.Queries, tasks []sqlc.Task, excludedInput string) (map[string][]Holder, error) {
	out := make(map[string][]Holder, len(tasks))
	if len(tasks) == 0 {
		return out, nil
	}
	for _, task := range tasks {
		out[task.ID] = nil
		blockers, err := ComputeBlockers(ctx, q, task)
		if err != nil {
			return nil, err
		}
		for _, blocker := range blockers {
			out[task.ID] = append(out[task.ID], Holder{Kind: blocker.Kind})
		}
		runs, err := q.CountTaskHolderExternalRuns(ctx, task.ID)
		if err != nil {
			return nil, err
		}
		for range runs {
			out[task.ID] = append(out[task.ID], Holder{Kind: "external"})
		}
	}
	add := func(holder Holder, sources ...string) error {
		ids, err := tasksOfInput(ctx, q, sources...)
		if err != nil {
			return err
		}
		for id := range ids {
			if prior, ok := out[id]; ok {
				out[id] = append(prior, holder)
			}
		}
		return nil
	}
	inputs, err := q.ListTaskHolderInputs(ctx)
	if err != nil {
		return nil, err
	}
	for _, sub := range inputs {
		if sub.ID == excludedInput {
			continue
		}
		kind := sub.Kind
		if sub.ParentRequestID.Valid {
			kind = "child_turn"
		}
		if err := add(Holder{Kind: kind, SessionID: sub.SessionID, Queued: !sub.AdmittedAt.Valid}, sub.ID); err != nil {
			return nil, err
		}
	}
	processes, err := q.ListTaskHolderProcesses(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range processes {
		if err := add(Holder{Kind: "process", SessionID: p.SessionID}, p.SourceRequestID); err != nil {
			return nil, err
		}
	}
	monitors, err := q.ListTaskHolderMonitors(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range monitors {
		if err := add(Holder{Kind: "monitor", SessionID: m.SessionID}, m.SourceSubmissionID, m.RootRequestID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type unattendedMarker struct {
	Unattended    bool   `json:"unattended"`
	InputID       string `json:"inputId"`
	SessionID     int64  `json:"sessionId"`
	SubmissionRow int64  `json:"submissionRow"`
	ProcessRow    int64  `json:"processRow"`
	MonitorRow    int64  `json:"monitorRow"`
}

func taskRearmed(ctx context.Context, q *sqlc.Queries, taskID string, ownerOrigin func(string) bool) (bool, error) {
	marker, err := q.GetUnattendedTaskMarker(ctx, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if changed, err := q.HasTaskLedgerRearm(ctx, sqlc.HasTaskLedgerRearmParams{TaskID: taskID, MarkerSeq: marker.Seq}); err != nil || changed {
		return changed, err
	}
	var meta unattendedMarker
	if err := json.Unmarshal([]byte(marker.MetaJson), &meta); err != nil {
		return false, err
	}
	work, err := q.ListTaskWorkAfterMarker(ctx, sqlc.ListTaskWorkAfterMarkerParams{
		SubmissionRow: meta.SubmissionRow, ProcessRow: meta.ProcessRow, MonitorRow: meta.MonitorRow,
	})
	if err != nil {
		return false, err
	}
	for _, row := range work {
		if row.IsMessage != 0 && row.Delegated == 0 && !ownerOrigin(row.Origin) {
			continue
		}
		ids, err := tasksOfInput(ctx, q, row.SourceID, row.RootID)
		if _, ok := ids[taskID]; ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// NudgeUnattended records and queues a handoff only when settlement leaves an
// in-progress Task without a holder. Call after writing any resulting input
// that can take over as a holder. The first source is recorded on the Timeline.
func (l *Ledger) NudgeUnattended(ctx context.Context, now int64, ownerOrigin func(string) bool, sessionID int64, sourceIDs ...string) error {
	q := l.q
	ids, err := tasksOfInput(ctx, q, sourceIDs...)
	if err != nil {
		return err
	}
	var tasks []sqlc.Task
	for id := range ids {
		task, err := q.GetTask(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if task.Status == StatusInProgress && task.AssigneeBotID != "" {
			tasks = append(tasks, task)
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	holders, err := Holders(ctx, q, tasks)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if len(holders[task.ID]) != 0 {
			continue
		}
		rearmed, err := taskRearmed(ctx, q, task.ID, ownerOrigin)
		if err != nil {
			return err
		}
		if !rearmed {
			continue
		}
		// An insertion watermark keeps old work from re-arming the Task.
		rows, err := q.TaskWorkWatermarks(ctx)
		if err != nil {
			return err
		}
		meta, err := json.Marshal(unattendedMarker{Unattended: true, InputID: sourceIDs[0], SessionID: sessionID,
			SubmissionRow: rows.SubmissionRow, ProcessRow: rows.ProcessRow, MonitorRow: rows.MonitorRow})
		if err != nil {
			return err
		}
		if _, err := l.record(ctx, System, task, sqlc.InsertTaskEntryParams{
			Kind: KindNote, Tag: TagHandoff, MetaJson: string(meta), CreatedAt: now,
			Content: "No active or queued work remains. Asked the Assignee to pick up this Task.",
		}); err != nil {
			return err
		}
		if _, err := l.queueWake(ctx, task.AssigneeBotID, task, WakeUnattended, now); err != nil {
			return err
		}
	}
	return nil
}
