package task_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestUserTaskBoardAccessMatrix(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()

	// Given a user-authorized Task with a reviewer, a linked Session and an external run.
	task := createBoardTestTask(t, svc, "Review the patch", "in_progress", "reviewer")
	boardExec(t, conn, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (?, 4, 1)`, task.ID)
	task = storedTask(t, q, task.ID)
	unrelated := createBoardTestTask(t, svc, "Unrelated task", "ready", "")
	boardExec(t, conn, `UPDATE tasks SET creator_kind = 'source' WHERE id = ?`, unrelated.ID)
	unrelated = storedTask(t, q, unrelated.ID)
	actorAt := func(id int64) tasksvc.Actor {
		t.Helper()
		conv, err := q.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return botForInput(ctx, t, q, conv, sqlc.Submission{})
	}

	delivery := scopedActor(t.Context(), t, q, task.ResponsibleSessionID.Int64)

	// Check CanRead, CanManage, CanDeliver, CanWrite across actors and origins.
	origins := []struct {
		name string
		item string
	}{
		{"user", db.SourceUser},
		{"task-wake", db.SourceTask},
		{"session-result", db.SourceChild},
		{"wake", db.SourceWake},
		{"other", ""},
	}
	for _, row := range []struct {
		name    string
		actor   tasksvc.Actor
		read    bool
		manage  bool
		deliver []string
	}{
		{"owner", tasksvc.Owner, true, true, nil},
		{"responsible-session", delivery, true, true, []string{"user", "task-wake", "session-result"}},
		{"assignee-main-no-source", actorAt(1), true, false, nil},
		{"former-bot-reviewer", tasksvc.Bot("reviewer"), false, false, nil},
		{"unrelated-main", actorAt(2), false, false, nil},
		{"linked-main", actorAt(7), false, false, nil},
		{"assignee-session-no-source", actorAt(6), true, false, nil},
		{"linked-bot-session", actorAt(8), false, false, nil},
		{"unlinked-assignee-child", actorAt(3), false, false, nil},
		{"historical-link", actorAt(4), false, false, nil},
		{"unlinked-session-same-bot", actorAt(5), false, false, nil},
		{"unrelated-bot-linked-session-id", botForInput(ctx, t, q, sqlc.Session{BotID: "other", ID: 4, ParentID: sql.NullInt64{Int64: 1, Valid: true}}, sqlc.Submission{}), false, false, nil},
		{"source", tasksvc.Source, false, false, nil},
		{"system", tasksvc.System, false, false, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			if read, err := tasksvc.CanRead(ctx, q, row.actor, task); err != nil || read != row.read {
				t.Errorf("CanRead = %v, %v; want %v, nil", read, err, row.read)
			}
			for _, source := range origins {
				wantManage := row.manage && source.item == db.SourceUser
				if got := tasksvc.CanManage(row.actor, source.item, task); got != wantManage {
					t.Errorf("CanManage(%s) = %v; want %v", source.name, got, wantManage)
				}
				wantDeliver := slices.Contains(row.deliver, source.name)
				if got, err := tasksvc.CanDeliver(ctx, q, row.actor, source.item, task); err != nil || got != wantDeliver {
					t.Errorf("CanDeliver(%s) = %v, %v; want %v, nil", source.name, got, err, wantDeliver)
				}
				wantWrite := wantManage || wantDeliver
				if got, err := tasksvc.CanWrite(ctx, q, row.actor, source.item, task); err != nil || got != wantWrite {
					t.Errorf("CanWrite(%s) = %v, %v; want %v, nil", source.name, got, err, wantWrite)
				}
			}
		})
	}

	// Delivery session isolation: CanWrite on an unrelated Task of the same Bot is denied even on a user turn.
	if allow, err := tasksvc.CanWrite(ctx, q, delivery, db.SourceUser, unrelated); err != nil || allow {
		t.Errorf("delivery CanWrite on unrelated Task = %v, %v; want false, nil", allow, err)
	}
	for name, actor := range map[string]tasksvc.Actor{
		"linked-session": actorAt(4),
	} {
		if read, err := tasksvc.CanRead(ctx, q, actor, unrelated); err != nil || read {
			t.Errorf("%s read other Task = %v, %v; want false, nil", name, read, err)
		}
		if allow, err := tasksvc.CanWrite(ctx, q, actor, db.SourceUser, unrelated); err != nil || allow {
			t.Errorf("%s post to other Task = %v, %v; want false, nil", name, allow, err)
		}
	}
}

func TestUserTaskBoardLinksOnlyDirectChildrenAcrossBots(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Session links", "in_progress", "")
	boardExec(t, conn, `UPDATE sessions SET parent_id = ? WHERE id IN (3, 4)`, task.ResponsibleSessionID.Int64)
	assignee := scopedActor(t.Context(), t, q, task.ResponsibleSessionID.Int64)

	for _, step := range []struct {
		name  string
		actor tasksvc.Actor
		child int64
		want  error
	}{
		{"link direct child from another Bot", assignee, 4, nil},
		{"link standalone Session", assignee, 6, tasksvc.ErrForbidden},
		{"link child of another parent", assignee, 5, tasksvc.ErrForbidden},
		{"Owner links child of another parent", tasksvc.Owner, 5, nil},
		{"link direct child of the same Bot", assignee, 3, nil},
		{"replay a link", assignee, 4, nil},
	} {
		err := commitLedger(t.Context(), t, conn, svc, func(q *sqlc.Queries, ledger *tasksvc.Ledger) error {
			current, err := q.GetTask(ctx, task.ID)
			if err != nil {
				return err
			}
			if err := tasksvc.AuthorizeSessionLink(ctx, q, step.actor, db.SourceUser, current, step.child); err != nil {
				return err
			}
			return ledger.LinkSession(ctx, step.actor, current, step.child, time.Now().UnixMilli())
		})
		if !errors.Is(err, step.want) {
			t.Fatalf("%s: got %v, want %v", step.name, err, step.want)
		}
	}
	links, err := q.ListTaskSessions(ctx, task.ID)
	if err != nil || len(links) != 4 || links[0].SessionID != task.ResponsibleSessionID.Int64 {
		t.Fatalf("links = %+v, %v; want delivery session plus three child links", links, err)
	}
	// Each new link is a Timeline fact. A replay adds nothing.
	var decisions int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM task_entries WHERE task_id = ? AND kind = 'execution'`, task.ID).Scan(&decisions); err != nil || decisions != 3 {
		t.Fatalf("execution entries = %d, %v; want three new links", decisions, err)
	}
}

