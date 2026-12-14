package session

import (
	"strconv"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserTaskChildExecutionSettlesWithoutTaskWake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, state, receiptStatus, reason string
		results                            int
	}{
		{name: "completed", state: "completed", receiptStatus: "done", results: 1},
		{name: "failed", state: "failed", receiptStatus: "unanswered", reason: "model_error", results: 1},
		{name: "stopped before admission", state: "cancelled", receiptStatus: "unanswered", reason: "stopped"},
		{name: "withdrawn before admission", state: "cancelled", receiptStatus: "unanswered", reason: "withdrawn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Given a Task that its delivery Session delegates to a child.
			ctx := t.Context()
			r := startNative(t, "echo")
			task, err := tasksvc.New(r.conn, nil).CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{AssigneeBotID: "bot", Title: "Prepare draft", Status: tasksvc.StatusInProgress})
			if err != nil {
				t.Fatal(err)
			}
			parent := task.ResponsibleSessionID.Int64
			ref, err := r.service.createExecution(ctx, parent, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
			if err != nil {
				t.Fatal(err)
			}
			start, err := r.q.GetUnadmittedTaskWake(ctx, parent)
			if err != nil {
				t.Fatal(err)
			}
			source := engine.TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: start.ID, Key: "bot/spawn-task-worker"}

			args := NewArgs{Title: "Draft", Message: "Prepare draft"}
			if tc.reason == "model_error" {
				// The faux mixed model rejects the non-JSON message.
				args.Provider, args.ModelID = "faux", "mixed"
			}
			child, err := r.service.ToolSessionNew(ctx, source, args)
			if err != nil {
				t.Fatal(err)
			}
			childID, err := strconv.ParseInt(child.ID, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			turn := turnID(source.Key)
			getExecution := func() sqlc.TaskSession {
				t.Helper()
				row, err := r.q.GetTaskSession(ctx, sqlc.GetTaskSessionParams{TaskID: task.ID, SessionID: childID})
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			if row := getExecution(); row.TurnRequestID != turn || row.State != "running" || row.EndedAt.Valid {
				t.Errorf("new execution: turn=%q state=%q ended=%v, want %q running and no end time", row.TurnRequestID, row.State, row.EndedAt, turn)
			}
			countEntries := func() int {
				t.Helper()
				var n int
				if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM task_entries WHERE task_id = ?`, task.ID).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			before := countEntries()

			// When the child finishes, fails, or is stopped or withdrawn before admission.
			switch tc.reason {
			case "stopped":
				if err := r.service.Stop(ctx, "bot", childID, nil); err != nil {
					t.Fatal(err)
				}
			case "withdrawn":
				if _, err := r.service.Withdraw(ctx, "bot", childID, turn); err != nil {
					t.Fatal(err)
				}
			default:
				if err := r.service.admit(ctx, taskInput(t, r, turn)); err != nil {
					t.Fatal(err)
				}
			}
			sub := awaitReceipt(t, r, turn)
			if sub.Status != tc.receiptStatus || sub.Reason.String != tc.reason {
				t.Fatalf("child receipt = %s (%s), want %s (%s)", sub.Status, sub.Reason.String, tc.receiptStatus, tc.reason)
			}
			if replay, err := r.service.ToolSessionNew(ctx, source, args); err != nil || replay.ID != child.ID {
				t.Fatalf("session_new replay: %+v, %v", replay, err)
			}

			// A follow-up binds another exact turn and projects the latest execution.
			last := sub
			if sub.Status == "done" {
				followUp := source
				followUp.Key = "bot/send-2"
				if _, err := r.service.ToolSessionSend(ctx, followUp, SendArgs{ID: child.ID, Message: "Revise draft"}); err != nil {
					t.Fatal(err)
				}
				if err := r.service.Stop(ctx, "bot", childID, nil); err != nil {
					t.Fatal(err)
				}
				last = receipt(t, r, turnID(followUp.Key))
				if later := last; later.Reason.String != "stopped" {
					t.Fatalf("later receipt = %+v, want stopped", later)
				}
			}

			// Then the execution reflects the latest bound turn and its end time.
			state := tc.state
			if last.ID != sub.ID {
				state = "cancelled"
			}
			if row := getExecution(); row.TurnRequestID != last.ID || row.State != state || !row.EndedAt.Valid || row.EndedAt != last.SettledAt {
				t.Errorf("settled execution: turn=%q state=%q ended=%v, want %q %s %v", row.TurnRequestID, row.State, row.EndedAt, last.ID, state, last.SettledAt)
			}
			if after := countEntries(); after != before {
				t.Errorf("settlement or replay wrote %d Task ledger entries", after-before)
			}
			var results, wakes int
			err = r.conn.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE source = 'child' AND session_id = ?), count(*) FILTER (WHERE source = 'task') FROM submissions`, parent).Scan(&results, &wakes)
			if err != nil || results != tc.results || wakes != 1 {
				t.Fatalf("parent got %d child results and %d Task wakes, want %d and 1 (start only) (query: %v)", results, wakes, tc.results, err)
			}
		})
	}
}
