package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/recally-io/dex/internal/app"
)

// acpTurnEnds is the hint that a turn-ending ACP tool adds to its result.
const acpTurnEnds = "Your turn ends now. Write no more text and call no more tools."

func requireAcpToolError(t *testing.T, client *mcp.ClientSession, name string, args map[string]any, want string) {
	t.Helper()
	result := callAcpTool(t, client, name, args)
	if text := acpMCPText(t, result); !result.IsError || !strings.Contains(text, want) {
		t.Fatalf("%s: error=%t text=%q, want an error containing %q", name, result.IsError, text, want)
	}
}

// acpSystemPrompt returns the Dex system prompt that the CLI received in its last session/resume.
func acpSystemPrompt(t *testing.T, project string) string {
	t.Helper()
	var wire struct {
		Params struct {
			SystemPrompt jsontext.Value `json:"systemPrompt"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(waitTaskFile(t, filepath.Join(project, "acp-mcp-resume"))), &wire); err != nil {
		t.Fatal(err)
	}
	return acpNativePromptText(t, wire.Params.SystemPrompt)
}

func exitAction(t *testing.T, d *dex, id string) string {
	t.Helper()
	var action string
	if err := sessionDB(t, d).QueryRowContext(t.Context(), "SELECT exit_action FROM submissions WHERE id = ?", id).Scan(&action); err != nil {
		t.Fatal(err)
	}
	return action
}

func TestUserAsksAndNotifiesThroughAcp(t *testing.T) {
	t.Parallel()
	// Given a Web ACP Session with a delivered channel notice in its Outbox.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)
	conn := sessionDB(t, d)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO outbox_messages (id, event_id, bot_id, session_id, kind, peer, body, status, created_at, delivered_at)
		VALUES ('fixture-notice', 'fixture-notice', 'default', ?, 'proactive', 'telegram:fixture', 'Delivered fixture notice', 'sent', 1, 1)`, id); err != nil {
		t.Fatal(err)
	}

	// When the CLI reads the GenUI catalog, sends a progress notice, and asks a question.
	first := d.send(t, id, "Ask me")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	prompt := acpSystemPrompt(t, project)
	for _, marker := range []string{"Use ask_user when you need the user to decide", "Recent messages already delivered", "Delivered fixture notice"} {
		if !strings.Contains(prompt, marker) {
			t.Errorf("ACP prompt does not contain %q", marker)
		}
	}
	if got := requireAcpToolText(t, client, "genui_catalog", nil); !strings.Contains(got, "```spec") {
		t.Fatalf("genui_catalog: %.200s", got)
	}
	requireAcpToolError(t, client, "automation_report", map[string]any{"outcome": "unchanged", "summary": "not an Automation"}, "only available during an Automation run")
	requireAcpToolError(t, client, "notify_user", map[string]any{"content": "Unpaired", "channel": "telegram:nobody"}, "not paired")
	if got := requireAcpToolText(t, client, "notify_user", map[string]any{"content": "Progress fixture", "final": false}); !strings.HasPrefix(got, "Queued via Outbox: ") || strings.Contains(got, acpTurnEnds) {
		t.Fatalf("progress notice: %s", got)
	}
	if got := requireAcpToolText(t, client, "ask_user", map[string]any{"question": "Which fixture?", "options": []string{"First", "Second"}}); !strings.HasSuffix(got, acpTurnEnds) || strings.Count(got, "Your turn ends now") != 1 {
		t.Fatalf("ask_user: %s", got)
	}
	requireAcpToolError(t, client, "ask_user", map[string]any{"question": "Another?", "options": []string{"Yes", "No"}}, "already open")
	// The fixture CLI still writes text after the tool calls.
	finishAcpMCP(t, release, d, first)

	// Then the question is open, and the input records ask_user as its exit.
	q := d.awaitQuestion(t, id, "open")
	if q.Text != "Which fixture?" {
		t.Fatalf("question: %+v", q)
	}
	if got := exitAction(t, d, first); got != "ask_user" {
		t.Fatalf("exit action after ask_user: %q", got)
	}

	// When the user answers and the CLI sends a final notice.
	if err := os.Remove(filepath.Join(project, "acp-mcp-resume")); err != nil {
		t.Fatal(err)
	}
	second := d.answer(t, id, q.ID, "First", http.StatusAccepted)
	client = connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	if got := requireAcpToolText(t, client, "notify_user", map[string]any{"content": "Final fixture"}); !strings.HasSuffix(got, acpTurnEnds) {
		t.Fatalf("final notice: %s", got)
	}
	finishAcpMCP(t, release, d, second)

	// Then the input records notify_user, so settlement sends no channel reply, and each notice is queued once.
	if got := exitAction(t, d, second); got != "notify_user" {
		t.Fatalf("exit action after final notify_user: %q", got)
	}
	for _, body := range []string{"Progress fixture", "Final fixture"} {
		if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE session_id = ? AND body = ?", id, body); n != 1 {
			t.Errorf("%d Outbox rows for %q, want 1", n, body)
		}
	}
}