func TestUserTaskBoardLedgerCommitsBeforeNotification(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()

	// Reserve a separate SQLite connection so the hook can only see committed rows.
	reader, err := conn.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	var published []int64
	svc.SetOnEntry(func(id int64) {
		published = append(published, id)
		readCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var seq, nextSeq int64
		err := reader.QueryRowContext(readCtx, `SELECT e.seq, t.next_entry_seq
			FROM task_entries e JOIN tasks t ON t.id = e.task_id WHERE e.id = ?`, id).Scan(&seq, &nextSeq)
		if err != nil || nextSeq != seq+1 {
			t.Errorf("hook for entry %d sees seq=%d, next seq=%d, err=%v; want committed entry and projection", id, seq, nextSeq, err)
		}
	})

	first := createBoardTestTask(t, svc, "First Task", "ready", "")
	second := createBoardTestTask(t, svc, "Second Task", "ready", "")
	firstEntry, secondEntry := taskEntry(t, q, first.ID, 1), taskEntry(t, q, second.ID, 1)
	if first.Number != 1 || second.Number != 2 || firstEntry.ID >= secondEntry.ID {
		t.Fatalf("Task numbers = %d, %d; initial entry IDs = %d, %d; want increasing global numbers and IDs", first.Number, second.Number, firstEntry.ID, secondEntry.ID)
	}
	if first.NextEntrySeq != 2 || second.NextEntrySeq != 2 || firstEntry.Kind != "brief" ||
		firstEntry.Content != "Task brief" || firstEntry.MetaJson != "{}" || firstEntry.ActorKind != "owner" || firstEntry.Trust != "owner" {
		t.Fatalf("initial ledger: Tasks %+v, %+v; entries %+v, %+v", first, second, firstEntry, secondEntry)
	}

	note, err := svc.PostEntry(ctx, tasksvc.Owner, db.SourceUser, first.ID, tasksvc.PostEntryParams{
		Kind: "decision", Content: "Use the existing interface",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if note.Seq != 2 || note.ID <= secondEntry.ID || note.Kind != "decision" || note.Content != "Use the existing interface" ||
		note.ActorKind != "owner" || note.Trust != "owner" || taskEntry(t, q, first.ID, 2) != note {
		t.Fatalf("posted note: %+v", note)
	}
	afterNote := storedTask(t, q, first.ID)
	if afterNote.Revision != first.Revision+1 || afterNote.NextEntrySeq != 3 || afterNote.Status != first.Status || afterNote.UpdatedAt < first.UpdatedAt {
		t.Fatalf("note projection: before %+v; after %+v", first, afterNote)
	}

	if _, err := svc.UpdateTask(ctx, first.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress), Revision: &first.Revision}); !errors.Is(err, tasksvc.ErrRevision) {
		t.Fatalf("stale If-Match: got %v; want ErrRevision", err)
	}
	for _, kind := range []string{"brief", "handoff", "update", "status", "assign", "review", "execution", "external", "tombstone"} {
		if _, err := svc.PostEntry(ctx, tasksvc.Owner, db.SourceUser, first.ID, tasksvc.PostEntryParams{Kind: kind, Content: "Unsupported entry"}, nil); !errors.Is(err, tasksvc.ErrInvalid) {
			t.Errorf("post %s: got %v, want ErrInvalid", kind, err)
		}
	}
	assertBoardUnchanged(t, q, afterNote)

	// A deferred foreign key permits the ledger INSERT and fails the actual commit.
	boardExec(t, conn, `CREATE TABLE board_test_commit_failure (
		task_id TEXT NOT NULL REFERENCES tasks(id) DEFERRABLE INITIALLY DEFERRED
	) STRICT`)
	boardExec(t, conn, `CREATE TRIGGER board_test_fail_commit AFTER INSERT ON task_entries
		WHEN NEW.kind = 'status' BEGIN INSERT INTO board_test_commit_failure VALUES ('missing-task'); END`)
	update := tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress), Revision: &afterNote.Revision}
	_, err = svc.UpdateTask(ctx, first.ID, update)
	if sqliteErr, ok := errors.AsType[*sqlite.Error](err); !ok || sqliteErr.Code() != sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
		t.Fatalf("status change error = %v; want deferred foreign key violation", err)
	}
	if want := []int64{firstEntry.ID, secondEntry.ID, note.ID}; !slices.Equal(published, want) {
		t.Errorf("notifications after rejected writes = %v; want %v", published, want)
	}
	assertBoardUnchanged(t, q, afterNote)
	boardExec(t, conn, `DROP TRIGGER board_test_fail_commit`)

	updated, err := svc.UpdateTask(ctx, first.ID, update)
	if err != nil {
		t.Fatal(err)
	}
	progress := updated.Task
	status := taskEntry(t, q, first.ID, 3)
	if status.Kind != "status" || progress.Status != "in_progress" || progress.Revision != afterNote.Revision+1 || progress.NextEntrySeq != 4 {
		t.Fatalf("status entry %+v; projection %+v", status, progress)
	}

	visible, err := q.ListTaskEntries(ctx, first.ID)
	if err != nil || !slices.Contains(visible, note) {
		t.Fatalf("visible ledger before retraction: %+v, %v", visible, err)
	}
	// A database from an older release already contains this retraction.
	boardExec(t, conn, `INSERT INTO task_entries (task_id, seq, kind, meta_json, content, created_at)
		VALUES (?, ?, 'tombstone', json_object('targetSeq', ?), '', 1)`, first.ID, progress.NextEntrySeq, note.Seq)
	visible, err = q.ListTaskEntries(ctx, first.ID)
	if err != nil || !slices.Equal(visible, []sqlc.TaskEntry{firstEntry, status}) {
		t.Fatalf("visible ledger after retraction: %+v, %v", visible, err)
	}
	if want := []int64{firstEntry.ID, secondEntry.ID, note.ID, status.ID}; !slices.Equal(published, want) {
		t.Errorf("notifications = %v; want %v", published, want)
	}
}

