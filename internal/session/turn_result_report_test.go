package session

import (
	"database/sql"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// reportedTurn is a delegated child turn whose engine ids are faked: the handler only looks the
// session up by execution, so no run starts and the test drives the settlement itself.
type reportedTurn struct {
	r      *nativeTest
	parent int64
	child  int64
	turn   string
}

func newReportedTurn(t *testing.T) *reportedTurn {
	t.Helper()
	ctx := t.Context()
	r := startNative(t, "echo")
	parent, err := r.service.Main(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, "UPDATE sessions SET execution_id = 101 WHERE id = ?", parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "delegation", SessionID: parent.ID, Content: "Delegate the check.", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	call := engine.TaskContext{BotID: "bot", ConversationID: 101, SourceRequestID: "delegation", Key: "bot/delegation"}
	if _, err := r.service.ToolSessionNew(ctx, call, NewArgs{Title: "Child", Message: "Check the thing."}); err != nil {
		t.Fatal(err)
	}
	turn := turnID(call.Key)
	var child int64
	if err := r.conn.QueryRowContext(ctx, "SELECT session_id FROM submissions WHERE id = ?", turn).Scan(&child); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, "UPDATE sessions SET execution_id = 202 WHERE id = ?", child); err != nil {
		t.Fatal(err)
	}
	return &reportedTurn{r: r, parent: parent.ID, child: child, turn: turn}
}

func (rt *reportedTurn) report(t *testing.T, final *bool, runInputs ...string) {
	t.Helper()
	call := engine.TaskContext{BotID: "bot", ConversationID: 202, SourceRequestID: rt.turn, Key: "bot/report", RunInputIDs: runInputs}
	if _, err := rt.r.service.ToolReportParent(t.Context(), call, ReportParentArgs{Content: "The check passed.", Final: final}); err != nil {
		t.Fatal(err)
	}
}

func (rt *reportedTurn) flagged(t *testing.T, id string) int64 {
	t.Helper()
	var flagged int64
	if err := rt.r.conn.QueryRowContext(t.Context(), "SELECT reported_final FROM submissions WHERE id = ?", id).Scan(&flagged); err != nil {
		t.Fatal(err)
	}
	return flagged
}

func (rt *reportedTurn) settle(t *testing.T, id string, event engine.Outcome) {
	t.Helper()
	if event.AnswerID == 0 {
		event.AnswerID = 55
	}
	if _, err := rt.r.service.settleInput(t.Context(), id, event); err != nil {
		t.Fatal(err)
	}
}

// inputs returns the inputs the parent holds for this child: the report and, when a settlement
// sent one, its result. Reports sort before results by ID.
func (rt *reportedTurn) inputs(t *testing.T) []string {
	t.Helper()
	rows, err := rt.r.conn.QueryContext(t.Context(), "SELECT id FROM submissions WHERE session_id = ? AND result_child_id = ? ORDER BY id", rt.parent, rt.child)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// A final report ends the child turn and already carried its outcome to the parent. Settling that
// turn must not queue a second input that repeats the report.
func TestFinalReportReplacesEmptySettlementResult(t *testing.T) {
	t.Parallel()
	no := false
	for _, tc := range []struct {
		name     string
		final    *bool
		event    engine.Outcome
		wantSent bool
	}{
		{name: "final report", final: nil, event: engine.Outcome{Status: "done"}},
		// The run holds the text beside the reporting tool call, not an answer of its own.
		{name: "final report with text beside it", final: nil, event: engine.Outcome{Status: "done", Answer: "I will report now."}},
		// A progress report leaves the turn running, so its settlement still sends the result.
		{name: "progress report", final: &no, event: engine.Outcome{Status: "done"}, wantSent: true},
		// The report did not cover a failure: the parent still learns the run was interrupted.
		{name: "interrupted settlement", final: nil, event: engine.Outcome{Status: "unanswered", Reason: "interrupted"}, wantSent: true},
		{name: "unknown CLI outcome without a disconnect", event: engine.Outcome{Status: "unanswered", Reason: engine.CLIUnknownOutcome}, wantSent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newReportedTurn(t)
			rt.report(t, tc.final)
			want := int64(1)
			if tc.final != nil && !*tc.final {
				want = 0
			}
			if flagged := rt.flagged(t, rt.turn); flagged != want {
				t.Fatalf("reported_final = %d, want %d", flagged, want)
			}
			rt.settle(t, rt.turn, tc.event)
			got := rt.inputs(t)
			if len(got) == 0 || got[0] != "report:bot/report" {
				t.Fatalf("parent holds %v, want the report", got)
			}
			if sent := len(got) > 1; sent != tc.wantSent {
				t.Fatalf("parent holds %v, settlement result sent = %t, want %t", got, sent, tc.wantSent)
			}
			if tc.wantSent && got[1] != "result:"+rt.turn {
				t.Fatalf("parent holds %v, want result:%s", got, rt.turn)
			}
		})
	}
}

// A steered input joins a run that an earlier input started. The final report ends the whole run,
// so every input that run settles carries the report instead of a result of its own.
func TestFinalReportCoversASteeredInput(t *testing.T) {
	t.Parallel()
	rt := newReportedTurn(t)
	// A steered input is a parent turn: it carries the parent request that sent it.
	if _, err := rt.r.q.CreateParentTurn(t.Context(), sqlc.CreateParentTurnParams{
		ID: "steered", SessionID: rt.child, Content: "Also check the other thing.", WhenBusy: "steer",
		ParentRequestID: sql.NullString{String: "delegation", Valid: true}, CreatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
	rt.report(t, nil, rt.turn, "steered")
	for _, id := range []string{rt.turn, "steered"} {
		if flagged := rt.flagged(t, id); flagged != 1 {
			t.Fatalf("reported_final of %s = %d, want 1", id, flagged)
		}
	}
	rt.settle(t, rt.turn, engine.Outcome{Status: "done"})
	rt.settle(t, "steered", engine.Outcome{Status: "done"})
	if got := rt.inputs(t); len(got) != 1 || got[0] != "report:bot/report" {
		t.Fatalf("parent holds %v, want only the report", got)
	}
}