func TestUserRequestsBotDeleteApprovalThroughAcp(t *testing.T) {
	t.Parallel()
	// Given a second Bot and a Web ACP Session.
	d := startDex(t, t.TempDir(), "")
	coder := d.createCoder(t)
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	id := newMachineACPSession(t, d, "", project)

	// When the CLI asks to delete the Bot.
	turn := d.send(t, id, "Delete Coder")
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	got := requireAcpToolText(t, client, "bot_delete", map[string]any{"bot": "Coder", "reason": "Not used any more"})
	if !strings.Contains(got, `"status":"pending_approval"`) || !strings.HasSuffix(got, acpTurnEnds) || strings.Count(got, "Your turn ends now") != 1 {
		t.Fatalf("bot_delete: %s", got)
	}
	requireAcpToolError(t, client, "bot_delete", map[string]any{"bot": "Coder", "reason": "Again"}, "already open")
	finishAcpMCP(t, release, d, turn)

	// Then the Owner gets one approval question, and the Bot stays until the Owner answers.
	var c struct {
		Question *botQuestion `json:"question"`
	}
	eventually(t, "delete question", func() (bool, any) {
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &c)
		return c.Question != nil && c.Question.Status == "open" && c.Question.Action != "", c.Question
	})
	if exitAction(t, d, turn) != "ask_user" {
		t.Fatal("bot_delete did not record the question as the exit")
	}
	d.must(t, http.MethodGet, "/api/bots/"+coder.ID, nil, nil)
}

func TestUserReportsAnAutomationOutcomeThroughAcp(t *testing.T) {
	t.Parallel()
	// Given an Automation that runs on the ACP CLI.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = acpProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "ACP report", "prompt": "Check the fixture", "cwd": project, "timeZone": "UTC", "session": "new", "enabled": true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"},
	}, &routine, http.StatusCreated)

	// When the run reports its outcome and tries to notify the user.
	run := d.runNow(t, routine.ID)
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	requireAcpToolError(t, client, "notify_user", map[string]any{"content": "Not allowed"}, "cannot notify the user")
	if got := requireAcpToolText(t, client, "automation_report", map[string]any{"outcome": "changed", "summary": "ACP fixture changed", "changeKey": "acp-fixture"}); got != "Automation report saved." {
		t.Fatalf("automation_report: %s", got)
	}
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}

	// Then the run keeps the report, and the CLI received the reporting instructions.
	if r := settledRoutine(t, d, routine.ID, run.ID); r.Outcome != "changed" || r.Summary != "ACP fixture changed" || r.ChangeKey != "acp-fixture" {
		t.Fatalf("run: %+v", r)
	}
	if got := waitTaskFile(t, filepath.Join(project, "acp-prompts")); !strings.Contains(got, "Automation reporting instructions") {
		t.Fatalf("ACP Automation prompt: %q", got)
	}
}