func TestUserTaskBoardKeepsCancelAndReopenFromABotWithoutAUserTurn(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	assignee := tasksvc.Bot("assignee")
	task := createBoardTestTask(t, svc, "Lifecycle control", "ready", "")
	ready, err := svc.Detail(ctx, task.ID)
	if err != nil || ready.Task.Status != "ready" {
		t.Fatalf("read ready Task: %+v, %v", ready, err)
	}

	for _, status := range []string{"cancelled", "blocked"} {
		if _, err := transitionTaskWithLedger(t, conn, svc, task.ID, assignee, status); err == nil {
			t.Errorf("assignee set status to %q", status)
		}
	}
	assertBoardUnchanged(t, q, ready.Task)
	cancelled, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusCancelled)})
	if err != nil || cancelled.Task.Status != "cancelled" || storedTask(t, q, task.ID) != cancelled.Task {
		t.Fatalf("Owner cancelled Task: %+v, %v", cancelled, err)
	}

	if _, err := transitionTaskWithLedger(t, conn, svc, task.ID, assignee, "in_progress"); err == nil {
		t.Fatal("assignee reopened a cancelled Task")
	}
	assertBoardUnchanged(t, q, cancelled.Task)
	reopened, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)})
	if err != nil || reopened.Task.Status != "in_progress" || storedTask(t, q, task.ID) != reopened.Task {
		t.Fatalf("Owner reopened Task: %+v, %v", reopened, err)
	}
}

