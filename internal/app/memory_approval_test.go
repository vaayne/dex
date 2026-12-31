package app_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserApprovesSharedMemory(t *testing.T) {
	t.Parallel()
	// Given a native Session with no published Bot summary.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	path := filepath.Join(d.dataDir(t), "memory", "agents", ".project-shared", "bot-default.md")
	// When the model asks to write a summary.
	id := d.newSessionWithMessage(t, `memory_write {"scope":"bot_summary","path":"SUMMARY.md","content":"  short  answers\n"}`)
	d.awaitIdle(t, id)
	// Then only the Owner can commit the proposed text.
	if data, err := os.ReadFile(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("before approval: %q, %v", data, err)
	}
	q := d.awaitQuestion(t, id, "open")
	if q.Action != "share_memory" || !strings.HasSuffix(q.Text, `" \u0020short \u0020answers\n"`) {
		t.Fatalf("inexact approval preview: %+v", q)
	}
	var board api.BoardAttention
	d.must(t, "GET", "/api/board/attention", nil, &board)
	found := false
	for _, row := range board.Sessions {
		if row.Question != nil && row.Question.Id == q.ID {
			found = true
			if len(row.Question.Options) != 0 || !strings.Contains(row.Question.Text, "Open the Session") {
				t.Fatalf("compact view offered approval without a full preview: %+v", row.Question)
			}
		}
	}
	if !found {
		t.Fatal("missing summary question on Board")
	}
	d.setModel(t, "echo")
	// If result reporting fails after the rename, recovery must not retry the write.
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), `CREATE TRIGGER reject_report BEFORE UPDATE OF outcome ON questions WHEN OLD.status='answered' BEGIN SELECT RAISE(ABORT,'report failure'); END`); err != nil {
		t.Fatal(err)
	}
	receipt := d.answer(t, id, q.ID, q.Options[0], 202)
	checkSummaryFile(t, path, "  short  answers\n")
	if outcome := questionOutcome(t, conn, q.ID); !strings.Contains(outcome, "unconfirmed") {
		t.Fatal(outcome)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d.must(t, "POST", fmt.Sprintf("/api/bots/default/sessions/%d/messages", id), map[string]string{"id": receipt, "text": q.Options[0], "answersQuestionId": q.ID}, nil, 202)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("duplicate receipt republished a removed summary")
	}
}

func checkSummaryFile(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Fatalf("shared summary: %q, %v, want %q", data, err, want)
	}
}

func TestUserReviewsFinalSummaryBeforeEachChange(t *testing.T) {
	t.Parallel()
	// Given a published summary in each scope.
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	for _, tc := range []struct{ scope, file, audience string }{
		{"global_summary", "global.md", "all Projects across all Bots"},
		{"bot_summary", "bot-default.md", "all Projects using Bot default"},
	} {
		path := filepath.Join(d.dataDir(t), "memory", "agents", ".project-shared", tc.file)
		before := "original"
		writeFile(t, path, before)
		for _, step := range []struct{ tool, fields, after string }{
			{"memory_write", `"content":"first\nsecond"`, "first\nsecond"},
			{"memory_edit", `"edits":[{"oldText":"first","newText":"edited"}]`, "edited\nsecond"},
			{"memory_write", `"content":""`, ""},
		} {
			// When a single native call proposes a replacement, edit or clear.
			d.setModel(t, "tool")
			id := d.newSession(t).ID
			turn := d.send(t, id, fmt.Sprintf(`%s {"scope":%q,"path":"SUMMARY.md",%s}`, step.tool, tc.scope, step.fields))
			q := d.awaitQuestion(t, id, "open")
			d.awaitIdle(t, id)
			if exitAction(t, d, turn) != "ask_user" || !strings.Contains(q.Text, tc.scope+" SUMMARY.md for "+tc.audience) || !strings.HasSuffix(q.Text, strconv.Quote(step.after)) || (step.after == "" && !strings.HasPrefix(q.Text, "Clear ")) {
				t.Fatalf("approval preview: %+v", q)
			}
			checkSummaryFile(t, path, before)
			// Then the approved bytes replace the old version and the decision is final.
			d.setModel(t, "echo")
			receipt := d.answer(t, id, q.ID, q.Options[0], 202)
			checkSummaryFile(t, path, step.after)
			if outcome := questionOutcome(t, conn, q.ID); !strings.Contains(outcome, "Shared memory updated") {
				t.Fatal(outcome)
			}
			d.must(t, "POST", withdrawPath(id, receipt), nil, nil, 409)
			d.answer(t, id, q.ID, q.Options[0], 409)
			before = step.after
		}
	}
}

