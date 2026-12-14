package session

import (
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// A final report ends the child turn and already carried its outcome to the parent. Settling that
// turn must not queue a second input that repeats the report with no text of its own.
func TestFinalReportReplacesEmptySettlementResult(t *testing.T) {
	t.Parallel()
	no := false
	for _, tc := range []struct {
		name   string
		final  *bool
		answer string
		want   int
	}{
		{name: "final report", final: nil, want: 1},
		{name: "progress report", final: &no, answer: "Done.", want: 2},
		{name: "final report with its own answer", final: nil, answer: "Done.", want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := startNative(t, "echo")
			parent, err := r.service.Main(t.Context(), "bot")
			if err != nil {
				t.Fatal(err)
			}
			// The engine stays out of the way: the ids only satisfy the lookups of the tool handler.
			if _, err := r.conn.ExecContext(t.Context(), "UPDATE sessions SET execution_id = 101 WHERE id = ?", parent.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
				ID: "delegation", SessionID: parent.ID, Content: "Delegate the check.", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1,
			}); err != nil {
				t.Fatal(err)
			}
			call := engine.TaskContext{BotID: "bot", ConversationID: 101, SourceRequestID: "delegation", Key: "bot/delegation"}
			if _, err := r.service.ToolSessionNew(t.Context(), call, NewArgs{Title: "Child", Message: "Check the thing."}); err != nil {
				t.Fatal(err)
			}
			turn := turnID(call.Key)
			var childID int64
			if err := r.conn.QueryRowContext(t.Context(), "SELECT session_id FROM submissions WHERE id = ?", turn).Scan(&childID); err != nil {
				t.Fatal(err)
			}
			if _, err := r.conn.ExecContext(t.Context(), "UPDATE sessions SET execution_id = 202 WHERE id = ?", childID); err != nil {
				t.Fatal(err)
			}
			report := engine.TaskContext{BotID: "bot", ConversationID: 202, SourceRequestID: turn, Key: "bot/report"}
			if _, err := r.service.ToolReportParent(t.Context(), report, ReportParentArgs{Content: "The check passed.", Final: tc.final}); err != nil {
				t.Fatal(err)
			}
			var flagged int64
			if err := r.conn.QueryRowContext(t.Context(), "SELECT reported_final FROM submissions WHERE id = ?", turn).Scan(&flagged); err != nil {
				t.Fatal(err)
			}
			if want := boolInt(tc.final == nil); flagged != want {
				t.Fatalf("reported_final = %d, want %d", flagged, want)
			}
			if _, err := r.service.settleInput(t.Context(), turn, engine.Outcome{Status: "done", Answer: tc.answer, AnswerID: 55}); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := r.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'child' AND result_child_id = ?", parent.ID, childID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != tc.want {
				t.Fatalf("parent holds %d child inputs, want %d", count, tc.want)
			}
		})
	}
}
