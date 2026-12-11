package task_test

import (
	"database/sql"
	"fmt"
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
			if tc.want && (len(got) != 1 || got[0].Kind != "session_result" || got[0].SessionID != 1 || !got[0].Queued) || !tc.want && len(got) != 0 {
				t.Fatalf("holder from the result = %+v; want a queued result holder: %v", got, tc.want)
			}
		})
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