func TestUserReopenedTaskFencesTheOldDelivery(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	// Given a Task in delivery, an input of its delivery Session, and an Owner completion.
	task := createBoardTestTask(t, svc, "Reopen me", "in_progress", "")
	oldSession := task.ResponsibleSessionID.Int64
	old := scopedActor(ctx, t, q, oldSession)
	done, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusDone)})
	if err != nil || done.Task.Status != "done" {
		t.Fatalf("Owner completed Task: %+v, %v", done, err)
	}

	// When the Task is reopened to Ready.
	reopened, err := transitionTaskWithLedger(t, conn, svc, task.ID, tasksvc.Owner, "ready")
	if err != nil || reopened.Status != "ready" {
		t.Fatalf("reopen Task: %+v, %v", reopened, err)
	}

	// Then a new generation starts without a responsible Session, and the old delivery is stopped.
	if reopened.Generation != done.Task.Generation+1 || reopened.ResponsibleSessionID.Valid {
		t.Fatalf("reopened Task = generation %d, responsible %v; before = generation %d", reopened.Generation, reopened.ResponsibleSessionID, done.Task.Generation)
	}
	var abort int
	if err := conn.QueryRowContext(ctx, `SELECT abort_pending FROM sessions WHERE id = ?`, oldSession).Scan(&abort); err != nil || abort != 1 {
		t.Fatalf("old delivery Session abort_pending = %d, %v", abort, err)
	}
	// And a late report of the old generation cannot write to the new one.
	if allow, err := tasksvc.CanWrite(ctx, q, old, db.SourceTask, reopened); err != nil || allow {
		t.Errorf("old delivery CanWrite = %v, %v; want false, nil", allow, err)
	}
	if allow, err := tasksvc.CanDeliver(ctx, q, old, db.SourceTask, reopened); err != nil || allow {
		t.Errorf("old delivery CanDeliver = %v, %v; want false, nil", allow, err)
	}
}

