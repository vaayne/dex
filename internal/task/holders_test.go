package task_test

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskHolderFollowsOnlyDirectChildResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, id, producer, kind string
		child                    int64
		want                     bool
	}{
		{"native result", "result:child-turn", "sub_session", "session_result", 3, true},
		{"explicit report", "report:tool-key", "sub_session", "session_result", 3, true},
		{"failure envelope", "err:opaque-id", "sub_session", "session_result", 3, true},
		{"other parent", "report:tool-key", "sub_session", "session_result", 5, false},
		{"other producer", "err:opaque-id", "plugin", "session_result", 3, false},
		{"ordinary text", "report:tool-key", "sub_session", "message", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given work with a long chain of delegated inputs, and a result for its latest child.
			conn, q, svc := openBoardTest(t)
			task := createBoardTestTask(t, svc, "Review", "in_progress", "")
			storeHandoffInput(t, conn, "root", 1, "message", "web", "user", "done", "", `plain text`, 1)
			if err := q.AssociateTaskInput(t.Context(), sqlc.AssociateTaskInputParams{SubmissionID: "root", TaskID: task.ID}); err != nil {
				t.Fatal(err)
			}
			parent := "root"
			for i := range 20 {
				id := fmt.Sprintf("turn-%d", i)
				storeHandoffInput(t, conn, id, 3, "message", "task", "sub_session", "done", parent, `delegated work`, 1)
				parent = id
			}
			storeHandoffInput(t, conn, "child-turn", tc.child, "message", "task", "sub_session", "done", parent, `latest work`, 1)
			storeHandoffInput(t, conn, tc.id, 1, tc.kind, "task", tc.producer, "pending", "", `{"session-result":{"turn":"child-turn"}}`, 2)

			// When reading the Task's holders, then only a valid result from its direct child counts.
			holders, err := tasksvc.Holders(t.Context(), q, []sqlc.Task{task})
			if err != nil {
				t.Fatal(err)
			}
			got := holders[task.ID]
			if want := (tasksvc.Attention{Queued: tc.want}); got != want {
				t.Fatalf("attention from the result = %+v; want %+v", got, want)
			}
		})
	}
}

func TestUserTaskHandoffSummarizesHolders(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		given func(t *testing.T, conn *sql.DB, q *sqlc.Queries, svc *tasksvc.Service, task sqlc.Task)
		want  tasksvc.Attention
		state string
	}{
		{"no holder", func(*testing.T, *sql.DB, *sqlc.Queries, *tasksvc.Service, sqlc.Task) {}, tasksvc.Attention{}, "unattended"},
		{"queued input", func(t *testing.T, conn *sql.DB, q *sqlc.Queries, _ *tasksvc.Service, task sqlc.Task) {
			storeTaskInput(t, conn, q, task, "queued", false)
		}, tasksvc.Attention{Queued: true}, "queued"},
		{"admitted input", func(t *testing.T, conn *sql.DB, q *sqlc.Queries, _ *tasksvc.Service, task sqlc.Task) {
			storeTaskInput(t, conn, q, task, "running", true)
			storeTaskInput(t, conn, q, task, "next", false)
		}, tasksvc.Attention{Active: true, Queued: true}, "active"},
		{"two blockers", func(t *testing.T, _ *sql.DB, q *sqlc.Queries, svc *tasksvc.Service, task sqlc.Task) {
			for _, title := range []string{"Build", "Verify"} {
				upstream := createBoardTestTask(t, svc, title, "ready", "")
				if _, err := q.InsertTaskDependency(t.Context(), sqlc.InsertTaskDependencyParams{TaskID: task.ID, DependsOnTaskID: upstream.ID, CreatedAt: 1}); err != nil {
					t.Fatal(err)
				}
			}
		}, tasksvc.Attention{Active: true, Blockers: 2}, "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given an in-progress Task with the case's holders.
			conn, q, svc := openBoardTest(t)
			task := createBoardTestTask(t, svc, "Review", "in_progress", "")
			tc.given(t, conn, q, svc, task)

			// When reading its holders and its Board summary.
			holders, err := tasksvc.Holders(t.Context(), q, []sqlc.Task{task})
			if err != nil {
				t.Fatal(err)
			}
			list, err := svc.ListTasks(t.Context(), tasksvc.Filter{})
			if err != nil {
				t.Fatal(err)
			}

			// Then the Board shows the same state and blocker count as the summary.
			got := holders[task.ID]
			if got != tc.want || got.Handoff(task.Status) != tc.state {
				t.Fatalf("attention = %+v (%s); want %+v (%s)", got, got.Handoff(task.Status), tc.want, tc.state)
			}
			i := slices.IndexFunc(list, func(row tasksvc.Summary) bool { return row.Task.ID == task.ID })
			if i < 0 || list[i].Handoff != tc.state || list[i].BlockerCount != tc.want.Blockers {
				t.Fatalf("Board rows = %+v; want %s with handoff %q and %d blockers", list, task.ID, tc.state, tc.want.Blockers)
			}
		})
	}
}

