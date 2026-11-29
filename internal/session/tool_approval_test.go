package session

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

const allowEdit = "Allow notes_file once"

func notesCall(digest string, generation int64) ToolApproval {
	return ToolApproval{
		Tool: "notes_file", Digest: digest, Reason: "Check the ticket.", Arguments: `{"sourceId":"s1","title":"Ship"}`,
		Plugin: &ToolPlugin{Name: "notes", Digest: "package-1", Generation: generation, SourceID: "s1", SourceGeneration: 1},
	}
}

// webSession is a top-level Web Session with a live source input from the Owner.
func webSession(t *testing.T, r *nativeTest, source string) (int64, engine.TaskContext) {
	t.Helper()
	c, err := r.service.Create(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := r.service.execution(t.Context(), c.ID, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: source, SessionID: c.ID, Content: "file it", Attachments: "null", Origin: "web", Producer: ProducerUser, Kind: "message", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	return c.ID, engine.TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: source, RunInputIDs: []string{source}, Key: "bot/" + source + "-call"}
}

// ownerAnswer stores an answer with the receipt rules of enqueue, without a native run, so the
// answer input stays pending. It returns the context of a tool call in the run of the answer.
func ownerAnswer(t *testing.T, r *nativeTest, sessionID int64, r0 engine.TaskContext, questionID, id, origin, text string) engine.TaskContext {
	t.Helper()
	tx, err := r.conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := r.q.WithTx(tx)
	d, err := r.service.answerContent(t.Context(), q, "bot", sessionID, questionID, text, origin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: id, SessionID: sessionID, Content: d.Content, Attachments: "null", Origin: origin, Producer: ProducerUser, Kind: "message", CreatedAt: 2}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.AnswerQuestion(t.Context(), sqlc.AnswerQuestionParams{ID: questionID, BotID: "bot", SessionID: sessionID, SubmissionID: sql.NullString{String: id, Valid: true}, Outcome: d.Outcome}); err != nil || n != 1 {
		t.Fatalf("answer: %d %v", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return engine.TaskContext{BotID: "bot", ConversationID: r0.ConversationID, SourceRequestID: id, RunInputIDs: []string{id}, Key: "bot/" + id + "-call"}
}

func askTool(t *testing.T, r *nativeTest, c engine.TaskContext, call ToolApproval) (bool, string) {
	t.Helper()
	ok, reason, err := r.service.ToolApprove(t.Context(), c, call)
	if err != nil {
		t.Fatal(err)
	}
	return ok, reason
}

func currentQuestion(t *testing.T, r *nativeTest, sessionID int64) *Question {
	t.Helper()
	q, err := r.service.currentQuestion(t.Context(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestOwnerApprovalAllowsOneCallOfTheSameToolArgumentsAndPluginState(t *testing.T) {
	t.Parallel()
	// Given a Web Session whose call a policy asks about.
	r := startNative(t, "echo")
	sessionID, first := webSession(t, r, "source")
	call := notesCall("args-1", 7)
	if ok, reason := askTool(t, r, first, call); ok || !strings.Contains(reason, "asked the Owner") {
		t.Fatalf("an unapproved call: %v %q", ok, reason)
	}
	q := currentQuestion(t, r, sessionID)
	if q == nil || q.Action != toolAction || q.Options[0] != allowEdit || !strings.Contains(q.Text, `{"sourceId":"s1","title":"Ship"}`) || !strings.Contains(q.Text, "Check the ticket.") {
		t.Fatalf("question: %+v", q)
	}
	// A rerun of the same call after a restart gets the same Question.
	if ok, _ := askTool(t, r, first, call); ok {
		t.Fatal("a rerun of an unapproved call was allowed")
	}
	if again := currentQuestion(t, r, sessionID); again.ID != q.ID {
		t.Fatalf("a rerun asked again: %+v", again)
	}

	// When the Owner approves, the run of the answer may make the call once.
	retry := ownerAnswer(t, r, sessionID, first, q.ID, "answer", "web", allowEdit)
	// Then a call with other arguments or another plugin state is not approved. It asks again and
	// ends the old approval.
	changedArgs := retry
	changedArgs.Key = "bot/changed-args"
	if ok, _ := askTool(t, r, changedArgs, notesCall("args-2", 7)); ok {
		t.Fatal("an approval allowed other arguments")
	}
	if next := currentQuestion(t, r, sessionID); next == nil || next.ID == q.ID || next.Status != "open" {
		t.Fatalf("changed arguments must ask again: %+v", next)
	}

	// Given an approval of the call with the new arguments. When the plugin config changes before
	// the retry, the same arguments are not approved.
	next := currentQuestion(t, r, sessionID)
	retry = ownerAnswer(t, r, sessionID, first, next.ID, "answer-2", "web", allowEdit)
	changedConfig := retry
	changedConfig.Key = "bot/changed-config"
	if ok, _ := askTool(t, r, changedConfig, notesCall("args-2", 8)); ok {
		t.Fatal("an approval allowed a call with another plugin config")
	}

	// Given the Owner's approval of the call with the new plugin config. Then that call is allowed
	// once, also after a restart of that call, and the next call asks again.
	call = notesCall("args-2", 8)
	third := currentQuestion(t, r, sessionID)
	retry = ownerAnswer(t, r, sessionID, first, third.ID, "answer-3", "web", allowEdit)
	if ok, reason := askTool(t, r, retry, call); !ok {
		t.Fatalf("the approved call: %q", reason)
	}
	if ok, reason := askTool(t, r, retry, call); !ok {
		t.Fatalf("the same call after a restart: %q", reason)
	}
	second := retry
	second.Key = "bot/second-call"
	if ok, _ := askTool(t, r, second, call); ok {
		t.Fatal("one approval allowed two calls")
	}
	if fourth := currentQuestion(t, r, sessionID); fourth == nil || fourth.ID == third.ID || fourth.Status != "open" {
		t.Fatalf("a second call must ask again: %+v", fourth)
	}
	var approval string
	if err := r.conn.QueryRowContext(t.Context(), "SELECT approval FROM questions WHERE id = ?", third.ID).Scan(&approval); err != nil || !strings.Contains(approval, `"usedBy":"`+retry.Key+`"`) {
		t.Fatalf("the used approval: %s %v", approval, err)
	}
}

func TestOwnerApprovalDoesNotAllowCallsOfOtherSessionsOrSettledAnswers(t *testing.T) {
	t.Parallel()
	// Given Sessions A and B of one Bot, and an approved call in A.
	r := startNative(t, "echo")
	a, inA := webSession(t, r, "source-a")
	b, inB := webSession(t, r, "source-b")
	if a == b {
		t.Fatal("two Sessions are required")
	}
	call := notesCall("args-1", 1)
	askTool(t, r, inA, call)
	qa := currentQuestion(t, r, a)
	retryA := ownerAnswer(t, r, a, inA, qa.ID, "answer-a", "web", allowEdit)

	// When a run in B names the answer of A as its input, the call does not run, and B gets its own Question.
	borrowed := inB
	borrowed.RunInputIDs = []string{"source-b", "answer-a"}
	if ok, _ := askTool(t, r, borrowed, call); ok {
		t.Fatal("Session B used the approval of A")
	}
	if qb := currentQuestion(t, r, b); qb == nil || qb.ID == qa.ID {
		t.Fatalf("question of B: %+v", qb)
	}
	// And a call in A from a run without the answer does not use it.
	other := retryA
	other.SourceRequestID, other.RunInputIDs, other.Key = "source-a", []string{"source-a"}, "bot/old-run"
	if ok, _ := askTool(t, r, other, call); ok {
		t.Fatal("a run without the answer used the approval")
	}

	// When the answer input settles before the retry, the approval no longer allows the call.
	if err := r.service.settle(t.Context(), "answer-a", engine.Outcome{Status: "done", Answer: "ok"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := askTool(t, r, retryA, call); ok {
		t.Fatal("a settled answer allowed the call")
	}
}

func TestToolApprovalNeedsTheOwnersApproveAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, origin, text string }{
		{"deny option", "web", "Deny"},
		{"other words", "web", "Allow notes_file once, please"},
		{"task origin", "task", allowEdit},
		{"automation origin", "automation", allowEdit},
		{"channel peer without Owner rights", "test:peer", allowEdit},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a Question about a call.
			r := startNative(t, "echo")
			sessionID, first := webSession(t, r, "source")
			call := notesCall("args-1", 1)
			askTool(t, r, first, call)
			q := currentQuestion(t, r, sessionID)

			// When the answer is not the Owner's approve option, the call does not run.
			retry := ownerAnswer(t, r, sessionID, first, q.ID, "answer", c.origin, c.text)
			if ok, _ := askTool(t, r, retry, call); ok {
				t.Fatal("the call ran without the Owner's approval")
			}
		})
	}
}

func TestToolApprovalDeniesWhereTheSessionCannotAsk(t *testing.T) {
	t.Parallel()
	// Given a Session with an open ask_user Question, a child Session, and an Automation Session.
	r := startNative(t, "echo")
	open, inOpen := webSession(t, r, "source-open")
	if _, err := r.service.ToolAskUser(t.Context(), inOpen, AskUserArgs{Question: "Which one?", Options: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}
	child, inChild := webSession(t, r, "source-child")
	if _, err := r.conn.ExecContext(t.Context(), "UPDATE sessions SET parent_id = ? WHERE id = ?", open, child); err != nil {
		t.Fatal(err)
	}
	routine, inRoutine := webSession(t, r, "source-routine")
	if _, err := r.conn.ExecContext(t.Context(), "UPDATE sessions SET channel_key = 'automation:nightly' WHERE id = ?", routine); err != nil {
		t.Fatal(err)
	}

	// When a policy asks about a call there, the call does not run and no new Question opens.
	for name, c := range map[string]engine.TaskContext{"open question": withKey(inOpen, "bot/ask-2"), "child": inChild, "automation": inRoutine} {
		ok, reason := askTool(t, r, c, notesCall("args-1", 1))
		if ok || !strings.Contains(reason, "Nothing ran") {
			t.Fatalf("%s: %v %q", name, ok, reason)
		}
	}
	var n int
	if err := r.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM questions WHERE action = 'tool'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d tool Questions, %v", n, err)
	}
}

func withKey(c engine.TaskContext, key string) engine.TaskContext {
	c.Key = key
	return c
}