func TestUserTaskReviewBindsApprovalToLatestSubmission(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Review work", "in_progress", "reviewer")

	submit := func(before sqlc.Task) sqlc.Task {
		t.Helper()
		after, err := transitionTaskWithLedger(t, conn, svc, before.ID, tasksvc.Owner, "in_review")
		if err != nil {
			t.Fatal(err)
		}
		entry := taskEntry(t, q, before.ID, before.NextEntrySeq)
		if after.Status != "in_review" || entry.Kind != "status" ||
			after.Revision != before.Revision+1 || storedTask(t, q, before.ID) != after {
			t.Fatalf("review entry %+v; projection %+v", entry, after)
		}
		return after
	}
	first := submit(task)
	if _, err := svc.Review(ctx, tasksvc.Bot("assignee"), db.SourceUser, task.ID, "approve", &first.Revision, ""); err == nil {
		t.Fatal("bare bot without user source approved review")
	}
	assertBoardUnchanged(t, q, first)

	const feedback = "Include the failure case"
	changes, err := svc.Review(ctx, tasksvc.Owner, db.SourceUser, task.ID, "request_changes", &first.Revision, feedback)
	if err != nil {
		t.Fatal(err)
	}
	entry := taskEntry(t, q, task.ID, first.NextEntrySeq)
	if changes.Task.Status != "in_progress" || changes.Task.Revision != first.Revision+1 || changes.Task.NextEntrySeq != entry.Seq+1 ||
		entry.Kind != "status" || entry.Content != feedback || entry.ActorKind != tasksvc.ActorOwner || storedTask(t, q, task.ID) != changes.Task {
		t.Fatalf("change request entry %+v; projection %+v", entry, changes)
	}
	if !changes.Task.ResponsibleSessionID.Valid || changes.Task.ResponsibleSessionID == task.ResponsibleSessionID {
		t.Fatalf("requesting changes did not give the assignee fresh delivery: %+v", changes.Task)
	}
	if _, err := svc.Review(ctx, tasksvc.Owner, db.SourceUser, task.ID, "request_changes", nil, "Replay"); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("a settled review was decided again: %v", err)
	}
	latest := submit(changes.Task)
	artifact, err := svc.PostEntry(ctx, tasksvc.Owner, db.SourceUser, task.ID, tasksvc.PostEntryParams{
		Kind: "artifact", Content: "Test report",
	}, nil)
	if err != nil || artifact.Kind != "artifact" || artifact.Seq != latest.NextEntrySeq {
		t.Fatalf("posted artifact: %+v, %v", artifact, err)
	}
	withArtifact := storedTask(t, q, task.ID)
	if withArtifact.Status != "in_review" || withArtifact.Revision != latest.Revision+1 {
		t.Fatalf("artifact changed status unexpectedly: before %+v; after %+v", latest, withArtifact)
	}
	if _, err := svc.Review(ctx, tasksvc.Owner, db.SourceUser, task.ID, "approve", &first.Revision, ""); !errors.Is(err, tasksvc.ErrRevision) {
		t.Fatalf("approval with stale revision: got %v; want ErrRevision", err)
	}
	assertBoardUnchanged(t, q, withArtifact)

	done, err := svc.Review(ctx, tasksvc.Owner, db.SourceUser, task.ID, "approve", &withArtifact.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	approval := taskEntry(t, q, task.ID, withArtifact.NextEntrySeq)
	if done.Task.Status != "done" || done.Task.Revision != withArtifact.Revision+1 || done.Task.NextEntrySeq != approval.Seq+1 ||
		approval.Kind != "status" || approval.ActorKind != tasksvc.ActorOwner || storedTask(t, q, task.ID) != done.Task {
		t.Fatalf("approval entry %+v; projection %+v", approval, done)
	}
}

