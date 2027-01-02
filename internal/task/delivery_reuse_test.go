package task_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserChoosesEarliestTopLevelLinkedSessionForTaskBot(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Pick the first Session", tasksvc.StatusInProgress)
	initialID := task.ResponsibleSessionID.Int64
	ensure := func(botID, key string) int64 {
		t.Helper()
		c, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: botID, ChannelKey: key, Title: key, CreatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	otherBot := ensure("linked", "chat:other-bot")
	earlierID := ensure("assignee", "chat:earlier")
	tieFirst := ensure("assignee", "chat:tie-first")
	tieSecond := ensure("assignee", "chat:tie-second")
	childID := ensure("assignee", "chat:linked-child")
	boardExec(t, conn, `UPDATE sessions SET parent_id = 1 WHERE id = ?`, childID)
	for _, link := range []struct {
		id     int64
		linked int64
	}{
		{childID, 1},
		{otherBot, 2},
		{tieFirst, 5},
		{tieSecond, 5},
		{earlierID, 10},
	} {
		boardExec(t, conn, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (?, ?, ?)`, task.ID, link.id, link.linked)
	}
	before, err := q.ListTaskSessions(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 6 {
		t.Fatalf("initial links = %+v; want delivery, child, other bot, and four candidates", before)
	}

	// Stop and explicitly Start again. The earliest top-level link for the Assignee Bot wins by
	// linked_at, then Session ID. Child Sessions and other Bots are excluded.
	if _, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{DeliveryAction: "stop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	reused := storedTask(t, q, task.ID)
	if !reused.ResponsibleSessionID.Valid || reused.ResponsibleSessionID.Int64 != tieFirst {
		t.Fatalf("reused Session = %v, want earliest top-level Session %d (initial %d, tie %d, later %d)",
			reused.ResponsibleSessionID, tieFirst, initialID, tieSecond, earlierID)
	}
	after, err := q.ListTaskSessions(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("restart changed link history: before=%d after=%d", len(before), len(after))
	}
	for i := range before {
		b, a := before[i], after[i]
		if a.SessionID != b.SessionID || a.BotID != b.BotID || a.BotName != b.BotName || a.Title != b.Title || a.LinkedAt != b.LinkedAt {
			t.Fatalf("link %d changed: before=%+v after=%+v", i, b, a)
		}
	}

	// With no matching top-level Session, Start creates one and links it beside the history.
	ready := createBoardTestTask(t, svc, "Create when no match", tasksvc.StatusReady)
	boardExec(t, conn, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (?, 3, 1), (?, 8, 2)`, ready.ID, ready.ID)
	if _, err := svc.UpdateTask(ctx, ready.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	started := storedTask(t, q, ready.ID)
	if !started.ResponsibleSessionID.Valid || started.ResponsibleSessionID.Int64 == 3 || started.ResponsibleSessionID.Int64 == 8 {
		t.Fatalf("created Session = %v, want a new top-level assignee Session", started.ResponsibleSessionID)
	}
	created, err := q.GetSession(ctx, started.ResponsibleSessionID.Int64)
	if err != nil || created.BotID != "assignee" || created.ParentID.Valid {
		t.Fatalf("created Session = %+v, %v; want top-level assignee Session", created, err)
	}
}

func TestUserFenceStopsOldTaskInputsAndReuseClearsStalePending(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	task := createBoardTestTask(t, svc, "Stop old inputs", tasksvc.StatusInProgress)
	sessionID := task.ResponsibleSessionID.Int64
	other := createBoardTestTask(t, svc, "Untouched delivery", tasksvc.StatusInProgress)
	initial, err := q.GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	seed := func(id, source, content string, admitted bool) sqlc.Submission {
		t.Helper()
		if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: id, SessionID: sessionID, Content: content, Attachments: "null",
			Origin: "web", Source: source, WhenBusy: "followUp", CreatedAt: 10,
		}); err != nil {
			t.Fatal(err)
		}
		if admitted {
			if _, err := conn.ExecContext(ctx, `UPDATE submissions SET admitted_at = 11 WHERE id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
		sub, err := q.GetSubmission(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return sub
	}
	// Ordinary chat in the reusable Session has no Task binding.
	unbound := seed("unbound-chat", db.SourceUser, "ordinary chat", false)
	// Bound receipts cover admitted and queued user input, a child receipt, and the Task wake.
	admittedUser := seed("old-user-admitted", db.SourceUser, "admitted user", true)
	queuedUser := seed("old-user-queued", db.SourceUser, "queued user", false)
	child := seed("old-child", db.SourceChild, "child result", false)
	for _, id := range []string{admittedUser.ID, queuedUser.ID, child.ID} {
		if err := tasksvc.BindInput(ctx, q, id); err != nil {
			t.Fatalf("bind %s: %v", id, err)
		}
	}

	// When the Task stops, the fence stops every pending input bound to the old generation.
	if _, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{DeliveryAction: "stop"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{initial.ID, admittedUser.ID, queuedUser.ID, child.ID} {
		sub, err := q.GetSubmission(ctx, id)
		if err != nil || sub.Status != "unanswered" || sub.Reason.String != "stopped" || !sub.SettledAt.Valid {
			t.Fatalf("stopped input %s = %+v, %v", id, sub, err)
		}
	}
	var bound int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM task_inputs WHERE task_id = ?`, task.ID).Scan(&bound); err != nil || bound != 4 {
		t.Fatalf("task_inputs = %d, %v; want all 4 bindings preserved", bound, err)
	}
	if got := receiptRow(t, q, unbound.ID); got.Status != "pending" {
		t.Fatalf("unbound chat changed: %+v", got)
	}
	otherWake, err := q.GetUnadmittedTaskWake(ctx, other.ResponsibleSessionID.Int64)
	if err != nil || otherWake.ID == "" {
		t.Fatalf("another Task was affected: %+v, %v", otherWake, err)
	}
	if _, err := q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{
		ID: admittedUser.ID, Status: "done", SettledAt: sql.NullInt64{Int64: 20, Valid: true},
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("late native settlement error = %v; want sql.ErrNoRows", err)
	}
	if got := receiptRow(t, q, admittedUser.ID); got.Status != "unanswered" || got.Reason.String != "stopped" {
		t.Fatalf("late settlement changed stopped input: %+v", got)
	}
	stoppedSession, err := q.GetSession(ctx, sessionID)
	if err != nil || stoppedSession.AbortPending != 1 {
		t.Fatalf("retired Session abort_pending = %+v, %v; want 1", stoppedSession, err)
	}
	assertState := func(want string) {
		t.Helper()
		rows, err := q.ListTaskSessions(ctx, task.ID)
		if err != nil || len(rows) != 1 || rows[0].State != want {
			t.Fatalf("ListTaskSessions = %+v, %v; want %s", rows, err, want)
		}
	}
	assertState("cancelled")

	// Simulate pending receipts left by an older build, including a stale unadmitted Task wake
	// that still occupies the Session's unique wake slot.
	for _, id := range []string{initial.ID, admittedUser.ID, queuedUser.ID, child.ID} {
		boardExec(t, conn, `UPDATE submissions SET status = 'pending', reason = NULL, settled_at = NULL,
			admitted_at = CASE WHEN id = ? THEN 11 ELSE NULL END WHERE id = ?`, admittedUser.ID, id)
	}
	if oldWake, err := q.GetUnadmittedTaskWake(ctx, sessionID); err != nil || oldWake.ID != initial.ID || oldWake.AdmittedAt.Valid {
		t.Fatalf("old wake did not keep the unadmitted slot: %+v, %v", oldWake, err)
	}
	assertState("cancelled")

	// When explicit Start reuses the Session, the same cleanup stops stale pending inputs and
	// queues one current assigned wake even while native cancellation is still pending.
	if _, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	resumed := storedTask(t, q, task.ID)
	if !resumed.ResponsibleSessionID.Valid || resumed.ResponsibleSessionID.Int64 != sessionID {
		t.Fatalf("Start reused Session = %v, want %d", resumed.ResponsibleSessionID, sessionID)
	}
	for _, id := range []string{initial.ID, admittedUser.ID, queuedUser.ID, child.ID} {
		if got := receiptRow(t, q, id); got.Status != "unanswered" || got.Reason.String != "stopped" {
			t.Fatalf("stale input %s = %+v; want stopped", id, got)
		}
	}
	if got := receiptRow(t, q, unbound.ID); got.Status != "pending" {
		t.Fatalf("reuse changed unbound chat: %+v", got)
	}
	wake, err := q.GetUnadmittedTaskWake(ctx, sessionID)
	if err != nil || wake.ID == initial.ID || wake.Source != db.SourceTask || wake.Status != "pending" {
		t.Fatalf("current wake = %+v, %v; want a new Task wake", wake, err)
	}
	var generation int64
	if err := conn.QueryRowContext(ctx, `SELECT generation FROM task_inputs WHERE submission_id = ? AND task_id = ?`, wake.ID, task.ID).Scan(&generation); err != nil || generation != resumed.Generation {
		t.Fatalf("current wake binding = gen %d, %v; want %d", generation, err, resumed.Generation)
	}
	assertState("running")
}

func receiptRow(t *testing.T, q *sqlc.Queries, id string) sqlc.Submission {
	t.Helper()
	sub, err := q.GetSubmission(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func TestUserTaskSourceDefaultsApplyOnlyWhenCreatingSession(t *testing.T) {
	t.Parallel()
	conn, q, svc := openBoardTest(t)
	ctx := t.Context()
	source, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "assignee", ChannelKey: "chat:source", Title: "Source", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	boardExec(t, conn, `UPDATE sessions SET runner_id = 'remote-runner', cwd = '/source/work' WHERE id = ?`, source.ID)
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "source-grant", SessionID: source.ID, Content: "create the task", Attachments: "null",
		Origin: "web", Source: db.SourceUser, WhenBusy: "followUp", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	linkSource := func(taskID string, key string) {
		t.Helper()
		boardExec(t, conn, `INSERT INTO operations (key, bot_id, session_id, source_request_id, action, result)
			VALUES (?, 'assignee', ?, 'source-grant', 'new', json_object('id', ?))`, key, source.ID, taskID)
	}

	// Reusing an existing historical Session must not overwrite its runner, cwd, or other settings.
	existing, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "assignee", ChannelKey: "chat:existing", Title: "Existing", CreatedAt: 2})
	if err != nil {
		t.Fatal(err)
	}
	boardExec(t, conn, `UPDATE sessions SET runner_id = 'local', cwd = '/existing/work',
		model_provider = 'faux', model_id = 'custom', thinking_level = 'high' WHERE id = ?`, existing.ID)
	ready := createBoardTestTask(t, svc, "Reuse existing settings", tasksvc.StatusReady)
	boardExec(t, conn, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (?, ?, 3)`, ready.ID, existing.ID)
	linkSource(ready.ID, "source-reuse")
	if _, err := svc.UpdateTask(ctx, ready.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	reused := storedTask(t, q, ready.ID)
	if !reused.ResponsibleSessionID.Valid || reused.ResponsibleSessionID.Int64 != existing.ID {
		t.Fatalf("reused Session = %v, want %d", reused.ResponsibleSessionID, existing.ID)
	}
	got, err := q.GetSession(ctx, existing.ID)
	if err != nil || got.RunnerID != "local" || got.Cwd != "/existing/work" || got.ModelID != "custom" || got.ThinkingLevel != "high" {
		t.Fatalf("reused Session settings changed: %+v, %v", got, err)
	}

	// Creating a new Session for that Task applies the Source request runner and cwd defaults.
	fresh := createBoardTestTask(t, svc, "Create with source defaults", tasksvc.StatusReady)
	boardExec(t, conn, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES (?, 3, 1), (?, 8, 2)`, fresh.ID, fresh.ID)
	linkSource(fresh.ID, "source-create")
	if _, err := svc.UpdateTask(ctx, fresh.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)}); err != nil {
		t.Fatal(err)
	}
	created := storedTask(t, q, fresh.ID)
	if !created.ResponsibleSessionID.Valid || created.ResponsibleSessionID.Int64 == existing.ID ||
		created.ResponsibleSessionID.Int64 == 3 || created.ResponsibleSessionID.Int64 == 8 {
		t.Fatalf("created Session = %v, want a new top-level assignee Session", created.ResponsibleSessionID)
	}
	createdSession, err := q.GetSession(ctx, created.ResponsibleSessionID.Int64)
	if err != nil || createdSession.RunnerID != "remote-runner" || createdSession.Cwd != "/source/work" {
		t.Fatalf("created Session defaults = %+v, %v; want source runner and cwd", createdSession, err)
	}
}

func TestTaskWorkdirFiltersDeliveryCandidatesBeforeReuse(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, q, svc := openBoardTest(t)
	task := createBoardTestTask(t, svc, "Keep linked history", tasksvc.StatusReady)
	boardExec(t, conn, "UPDATE tasks SET runner_id='local', cwd='/target' WHERE id=?", task.ID)
	var ids []int64
	for i, key := range []string{"other", "busy", "idle"} {
		c, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "assignee", ChannelKey: "chat:" + key, Title: key, CreatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
		boardExec(t, conn, "INSERT INTO task_sessions(task_id,session_id,linked_at) VALUES(?,?,?)", task.ID, c.ID, i+1)
		boardExec(t, conn, "UPDATE sessions SET runner_id='local',cwd='/old' WHERE id=?", c.ID)
	}
	boardExec(t, conn, "UPDATE sessions SET runner_id='other-runner' WHERE id=?", ids[0])
	boardExec(t, conn, "INSERT INTO submissions(id,session_id,content,status,created_at,source,origin) VALUES('chat-busy',?,'chat','pending',1,'user','web')", ids[1])
	for range 2 {
		started, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{Status: new(tasksvc.StatusInProgress)})
		if err != nil || started.Task.ResponsibleSessionID.Int64 != ids[2] {
			t.Fatalf("selected %v, want %d: %v", started.Task.ResponsibleSessionID, ids[2], err)
		}
		for i, id := range ids {
			c, err := q.GetSession(ctx, id)
			if err != nil || c.Cwd != []string{"/old", "/old", "/target"}[i] {
				t.Fatalf("candidate %d: %q, %v", id, c.Cwd, err)
			}
		}
		if _, err := svc.UpdateTask(ctx, task.ID, tasksvc.UpdateParams{DeliveryAction: "stop"}); err != nil {
			t.Fatal(err)
		}
	}
}