func TestUserChildReportsItsFinalResultOnceThroughAcp(t *testing.T) {
	t.Parallel()
	// Given a parent Session that delegates to an ACP child whose CLI writes no text after the report.
	d := startDex(t, t.TempDir(), "")
	answer := `      update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"'"$phase: $text"'"}}'`
	if !strings.Contains(acpSessionCLI, answer) {
		t.Fatal("the ACP fixture answer line changed")
	}
	registerAcpFixtureCLI(t, d, "fixture-cli", strings.Replace(acpSessionCLI, answer, `      case "$text" in *silent*) ;; *)`+"\n"+answer+` ;; esac`, 1))
	project := t.TempDir()
	release := holdAcpMCP(t, project)
	d.setModel(t, "tool")
	parent := d.mainSession(t)
	args := taskJSON(t, map[string]string{"title": "ACP child", "message": "Report back silent", "provider": acpProviderID, "modelId": "default", "cwd": project})
	turn := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", parent), map[string]string{"id": turn, "text": "session_new " + args}, nil, http.StatusAccepted)
	var child childRef
	if data, ok := strings.CutPrefix(waitAnswer(t, d, turn), "tool: "); !ok || json.Unmarshal([]byte(data), &child) != nil || child.ID == "" {
		t.Fatalf("session_new failed: %s", data)
	}

	// When the child sends a final report and ends its turn with no text.
	client := connectAcpMCP(t, awaitAcpMCP(t, project, "resume"))
	if got := requireAcpToolText(t, client, "session_report", map[string]any{"content": "Child final fixture"}); !strings.HasPrefix(got, "Reported to parent: ") || !strings.HasSuffix(got, acpTurnEnds) {
		t.Fatalf("session_report: %s", got)
	}
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	conn := sessionDB(t, d)
	childTurn := waitDoneChildTurns(t, conn, child.conversation(t), 1)[0]
	if childTurn.answer != "" {
		t.Fatalf("the silent CLI turn has an answer: %q", childTurn.answer)
	}

	// Then the parent gets the report as the only result of that child turn.
	waitQuiet(t, conn)
	rows := resultRows(t, conn, parent)
	if len(rows) != 1 || !strings.HasPrefix(rows[0].id, "report:") || !strings.Contains(rows[0].content, "Child final fixture") {
		t.Fatalf("parent results for child turn %s: %+v", childTurn.id, rows)
	}
}

func TestUserDreamReadsItsSourceThroughAcp(t *testing.T) {
	t.Parallel()
	// Given a Bot that dreams on the ACP CLI in its workspace.
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, DreamEvery: 300 * time.Millisecond})
	registerAcpProvider(t, d)
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	release := holdAcpMCP(t, workspace)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = acpProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)

	// When a user message settles on a native model and the next Dream starts.
	id := d.newSession(t).ID
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": "faux", "modelId": "echo"}, nil)
	message := d.send(t, id, "Dream source fixture")
	waitAnswer(t, d, message)
	client := connectAcpMCP(t, awaitAcpMCP(t, workspace, "resume"))

	// Then the Dream reads the original message, and an unrelated message stays hidden.
	got := requireAcpToolText(t, client, "memory_source_read", map[string]any{"messageId": message, "field": "user", "offset": 0})
	var page struct {
		Text    string `json:"text"`
		HasMore bool   `json:"hasMore"`
	}
	if err := json.Unmarshal([]byte(got), &page); err != nil || page.Text != "Dream source fixture" || page.HasMore {
		t.Fatalf("memory_source_read: %s (%v)", got, err)
	}
	requireAcpToolError(t, client, "memory_source_read", map[string]any{"messageId": "missing", "field": "user", "offset": 0}, "memory source is unavailable")
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	waitQuiet(t, sessionDB(t, d))
}