func TestUserTaskBoardDerivesBlockersOnlyFromCurrentGeneration(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Blocked Task", "in_progress", "")
	other := createBoardTestTask(t, svc, "Other Task", "ready", "")
	wake, err := q.GetUnadmittedTaskWake(ctx, task.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	seedEventMonitor := func(id, subID, state, objectKey string, sessionID int64) {
		t.Helper()
		filter := `{"namespace":"github","objectType":"pull","objectKey":"` + objectKey + `","eventType":"merged","revision":"r1","deadlineAt":9999}`
		boardExec(t, conn, `INSERT INTO monitors (id, operation_key, bot_id, session_id, root_request_id, source_submission_id,
			chain_depth, due_at, time_zone, prompt, state, created_at, updated_at, event_filter, max_runs, expires_at, kind)
			VALUES (?, ?, 'assignee', ?, ?, ?, 0, 9999, 'UTC', 'merged', ?, 1, 1, ?, 1, 9999, 'event')`,
			id, "op-"+id, sessionID, subID, subID, state, filter)
	}
	seedEventMonitor("wait-open", wake.ID, "scheduled", "10", task.ResponsibleSessionID.Int64)
	seedEventMonitor("wait-fired", wake.ID, "fired", "11", task.ResponsibleSessionID.Int64)
	boardExec(t, conn, `INSERT INTO submissions (id, session_id, source, content, status, created_at) VALUES ('other-sub', 2, 'task', '', 'pending', 1)`)
	boardExec(t, conn, `INSERT INTO task_inputs (submission_id, task_id, generation) VALUES ('other-sub', ?, 1)`, other.ID)
	seedEventMonitor("wait-other", "other-sub", "scheduled", "12", 2)

	seedQuestion := func(id, taskID, botID, status, submissionStatus string, sessionID int64) {
		t.Helper()
		boardExec(t, conn, `INSERT INTO submissions (id, session_id, source, content, status, created_at)
			VALUES (?, ?, 'child', '', ?, 1)`, id, sessionID, submissionStatus)
		if taskID != "" {
			boardExec(t, conn, `INSERT INTO task_inputs (submission_id, task_id, generation) VALUES (?, ?, 1)`, id, taskID)
		}
		boardExec(t, conn, `INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key,
			text, options_json, status, created_at) VALUES (?, ?, ?, ?, ?, 'Proceed?', '[]', ?, 1)`,
			id, botID, sessionID, id, id, status)
	}
	seedQuestion("answered", task.ID, "assignee", "answered", "done", 1)
	seedQuestion("not-a-task", "", "assignee", "open", "done", 6)
	seedQuestion("unsettled", task.ID, "linked", "open", "pending", 4)
	seedQuestion("another-task", other.ID, "other", "open", "done", 2)
	seedQuestion("delivery-question", task.ID, "assignee", "open", "done", task.ResponsibleSessionID.Int64)
	seedQuestion("child-question", task.ID, "assignee", "open", "done", 3)

	assertBlockers := func(monitorID string, questions map[string]bool) {
		t.Helper()
		blockers, err := tasksvc.ComputeBlockers(ctx, q, task)
		if err != nil {
			t.Fatal(err)
		}
		count := len(questions)
		if monitorID != "" {
			count++
		}
		if len(blockers) != count {
			t.Fatalf("blockers = %+v; want wait %q and questions %v", blockers, monitorID, questions)
		}
		for _, blocker := range blockers {
			switch blocker.Kind {
			case "wait":
				if monitorID == "" || blocker.MonitorID != monitorID || blocker.Namespace != "github" || blocker.ObjectType != "pull" || blocker.ObjectKey != "10" || blocker.EventType != "merged" {
					t.Errorf("unexpected wait blocker %+v; want wait %q", blocker, monitorID)
				}
				monitorID = ""
			case "question":
				if !questions[blocker.QuestionID] {
					t.Errorf("unexpected question blocker %+v; remaining questions %v", blocker, questions)
				}
				delete(questions, blocker.QuestionID)
			default:
				t.Errorf("unexpected blocker kind: %+v", blocker)
			}
		}
	}
	assertBlockers("schedule-wait-open", map[string]bool{"delivery-question": true, "child-question": true})

	closed, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusDone)})
	if err != nil || len(closed.Blockers) != 0 {
		t.Fatalf("closed Task blockers = %d, err = %v; want 0, nil", len(closed.Blockers), err)
	}
	reopened, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)})
	if err != nil {
		t.Fatal(err)
	}
	task = reopened.Task
	boardExec(t, conn, `UPDATE questions SET status = 'answered' WHERE id = 'another-task'`)
	assertBlockers("", nil)
	boardExec(t, conn, `UPDATE questions SET status = 'answered' WHERE id IN ('delivery-question', 'child-question')`)
	assertBlockers("", nil)
	assertBoardUnchanged(t, q, task)
}