func storeTaskInput(t *testing.T, conn *sql.DB, q *sqlc.Queries, task sqlc.Task, id string, admitted bool) {
	t.Helper()
	storeHandoffInput(t, conn, id, 1, "message", "web", "user", "pending", "", `work`, 1)
	if admitted {
		boardExec(t, conn, `UPDATE submissions SET admitted_at = 1 WHERE id = ?`, id)
	}
	if err := q.AssociateTaskInput(t.Context(), sqlc.AssociateTaskInputParams{SubmissionID: id, TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestUserTaskDoesNotNudgeAgainForOldChildOutputs(t *testing.T) {
	t.Parallel()
	conn, _, svc := openBoardTest(t)
	task := createBoardTestTask(t, svc, "Review", "in_progress", "")

	// Given a delegated turn whose completion already caused a nudge.
	storeHandoffInput(t, conn, "root", 1, "message", "web", "user", "done", "", `plain text`, 1)
	storeHandoffInput(t, conn, "child-turn", 3, "message", "task", "sub_session", "done", "root", `delegated work`, 1)
	boardExec(t, conn, `INSERT INTO task_tool_operations (key, bot_id, session_id, source_request_id, action, result)
		VALUES ('creation', 'assignee', 1, 'root', 'new', json_object('id', ?))`, task.ID)
	check := func(id string, now int64) {
		t.Helper()
		err := commitLedger(t, conn, svc, func(q *sqlc.Queries, ledger *tasksvc.Ledger) error {
			sub, err := q.GetSubmission(t.Context(), id)
			if err != nil {
				return err
			}
			return ledger.NudgeUnattended(t.Context(), now, func(origin string) bool { return origin == "web" }, sub.SessionID, sub.ID)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	storeHandoffInput(t, conn, "result:child-turn", 1, "session_result", "task", "sub_session", "done", "", `{}`, 2)
	check("result:child-turn", 2)
	boardExec(t, conn, `UPDATE submissions SET status = 'done' WHERE kind = 'task_wake'`)

	// When a later report for the old work is checked, an output alone is not new work.
	storeHandoffInput(t, conn, "report:tool-key", 1, "session_result", "task", "sub_session", "done", "", `{"session-result":{"turn":"child-turn"}}`, 3)
	check("report:tool-key", 3)
	var count int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM submissions WHERE kind = 'task_wake'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("after old child output: got %d wakes, want 1, err=%v", count, err)
	}
}

func storeHandoffInput(t *testing.T, conn *sql.DB, id string, sessionID int64, kind, origin, producer, status, parent, content string, at int64) {
	t.Helper()
	boardExec(t, conn, `INSERT INTO submissions (id, session_id, kind, origin, producer, status, parent_request_id, content, created_at)
		VALUES (?, ?, ?, ?, ?, ?, nullif(?, ''), ?, ?)`, id, sessionID, kind, origin, producer, status, parent, content, at)
}