func TestUserCannotReuseSummaryApproval(t *testing.T) {
	t.Parallel()
	// Given an existing Global summary and a request from a real Session.
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	path := filepath.Join(d.dataDir(t), "memory", "agents", ".project-shared", "global.md")
	writeFile(t, path, "old")
	const request = `memory_write {"scope":"global_summary","path":"SUMMARY.md","content":"new preference"}`
	ask := func() (int64, *questionView) {
		t.Helper()
		d.setModel(t, "tool")
		id := d.newSessionWithMessage(t, request)
		q := d.awaitQuestion(t, id, "open")
		d.awaitIdle(t, id)
		d.setModel(t, "echo")
		return id, q
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// When the Owner refuses or stops a question, a late approval cannot publish it.
	id, q := ask()
	receipt := d.answer(t, id, q.ID, "Cancel", 202)
	if !strings.Contains(questionOutcome(t, conn, q.ID), "Not approved") {
		t.Fatal("missing refusal")
	}
	d.must(t, "POST", withdrawPath(id, receipt), nil, nil, 409)
	d.answer(t, id, q.ID, q.Options[0], 409)
	id, q = ask()
	d.must(t, "POST", fmt.Sprintf("/api/bots/default/sessions/%d/abort", id), nil, nil)
	d.answer(t, id, q.ID, q.Options[0], 409)
	checkSummaryFile(t, path, "old")

	// Then a stale, expired or changed proposal cannot overwrite a more recent decision.
	id, q = ask()
	exec("UPDATE questions SET created_at=1 WHERE id=?", q.ID)
	d.answer(t, id, q.ID, q.Options[0], 202)
	if !strings.Contains(questionOutcome(t, conn, q.ID), "expired") {
		t.Fatal("expired approval accepted")
	}
	checkSummaryFile(t, path, "old")
	id, q = ask()
	exec("UPDATE questions SET approval=json_set(approval,'$.change.text','different') WHERE id=?", q.ID)
	d.answer(t, id, q.ID, q.Options[0], 202)
	checkSummaryFile(t, path, "old")
	id, q = ask()
	writeFile(t, path, "concurrent")
	receipt = d.answer(t, id, q.ID, q.Options[0], 202)
	if !strings.Contains(questionOutcome(t, conn, q.ID), "could not be updated") {
		t.Fatal("missing conflict outcome")
	}
	checkSummaryFile(t, path, "concurrent")
	writeFile(t, path, "old")
	d.must(t, "POST", fmt.Sprintf("/api/bots/default/sessions/%d/messages", id), map[string]string{"id": receipt, "text": q.Options[0], "answersQuestionId": q.ID}, nil, 202)
	checkSummaryFile(t, path, "old")

	// A failed receipt transaction cannot change the file or consume the question.
	id, q = ask()
	exec(`CREATE TRIGGER reject_approval AFTER UPDATE OF status ON questions WHEN NEW.status='answered' BEGIN SELECT RAISE(ABORT,'receipt failure'); END`)
	d.answer(t, id, q.ID, q.Options[0], 500)
	exec("DROP TRIGGER reject_approval")
	checkSummaryFile(t, path, "old")
	if questionStatus(t, conn, q.ID) != "open" {
		t.Fatal("receipt did not roll back")
	}
	// Even a previously safe proposal must pass the current Vault check.
	saveVault(t, d, "default", "dex", "PRIVATE", "new preference")
	d.answer(t, id, q.ID, q.Options[0], 202)
	checkSummaryFile(t, path, "old")
	if !strings.Contains(questionOutcome(t, conn, q.ID), "could not be updated") {
		t.Fatal("missing Vault refusal")
	}
}

func TestUserApprovesSummaryThroughCLI(t *testing.T) {
	t.Parallel()
	// Given a CLI Session and a Bot summary with a safe initial value.
	d := startDex(t, t.TempDir(), "")
	saveVault(t, d, "default", "dex", "PRIVATE", "known fixture value")
	registerCLIProvider(t, d)
	workdir := t.TempDir()
	release := holdCLIMCP(t, workdir)
	id := newMachineCLISession(t, d, "", workdir)
	path := filepath.Join(d.dataDir(t), "memory", "agents", ".project-shared", "bot-default.md")
	writeFile(t, path, "pass word")
	turn := d.send(t, id, "Share a preference")
	client := connectCLIMCP(t, awaitCLIMCP(t, workdir))
	// When a proposal is unsafe or cannot be previewed, no question is created.
	for _, content := range []string{"known fixture value", strings.Repeat("word ", 200)} {
		if !callCLITool(t, client, "memory_write", map[string]any{"scope": "bot_summary", "path": "SUMMARY.md", "content": content}).IsError {
			t.Fatal("unsafe or clipped proposal")
		}
	}
	edit := func(old, next string) map[string]any {
		return map[string]any{"scope": "bot_summary", "path": "SUMMARY.md", "edits": []map[string]string{{"oldText": old, "newText": next}}}
	}
	requireCLIToolError(t, client, "memory_edit", edit(" ", ""), "plain text")
	script := `return await tools.memory_write({scope:"bot_summary",path:"SUMMARY.md",content:"from script"});`
	if result := callCLIMeta(t, client, "codemode", map[string]any{"code": script}); !result.IsError || !strings.Contains(cliMCPText(t, result), "call_tool directly") {
		t.Fatalf("script requested approval: %+v", result)
	}
	if q := d.question(t, id); q != nil {
		t.Fatalf("unexpected question: %+v", q)
	}
	// Then a safe edit ends the turn and waits for a decision from the Owner.
	got := requireCLIToolText(t, client, "memory_edit", edit("word", "notes"))
	if !strings.Contains(got, `"status":"pending_approval"`) || !strings.HasSuffix(got, cliTurnEnds) {
		t.Fatal(got)
	}
	finishCLIMCP(t, release, d, turn)
	q := d.awaitQuestion(t, id, "open")
	if !strings.Contains(q.Text, `"pass notes"`) || exitAction(t, d, turn) != "ask_user" {
		t.Fatal(q)
	}
	checkSummaryFile(t, path, "pass word")
	answer := d.answer(t, id, q.ID, q.Options[0], 202)
	checkSummaryFile(t, path, "pass notes")
	finishCLIMCP(t, release, d, answer)
}