func scopedActor(ctx context.Context, t *testing.T, q *sqlc.Queries, id int64) tasksvc.Actor {
	t.Helper()
	conv, err := q.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	input, err := q.GetUnadmittedTaskWake(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return botForInput(ctx, t, q, conv, input)
}

func botForInput(ctx context.Context, t *testing.T, q *sqlc.Queries, conv sqlc.Session, src sqlc.Submission) tasksvc.Actor {
	t.Helper()
	actor, err := tasksvc.BotForInput(ctx, q, conv, src)
	if err != nil {
		t.Fatal(err)
	}
	return actor
}

func openBoardTest(t *testing.T) (*sql.DB, *sqlc.Queries, *tasksvc.Service) {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	boardExec(t, conn, `INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES
		('assignee', 'Assignee', 'faux', 'echo', 1), ('reviewer', 'Reviewer', 'faux', 'echo', 1),
		('linked', 'Linked', 'faux', 'echo', 1), ('other', 'Other', 'faux', 'echo', 1)`)
	boardExec(t, conn, `INSERT INTO sessions (id, bot_id, channel_key, created_at, parent_id) VALUES
		(1, 'assignee', 'main', 1, NULL), (2, 'other', 'main', 1, NULL), (3, 'assignee', 'chat:child', 1, 1),
		(4, 'linked', 'chat:linked', 1, 1), (5, 'linked', 'chat:other-child', 1, 2),
		(6, 'assignee', 'chat:standalone', 1, NULL), (7, 'linked', 'main', 1, NULL),
		(8, 'linked', 'chat:standalone', 1, NULL)`)
	return conn, sqlc.New(conn), tasksvc.New(conn, nil)
}

func transitionTaskWithLedger(t *testing.T, conn *sql.DB, svc *tasksvc.Service, id string, actor tasksvc.Actor, status string) (sqlc.Task, error) {
	t.Helper()
	var updated sqlc.Task
	err := commitLedger(t.Context(), t, conn, svc, func(q *sqlc.Queries, ledger *tasksvc.Ledger) error {
		var err error
		updated, err = ledger.TransitionStatus(t.Context(), actor, db.SourceUser, storedTask(t, q, id), status, time.Now().UnixMilli())
		return err
	})
	return updated, err
}

func commitLedger(ctx context.Context, t *testing.T, conn *sql.DB, svc *tasksvc.Service, change func(*sqlc.Queries, *tasksvc.Ledger) error) error {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	ledger := tasksvc.NewLedger(q)
	if err := change(q, ledger); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	svc.Notify(ledger)
	return nil
}

func boardExec(t *testing.T, conn *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), stmt, args...); err != nil {
		t.Fatalf("execute %s: %v", stmt, err)
	}
}

func createBoardTestTask(t *testing.T, svc *tasksvc.Service, title, status, reviewerID string) sqlc.Task {
	t.Helper()
	params := tasksvc.CreateTaskParams{AssigneeBotID: "assignee", Title: title, Status: status, Note: "Task brief"}
	if reviewerID != "" {
		params.ReviewerKind = tasksvc.ActorOwner
	}
	task, err := svc.CreateTask(t.Context(), tasksvc.Owner, db.SourceUser, params)
	if err != nil {
		t.Fatalf("create Task %q: %v", title, err)
	}
	return task
}

