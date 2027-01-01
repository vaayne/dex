package task_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestUserTaskDeliveryPrivilegesFollowActorAndOrigin(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()

	// Given a user-authorized Task, a linked Session and an external run.
	task := createBoardTestTask(t, svc, "Review the patch", "in_progress")
	boardExec(t, conn, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (?, 4, 1)`, task.ID)
	task = storedTask(t, q, task.ID)
	unrelated := createBoardTestTask(t, svc, "Unrelated task", "ready")
	boardExec(t, conn, `UPDATE tasks SET creator_kind = 'source' WHERE id = ?`, unrelated.ID)
	unrelated = storedTask(t, q, unrelated.ID)
	actorAt := func(id int64, sourceID string) tasksvc.Actor {
		t.Helper()
		conv, err := q.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return botForInput(ctx, t, q, conv, sqlc.Submission{ID: sourceID})
	}

	delivery := scopedActor(t.Context(), t, q, task.ResponsibleSessionID.Int64)

	// Check delivery privileges across actors and trusted tool sources.
	origins := []struct {
		name string
		item string
	}{
		{"user", db.SourceUser},
		{"task-wake", db.SourceTask},
		{"child", db.SourceChild},
		{"wake", db.SourceWake},
		{"automation", db.SourceAutomation},
		{"other", ""},
	}
	for _, row := range []struct {
		name     string
		actor    tasksvc.Actor
		manager  []string
		delivery []string
	}{
		{"owner", tasksvc.Owner, []string{"user"}, nil},
		{"responsible-session", delivery, nil, []string{"user", "task-wake", "child", "wake", "automation", "other"}},
		{"assignee-main", actorAt(1, "turn"), []string{"user", "child", "wake"}, nil},
		{"assignee-main-no-source", actorAt(1, ""), nil, nil},
		{"former-bot-reviewer", tasksvc.Bot("reviewer"), nil, nil},
		{"unrelated-main", actorAt(2, "turn"), nil, nil},
		{"linked-main", actorAt(7, "turn"), nil, nil},
		{"assignee-standalone", actorAt(6, "turn"), nil, nil},
		{"assignee-standalone-no-source", actorAt(6, ""), nil, nil},
		{"linked-bot-session", actorAt(8, "turn"), nil, nil},
		{"unlinked-assignee-child", actorAt(3, "turn"), nil, nil},
		{"historical-link", actorAt(4, "turn"), nil, nil},
		{"unlinked-session-same-bot", actorAt(5, "turn"), nil, nil},
		{"unrelated-bot-linked-session-id", botForInput(ctx, t, q, sqlc.Session{BotID: "other", ID: 4, ParentID: sql.NullInt64{Int64: 1, Valid: true}}, sqlc.Submission{ID: "turn"}), nil, nil},
		{"source", tasksvc.Source, nil, nil},
		{"system", tasksvc.System, nil, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			for _, source := range origins {
				want := tasksvc.RoleNone
				if slices.Contains(row.manager, source.name) {
					want = tasksvc.RoleManager
				} else if slices.Contains(row.delivery, source.name) {
					want = tasksvc.RoleDelivery
				}
				if got, err := tasksvc.CanAct(ctx, q, row.actor, source.item, task); err != nil || got != want {
					t.Errorf("CanAct(%s) = %v, %v; want %v, nil", source.name, got, err, want)
				}
			}
		})
	}

	// Another Task's delivery or a historically linked Session cannot steer this Task.
	for name, actor := range map[string]tasksvc.Actor{
		"other-delivery": delivery,
		"linked-session": actorAt(4, "turn"),
	} {
		if role, err := tasksvc.CanAct(ctx, q, actor, db.SourceUser, unrelated); err != nil || role != tasksvc.RoleNone {
			t.Errorf("%s delivery role on other Task = %v, %v; want RoleNone", name, role, err)
		}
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
	var published int
	svc.SetOnChange(func() {
		published++
		readCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var seq, nextSeq int64
		err := reader.QueryRowContext(readCtx, `SELECT e.seq, t.next_entry_seq
			FROM task_entries e JOIN tasks t ON t.id = e.task_id ORDER BY e.id DESC LIMIT 1`).Scan(&seq, &nextSeq)
		if err != nil || nextSeq != seq+1 {
			t.Errorf("Board callback sees seq=%d, next seq=%d, err=%v; want committed entry and projection", seq, nextSeq, err)
		}
	})

	first := createBoardTestTask(t, svc, "First Task", "ready")
	second := createBoardTestTask(t, svc, "Second Task", "ready")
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
	if published != 3 {
		t.Errorf("notifications after rejected writes = %d; want 3", published)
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
	if published != 4 {
		t.Errorf("notifications = %d; want 4", published)
	}
}

func TestUserTaskBoardKeepsCancelAndReopenFromABotWithoutAUserTurn(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	assignee := tasksvc.Bot("assignee")
	task := createBoardTestTask(t, svc, "Lifecycle control", "ready")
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
	task := createBoardTestTask(t, svc, "Reopen me", "in_progress")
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
	// And a late report of the old generation cannot act on the new one.
	if role, err := tasksvc.CanAct(ctx, q, old, db.SourceTask, reopened); err != nil || role != tasksvc.RoleNone {
		t.Errorf("old delivery CanAct = %v, %v; want RoleNone, nil", role, err)
	}
}

func TestUserTaskInReviewSendBackAndAcceptance(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Review work", "in_progress")
	origSession := task.ResponsibleSessionID
	origGen := task.Generation

	// Submit for review from delivery Session.
	delivery := scopedActor(ctx, t, q, origSession.Int64)
	if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
		cur, err := q.GetTask(ctx, task.ID)
		if err != nil {
			return err
		}
		_, err = l.TransitionStatus(ctx, delivery, db.SourceTask, cur, tasksvc.StatusInReview, "Verified result", time.Now().UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	inReview := storedTask(t, q, task.ID)
	if inReview.Status != tasksvc.StatusInReview || inReview.AcceptanceResult != "Verified result" {
		t.Fatalf("inReview = %+v", inReview)
	}

	// Posting an Owner note on in_review sends it back to in_progress keeping the same Session and generation.
	const feedback = "Include the failure case"
	if _, err := svc.PostEntry(ctx, tasksvc.Owner, db.SourceUser, task.ID, tasksvc.PostEntryParams{
		Kind: tasksvc.KindNote, Content: feedback,
	}, nil); err != nil {
		t.Fatal(err)
	}
	sentBack := storedTask(t, q, task.ID)
	if sentBack.Status != tasksvc.StatusInProgress || sentBack.ResponsibleSessionID != origSession || sentBack.Generation != origGen || sentBack.AcceptanceResult != "" {
		t.Fatalf("sent back task = %+v; want in_progress same session %v gen %d", sentBack, origSession, origGen)
	}

	// Resubmit for review and accept via UpdateTask(done), preserving the prior AcceptanceResult.
	if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
		cur, err := q.GetTask(ctx, task.ID)
		if err != nil {
			return err
		}
		_, err = l.TransitionStatus(ctx, delivery, db.SourceTask, cur, tasksvc.StatusInReview, "All tests passed", time.Now().UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	latest := storedTask(t, q, task.ID)
	if _, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusDone), Revision: &inReview.Revision}); !errors.Is(err, tasksvc.ErrRevision) {
		t.Fatalf("stale revision close = %v; want ErrRevision", err)
	}
	done, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusDone), Revision: &latest.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if done.Task.Status != tasksvc.StatusDone || done.Task.AcceptanceResult != "All tests passed" {
		t.Fatalf("accepted task = %+v; want done preserving AcceptanceResult", done.Task)
	}
}

func TestUserTaskBoardDerivesBlockersOnlyFromCurrentGeneration(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Blocked Task", "in_progress")
	other := createBoardTestTask(t, svc, "Other Task", "ready")
	wake, err := q.GetUnadmittedTaskWake(ctx, task.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	seedEventMonitor := func(id, subID, state, objectKey string, sessionID int64) {
		t.Helper()
		filter := `{"namespace":"github","objectType":"pull","objectKey":"` + objectKey + `","eventType":"merged","revision":"r1","deadlineAt":9999}`
		boardExec(t, conn, `INSERT INTO monitors (id, operation_key, bot_id, session_id, root_request_id, source_submission_id,
			chain_depth, due_at, time_zone, prompt, state, created_at, updated_at, event_filter, max_runs, expires_at, kind, wait_for)
			VALUES (?, ?, 'assignee', ?, ?, ?, 0, 9999, 'UTC', 'merged', ?, 1, 1, ?, 1, 9999, 'event',1)`,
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
		updated, err = ledger.TransitionStatus(t.Context(), actor, db.SourceUser, storedTask(t, q, id), status, "", time.Now().UnixMilli())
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

func createBoardTestTask(t *testing.T, svc *tasksvc.Service, title, status string) sqlc.Task {
	t.Helper()
	params := tasksvc.CreateTaskParams{AssigneeBotID: "assignee", Title: title, Status: status, Note: "Task brief"}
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

func TestUserAssigneeChangeClearsReviewAndRestartsDelivery(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	initial := createBoardTestTask(t, svc, "Keep verified result", tasksvc.StatusInProgress)
	delivery := scopedActor(ctx, t, q, initial.ResponsibleSessionID.Int64)
	if err := commitLedger(ctx, t, conn, svc, func(q *sqlc.Queries, l *tasksvc.Ledger) error {
		row, err := q.GetTask(ctx, initial.ID)
		if err != nil {
			return err
		}
		_, err = l.TransitionStatus(ctx, delivery, db.SourceTask, row, tasksvc.StatusInReview, "Verified", time.Now().UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	review := storedTask(t, q, initial.ID)
	if review.Status != tasksvc.StatusInReview || review.AcceptanceResult != "Verified" {
		t.Fatalf("delivery did not submit its result: %+v", review)
	}

	// When the assignee changes, delivery restarts and acceptance_result is cleared.
	if _, err := svc.UpdateTask(ctx, initial.ID, tasksvc.UpdateParams{AssigneeBotID: new("linked")}); err != nil {
		t.Fatal(err)
	}
	row := storedTask(t, q, initial.ID)
	if row.Status != tasksvc.StatusInProgress || row.AcceptanceResult != "" || !row.ResponsibleSessionID.Valid {
		t.Fatalf("reassign did not return to fresh delivery: %+v", row)
	}
}

func TestTaskOwnerSurvivesReassignment(t *testing.T) {
	_, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Review", "ready")
	if _, err := svc.UpdateTask(ctx, tasksvc.FormatKey(task.Number), tasksvc.UpdateParams{AssigneeBotID: new("other")}); err != nil {
		t.Fatal(err)
	}
	task = storedTask(t, q, task.ID)
	for id, want := range map[int64]tasksvc.Role{1: tasksvc.RoleManager, 2: tasksvc.RoleNone, 6: tasksvc.RoleNone} {
		s, err := q.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		actor := botForInput(ctx, t, q, s, sqlc.Submission{ID: "turn"})
		if got, err := tasksvc.CanAct(ctx, q, actor, db.SourceUser, task); err != nil || got != want {
			t.Errorf("Session %d got %v, %v want %v", id, got, err, want)
		}
	}
}

func TestLegacyTaskPinsEffectiveOwner(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	item := createBoardTestTask(t, svc, "Legacy", "ready")
	boardExec(t, conn, `UPDATE tasks SET owner_bot_id=NULL,assignee_bot_id='other' WHERE id=?`, item.ID)
	key := tasksvc.FormatKey(item.Number)
	if _, err := svc.UpdateTask(ctx, key, tasksvc.UpdateParams{AssigneeBotID: new("assignee")}); err != nil {
		t.Fatal(err)
	}
	if got := storedTask(t, q, item.ID).OwnerBotID.String; got != "other" {
		t.Fatalf("legacy Owner = %q", got)
	}
	for _, id := range []string{"assignee", "other"} {
		if err := db.CheckDeleteBot(ctx, q, id); !errors.Is(err, db.ErrBotBusy) {
			t.Fatalf("delete %s: %v", id, err)
		}
	}
	boardExec(t, conn, `UPDATE sessions SET channel_key='chat:retired' WHERE id=2`)
	if _, err := svc.UpdateTask(ctx, key, tasksvc.UpdateParams{AssigneeBotID: new("other")}); err == nil {
		t.Fatal("missing Main silently replaced")
	}
}

func TestInvalidMainCannotAcceptOrReceiveReview(t *testing.T) {
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	item := createBoardTestTask(t, svc, "Review", "in_progress")
	// A channel named main that also carries a historical delivery is not a Main.
	boardExec(t, conn, `INSERT INTO task_sessions(task_id,session_id,linked_at) VALUES(?,1,1)`, item.ID)
	main, err := q.GetSession(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	actor := botForInput(ctx, t, q, main, sqlc.Submission{ID: "turn"})
	if _, err := transitionTaskWithLedger(t, conn, svc, item.ID, actor, tasksvc.StatusDone); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("invalid Main accepted: %v", err)
	}
	delivery := scopedActor(ctx, t, q, item.ResponsibleSessionID.Int64)
	err = commitLedger(ctx, t, conn, svc, func(_ *sqlc.Queries, l *tasksvc.Ledger) error {
		_, err := l.TransitionStatus(ctx, delivery, db.SourceTask, item, tasksvc.StatusInReview, "Verified", time.Now().UnixMilli())
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "no valid Owner Main") || storedTask(t, q, item.ID).Status != tasksvc.StatusInProgress {
		t.Fatalf("review without valid Main: %v", err)
	}
}