func storedTask(t *testing.T, q *sqlc.Queries, id string) sqlc.Task {
	t.Helper()
	task, err := q.GetTask(t.Context(), id)
	if err != nil {
		t.Fatalf("read Task %s: %v", id, err)
	}
	return task
}

func taskEntry(t *testing.T, q *sqlc.Queries, id string, seq int64) sqlc.TaskEntry {
	t.Helper()
	entry, err := q.GetTaskEntry(t.Context(), sqlc.GetTaskEntryParams{TaskID: id, Seq: seq})
	if err != nil {
		t.Fatalf("read Task %s entry %d: %v", id, seq, err)
	}
	return entry
}

func assertBoardUnchanged(t *testing.T, q *sqlc.Queries, want sqlc.Task) {
	t.Helper()
	if got := storedTask(t, q, want.ID); got != want {
		t.Errorf("Task projection changed: got %+v; want %+v", got, want)
	}
	if entry, err := q.GetTaskEntry(t.Context(), sqlc.GetTaskEntryParams{TaskID: want.ID, Seq: want.NextEntrySeq}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("next ledger sequence %d should be unused: got %+v, %v", want.NextEntrySeq, entry, err)
	}
}

func TestUserOwnerReviewKeepsVerifiedResultUntilAssigneeChanges(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	initial := createBoardTestTask(t, svc, "Keep verified result", tasksvc.StatusInProgress, "owner")
	delivery := scopedActor(ctx, t, q, initial.ResponsibleSessionID.Int64)
	if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
		row, err := q.GetTask(ctx, initial.ID)
		if err != nil {
			return err
		}
		_, err = l.Submit(ctx, delivery, db.SourceTask, row, tasksvc.StatusInReview, "Verified", time.Now().UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	review := storedTask(t, q, initial.ID)
	if review.Status != tasksvc.StatusInReview || review.AcceptanceResult != "Verified" {
		t.Fatalf("delivery did not submit its result: %+v", review)
	}

	// When the assignee changes, delivery restarts and the old review cannot approve an empty result.
	if _, err := svc.UpdateTask(ctx, initial.ID, tasksvc.UpdateParams{AssigneeBotID: new("linked")}); err != nil {
		t.Fatal(err)
	}
	row := storedTask(t, q, initial.ID)
	if row.Status != tasksvc.StatusInProgress || row.AcceptanceResult != "" || !row.ResponsibleSessionID.Valid {
		t.Fatalf("invalid review did not return to delivery: %+v", row)
	}
	if _, err := svc.Review(ctx, tasksvc.Owner, db.SourceUser, initial.ID, "approve", nil, ""); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("the Owner approved a review that no longer exists: %v", err)
	}
}

func TestUserOwnerApproveNotePreservesDeliveryAcceptanceResult(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	initial := createBoardTestTask(t, svc, "Keep delivery summary", tasksvc.StatusInProgress, "owner")
	delivery := scopedActor(ctx, t, q, initial.ResponsibleSessionID.Int64)
	if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
		row, err := q.GetTask(ctx, initial.ID)
		if err != nil {
			return err
		}
		_, err = l.Submit(ctx, delivery, db.SourceTask, row, tasksvc.StatusInReview, "All tests passed", time.Now().UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	inReview := storedTask(t, q, initial.ID)
	done, err := svc.Review(ctx, tasksvc.Owner, db.SourceUser, initial.ID, "approve", &inReview.Revision, "LGTM")
	if err != nil {
		t.Fatal(err)
	}
	if done.Task.Status != tasksvc.StatusDone || done.Task.AcceptanceResult != "All tests passed" {
		t.Fatalf("owner approval note overwrote AcceptanceResult: %+v", done.Task)
	}
	entry := taskEntry(t, q, initial.ID, inReview.NextEntrySeq)
	if entry.Kind != tasksvc.KindStatus || entry.Content != "LGTM" {
		t.Fatalf("review entry did not keep approval note: %+v", entry)
	}
}
