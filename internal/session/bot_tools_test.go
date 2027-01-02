package session

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const approve = "Delete Coder"

// deleteFixture is a caller bot with a Main input from a person, and a second bot "coder".
func deleteFixture(t *testing.T) (*nativeTest, int64, engine.TaskContext) {
	t.Helper()
	r := startNative(t, "echo")
	if err := r.q.CreateBotIfMissing(t.Context(), sqlc.CreateBotIfMissingParams{ID: "coder", Name: "Coder", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.CreateBotIfMissing(t.Context(), sqlc.CreateBotIfMissingParams{ID: "default", Name: "Dex", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	sessionID, source := taskParent(t, r)
	return r, sessionID, source
}

func isDeleted(t *testing.T, r *nativeTest, id string) bool {
	t.Helper()
	_, err := r.q.GetBot(t.Context(), id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return errors.Is(err, sql.ErrNoRows)
}

func askDelete(t *testing.T, r *nativeTest, source engine.TaskContext) QuestionInfo {
	t.Helper()
	q, err := r.service.ToolAskDelete(t.Context(), source, "coder", "Coder", "It has no work left")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// answer sends an answer through the receipt path with the given origin.
func answer(t *testing.T, r *nativeTest, questionID, origin, text string) error {
	t.Helper()
	_, err := r.service.enqueue(t.Context(), "bot", MainKey, "", db.SourceUser, origin, Message{ID: "answer-" + origin + "-" + text, Content: text, AnswersQuestion: questionID}, false)
	return err
}

func TestUserApprovalDeletesBotBeforeTheModelReadsTheAnswer(t *testing.T) {
	t.Parallel()
	// Given a question that asks to delete a bot, and the bot is still active.
	r, _, source := deleteFixture(t)
	q := askDelete(t, r, source)
	if len(q.Options) != 2 || q.Options[0] != approve || q.Options[1] != "Cancel" || isDeleted(t, r, "coder") {
		t.Fatalf("question %+v, deleted=%v", q, isDeleted(t, r, "coder"))
	}

	// When the owner picks the approve option in the web card.
	if err := answer(t, r, q.ID, "web", approve); err != nil {
		t.Fatal(err)
	}

	// Then the bot is deleted, and the input that the model reads names the outcome.
	if !isDeleted(t, r, "coder") {
		t.Fatal("the bot is not deleted")
	}
	row, err := r.q.GetQuestion(t.Context(), q.ID)
	if err != nil || row.Outcome.String != `dex: Approved. Bot "Coder" (coder) is permanently deleted; private resource cleanup is running.` {
		t.Fatalf("question %+v %v", row, err)
	}
	sub, err := r.q.GetSubmission(t.Context(), row.AnswerSubmissionID.String)
	if err != nil || !strings.HasSuffix(sub.Content, "\n\n"+row.Outcome.String) || !strings.Contains(sub.Content, "\n"+approve+"\n") {
		t.Fatalf("content %q %v", sub.Content, err)
	}
	// The card shows the owner's words without the outcome line.
	view, err := r.service.questionView(t.Context(), row)
	if err != nil || view.Answer != approve {
		t.Fatalf("view %+v %v", view, err)
	}
}

func TestOwnerAnswersThatDoNotApproveLeaveTheBotActive(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, origin, text string }{
		{"cancel option", "web", "Cancel"},
		{"different case", "web", "delete coder"},
		{"extra words", "web", "Delete Coder please"},
		{"task origin", "task", approve},
		{"automation origin", "automation", approve},
		{"dream origin", "dream", approve},
		{"unknown origin", "unknown", approve},
		{"empty origin", "", approve},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given an open question that asks to delete a bot.
			r, _, source := deleteFixture(t)
			q := askDelete(t, r, source)

			// When the answer does not equal the approve option, or it is not from a person.
			if err := answer(t, r, q.ID, c.origin, c.text); err != nil {
				t.Fatal(err)
			}

			// Then the bot stays active, and the model reads "not approved".
			if isDeleted(t, r, "coder") {
				t.Fatal("the bot was deleted")
			}
			row, err := r.q.GetQuestion(t.Context(), q.ID)
			if err != nil || row.Outcome.String != `dex: Not approved. Bot (coder) is not deleted.` {
				t.Fatalf("question %+v %v", row, err)
			}
		})
	}
}

func TestUserPlainQuestionWithTheSameWordsDeletesNothing(t *testing.T) {
	t.Parallel()
	// Given ask_user with the text and options of a delete question.
	r, _, source := deleteFixture(t)
	q, err := r.service.ToolAskUser(t.Context(), source, AskUserArgs{Question: `Delete Bot "Coder"?`, Options: []string{approve, "Cancel"}})
	if err != nil {
		t.Fatal(err)
	}

	// When the owner picks "Delete Coder", then the answer is plain text and control acts on nothing.
	if err := answer(t, r, q.ID, "web", approve); err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetQuestion(t.Context(), q.ID)
	if err != nil || row.Action.Valid || row.Outcome.Valid || isDeleted(t, r, "coder") {
		t.Fatalf("question %+v %v deleted=%v", row, err, isDeleted(t, r, "coder"))
	}
}

func TestUserDeleteToolReplayNeverDeletes(t *testing.T) {
	t.Parallel()
	// Given a saved delete question.
	r, _, source := deleteFixture(t)
	first := askDelete(t, r, source)

	// When PiG replays the call, also with another bot, then it gets the same question and nothing is deleted.
	replay, err := r.service.ToolAskDelete(t.Context(), source, "default", "Dex", "another reason")
	if err != nil || replay.ID != first.ID || replay.Text != first.Text {
		t.Fatalf("replay %+v %v", replay, err)
	}
	if isDeleted(t, r, "coder") || isDeleted(t, r, "default") {
		t.Fatal("a replay deleted a bot")
	}

	// When the owner approves, then a later replay still changes nothing more.
	if err := answer(t, r, first.ID, "web", approve); err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.ToolAskDelete(t.Context(), source, "coder", "Coder", "again"); err != nil {
		t.Fatalf("replay after approval: %v", err)
	}
	var questions int
	if err := r.conn.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM questions").Scan(&questions); err != nil || questions != 1 {
		t.Fatalf("questions %d %v", questions, err)
	}
	if isDeleted(t, r, "default") {
		t.Fatal("the default bot is deleted")
	}
}

func TestUserCannotDeleteDefaultSelfAndBusyBots(t *testing.T) {
	t.Parallel()
	r, _, source := deleteFixture(t)
	ask := func(key, id string) error {
		source.Key = key
		_, err := r.service.ToolAskDelete(t.Context(), source, id, id, "reason")
		return err
	}

	// Given the default bot, the caller itself, and a missing bot, then the tool refuses to ask.
	if err := ask("bot/default", "default"); !errors.Is(err, db.ErrDefaultBot) {
		t.Fatalf("default: %v", err)
	}
	if err := ask("bot/coordinator", "coordinator"); !errors.Is(err, db.ErrDefaultBot) {
		t.Fatalf("coordinator: %v", err)
	}
	if err := ask("bot/self", "bot"); !errors.Is(err, ErrQuestionInvalid) {
		t.Fatalf("self: %v", err)
	}
	if err := ask("bot/missing", "nobody"); !errors.Is(err, db.ErrBotMissing) {
		t.Fatalf("missing: %v", err)
	}

	// Given a bot with a pending input in any conversation, then the tool refuses to ask.
	busySession, err := r.q.EnsureSession(t.Context(), sqlc.EnsureSessionParams{BotID: "coder", ChannelKey: "chat:busy", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "busy-input", SessionID: busySession.ID, Content: "work", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := ask("bot/busy", "coder"); !errors.Is(err, db.ErrBotBusy) {
		t.Fatalf("busy: %v", err)
	}
	if isDeleted(t, r, "coder") {
		t.Fatal("a busy bot was deleted")
	}
}

func TestUserCannotDeleteBotThatBecameBusyAfterQuestion(t *testing.T) {
	t.Parallel()
	// Given an open question for an idle bot.
	r, _, source := deleteFixture(t)
	q := askDelete(t, r, source)

	// When the bot gets a running input before the owner approves.
	busySession, err := r.q.EnsureSession(t.Context(), sqlc.EnsureSessionParams{BotID: "coder", ChannelKey: "chat:busy", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "busy-input", SessionID: busySession.ID, Content: "work", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := answer(t, r, q.ID, "web", approve); err != nil {
		t.Fatal(err)
	}

	// Then the answer is stored, the bot stays active, and the model reads why.
	row, err := r.q.GetQuestion(t.Context(), q.ID)
	want := `dex: Approved, but Bot (coder) is not deleted: ` + db.ErrBotBusy.Error() + "."
	if err != nil || row.Outcome.String != want || isDeleted(t, r, "coder") {
		t.Fatalf("outcome %q err=%v deleted=%v", row.Outcome.String, err, isDeleted(t, r, "coder"))
	}
}

func TestDecidedActionAnswerCannotBeWithdrawnOrReopened(t *testing.T) {
	t.Parallel()
	// Given an approved answer that deleted a bot.
	r, sessionID, source := deleteFixture(t)
	q := askDelete(t, r, source)
	if err := answer(t, r, q.ID, "web", approve); err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetQuestion(t.Context(), q.ID)
	if err != nil {
		t.Fatal(err)
	}

	// When the answer is withdrawn, then Withdraw refuses, because the decision ran.
	if _, err := r.service.Withdraw(t.Context(), "bot", sessionID, row.AnswerSubmissionID.String); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("withdraw: %v", err)
	}

	// When a failed run reopens its question, then a decided action question closes instead of opening again.
	if err := reopenQuestion(t.Context(), r.q, row.AnswerSubmissionID.String); err != nil {
		t.Fatal(err)
	}
	row, err = r.q.GetQuestion(t.Context(), q.ID)
	if err != nil || row.Status != "consumed" {
		t.Fatalf("status %q %v", row.Status, err)
	}
}

func TestBotToolCallerNeedsAPersonInMainOrASession(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	main, err := r.service.Main(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	inputs := pairedToolInputs(t, r, main.ID)
	type conversation struct {
		key, origin, owner string
		change             bool
		want               bool
	}
	var next int64 = 1000
	for _, c := range []conversation{
		{"main", "web", "", true, true},
		{"chat:one", "telegram:7", "", true, true},
		{"chat:unrelated", "telegram:7", "", true, false},
		{"chat:two", "feishu:ou_1", "", true, true},
		{"chat:three", "wechat:wx", "", true, true},
		{"main", "task", "", true, false},
		{"main", "automation", "", true, false},
		{"main", "dream", "", true, false},
		{"main", "unknown", "", true, false},
		{"chat:automation-run", "", "automation", true, false},
		{"chat:dream-one", "", "dream", true, false},
		// Reading is allowed in any non-dream session.
		{"main", "task", "", false, true},
		{"chat:automation-run", "", "automation", false, true},
		{"chat:dream-one", "", "dream", false, false},
	} {
		next++
		t.Run(fmt.Sprintf("%s %s owner=%s change=%v", c.key, c.origin, c.owner, c.change), func(t *testing.T) {
			// Channel answers may reach a child of the bound Main, never an unrelated Session.
			var conv sqlc.Session
			var err error
			if inputs[c.origin] != "" && c.key != "chat:unrelated" {
				conv, err = r.q.CreateRelatedSession(t.Context(), sqlc.CreateRelatedSessionParams{
					BotID: "bot", ChannelKey: c.key, CreatedAt: 1, ParentID: sql.NullInt64{Int64: main.ID, Valid: true},
				})
			} else {
				conv, err = r.q.EnsureSession(t.Context(), sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: c.key, CreatedAt: 1})
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.conn.ExecContext(t.Context(), "UPDATE sessions SET execution_id = ? WHERE id = ?", next, conv.ID); err != nil {
				t.Fatal(err)
			}
			id := fmt.Sprintf("input-%d", next)
			source := db.SourceUser
			switch c.owner {
			case "dream":
				source = db.SourceDream
			case "automation":
				source = db.SourceAutomation
				autoID := fmt.Sprintf("auto-%d", next)
				if _, err := r.conn.ExecContext(t.Context(), "INSERT INTO automations (id,bot_id,name,prompt,schedule,time_zone,session,enabled,created_at,updated_at) VALUES (?,'bot','fixture','p','{}','UTC','reuse',1,1,1)", autoID); err != nil {
					t.Fatal(err)
				}
				if _, err := r.conn.ExecContext(t.Context(), "INSERT INTO automation_runs (id,automation_id,status,created_at,session_id) VALUES (?,?,'started',1,?)", id, autoID, conv.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: id, SessionID: conv.ID, Content: "x", Attachments: "null", Origin: c.origin, ChannelContext: inputs[c.origin], Source: source, CreatedAt: 1}); err != nil {
				t.Fatal(err)
			}
			err = r.service.ToolBotCaller(t.Context(), engine.TaskContext{BotID: "bot", ConversationID: next, SourceRequestID: id}, c.change)
			if (err == nil) != c.want || (err != nil && !errors.Is(err, errBotCaller)) {
				t.Fatalf("err=%v want allowed=%v", err, c.want)
			}
		})
	}
}

// A child session has a Session key, so only its stored parent tells it from a Session.
func TestUserCanManageBotsFromAChildButDelegatedInputCannot(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	_, source := taskParent(t, r)
	child, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "Child", Message: "work"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	row, err := r.q.GetSession(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(row.ChannelKey, sessionPrefix) || !row.ParentID.Valid {
		t.Fatalf("child: key %q, parent %v", row.ChannelKey, row.ParentID)
	}
	if _, err := r.conn.ExecContext(t.Context(), "UPDATE sessions SET execution_id = 7000 WHERE id = ?", row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "child-followup", SessionID: row.ID, Content: "change a bot", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	caller := engine.TaskContext{BotID: "bot", ConversationID: 7000, SourceRequestID: turnID(source.Key)}
	if err := r.service.ToolBotCaller(t.Context(), caller, false); err != nil {
		t.Fatalf("read from delegated input: %v", err)
	}
	if err := r.service.ToolBotCaller(t.Context(), caller, true); !errors.Is(err, errBotCaller) {
		t.Fatalf("change from delegated input: %v, want errBotCaller", err)
	}
	caller.SourceRequestID = "child-followup"
	if err := r.service.ToolBotCaller(t.Context(), caller, true); err != nil {
		t.Fatalf("change from direct Owner input: %v", err)
	}
}

func TestOwnerApprovalIgnoresSurroundingWhitespace(t *testing.T) {
	t.Parallel()
	for _, text := range []string{approve + " ", "\n" + approve, approve + "\u00a0", " \t" + approve + "\r\n"} {
		t.Run(strconv.Quote(text), func(t *testing.T) {
			// Given an open question that asks to delete a bot.
			r, _, source := deleteFixture(t)
			q := askDelete(t, r, source)

			// When a paired owner answers with the approve option and surrounding whitespace.
			if _, err := r.q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{ChannelID: "bot", Token: "123:test", AllowedUsers: "7"}); err != nil {
				t.Fatal(err)
			}
			if err := testSubmitMessage(t.Context(), r.service, "bot", "telegram:7", "telegram:123:1", Message{
				ChannelContext: ChannelContext{AccountID: "123", SenderID: "7"}, Content: text, AnswersQuestion: q.ID,
			}); err != nil {
				t.Fatal(err)
			}

			// Then the bot is deleted.
			if !isDeleted(t, r, "coder") {
				t.Fatalf("answer %q did not approve", text)
			}
		})
	}
}

func TestProjectUpdateAccessFailsClosed(t *testing.T) {
	t.Parallel()
	var zero ProjectUpdateAccess
	for _, target := range []string{"proj-1", ""} {
		if err := zero.Allow(target); !errors.Is(err, errBotCaller) {
			t.Fatalf("zero.Allow(%q) = %v, want errBotCaller", target, err)
		}
	}
	anyScope := ProjectUpdateAccess{anyProject: true}
	if err := anyScope.Allow("proj-1"); err != nil {
		t.Fatalf("anyScope.Allow(proj-1) = %v", err)
	}
	if err := anyScope.Allow(""); !errors.Is(err, errBotCaller) {
		t.Fatalf("anyScope.Allow(empty) = %v, want errBotCaller", err)
	}
	oneScope := ProjectUpdateAccess{projectID: "proj-1"}
	if err := oneScope.Allow("proj-1"); err != nil {
		t.Fatalf("oneScope.Allow(proj-1) = %v", err)
	}
	for _, target := range []string{"proj-2", ""} {
		if err := oneScope.Allow(target); !errors.Is(err, errBotCaller) {
			t.Fatalf("oneScope.Allow(%q) = %v, want errBotCaller", target, err)
		}
	}
}

func TestToolProjectUpdateCallerProjectMainAndBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	if err := r.q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "coordinator", Name: "Coordinator", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	botMain, err := r.service.Main(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	var nextExec int64 = 100
	assignExec := func(sessionID int64) int64 {
		t.Helper()
		nextExec++
		if _, err := r.conn.ExecContext(ctx, "UPDATE sessions SET execution_id = ? WHERE id = ?", nextExec, sessionID); err != nil {
			t.Fatal(err)
		}
		return nextExec
	}
	createProject := func(id, name string) sqlc.Project {
		t.Helper()
		tx, err := r.conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		q := r.q.WithTx(tx)
		mainID, err := q.CreateProjectMain(ctx, sqlc.CreateProjectMainParams{ProjectID: sql.NullString{String: id, Valid: true}, CreatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		row, err := q.CreateProject(ctx, sqlc.CreateProjectParams{
			ID: id, Name: name, MainSessionID: mainID, CreationHash: []byte{1}, Now: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return row
	}
	insertSub := func(id string, sessionID int64, source, origin, channelCtx string) sqlc.Submission {
		t.Helper()
		if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: id, SessionID: sessionID, Content: "update", Attachments: "null",
			Origin: origin, ChannelContext: channelCtx, Source: source, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		sub, err := r.q.GetSubmission(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return sub
	}

	projA := createProject("proj-a", "Alpha")
	projB := createProject("proj-b", "Beta")
	execA := assignExec(projA.MainSessionID)
	execBotMain := assignExec(botMain.ID)

	// Valid Project Main + live Web Owner input: allows only own Project, and older checks still reject.
	webSub := insertSub("proj-a-web", projA.MainSessionID, db.SourceUser, "web", "")
	webCall := engine.TaskContext{BotID: "coordinator", ConversationID: execA, SourceRequestID: webSub.ID}
	access, err := r.service.ToolProjectUpdateCaller(ctx, webCall)
	if err != nil {
		t.Fatalf("Project Main web Owner: %v", err)
	}
	if err := access.Allow(projA.ID); err != nil {
		t.Fatalf("Allow own project: %v", err)
	}
	for _, target := range []string{projB.ID, ""} {
		if err := access.Allow(target); !errors.Is(err, errBotCaller) {
			t.Fatalf("Allow(%q) = %v, want errBotCaller", target, err)
		}
	}
	projAConv, err := r.q.GetSession(ctx, projA.MainSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.ToolBotCaller(ctx, webCall, true); !errors.Is(err, errBotCaller) || !errors.Is(err, errProjectExecution) {
		t.Fatalf("ToolBotCaller on Project Main = %v, want errBotCaller+errProjectExecution", err)
	}
	if err := r.service.ToolMainOwnerCaller(ctx, webCall); !errors.Is(err, errBotCaller) || !errors.Is(err, errProjectExecution) {
		t.Fatalf("ToolMainOwnerCaller on Project Main = %v, want errBotCaller+errProjectExecution", err)
	}
	if err := CheckToolWrite(ctx, r.q, projAConv, webSub); !errors.Is(err, errProjectExecution) {
		t.Fatalf("CheckToolWrite on Project Main = %v, want errProjectExecution", err)
	}

	// Valid Project Main + live paired channels: telegram, feishu, wechat.
	channels := []struct {
		id, platform, peer, account string
	}{
		{"proj-a-tg", "telegram", "telegram:7", "123"},
		{"proj-a-feishu", "feishu", "feishu:ou_1", "app"},
		{"proj-a-wechat", "wechat", "wechat:wx", "wx"},
	}
	for _, ch := range channels {
		if _, err := r.q.CreateChannel(ctx, sqlc.CreateChannelParams{ID: ch.id, Platform: ch.platform, TargetSessionID: projA.MainSessionID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{ChannelID: "proj-a-tg", Token: "123:test", AllowedUsers: "7"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetFeishuSettings(ctx, sqlc.SetFeishuSettingsParams{ChannelID: "proj-a-feishu", AppID: "app", OwnerID: "ou_1", Brand: "feishu"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetWechatSettings(ctx, sqlc.SetWechatSettingsParams{ChannelID: "proj-a-wechat", WechatBotID: "wx", Owner: "wx"}); err != nil {
		t.Fatal(err)
	}
	channelCtx := func(channelID string, version int64, account string) string {
		return fmt.Sprintf(`{"channelId":%q,"targetId":%d,"bindingVersion":%d,"accountId":%q}`, channelID, projA.MainSessionID, version, account)
	}
	for _, ch := range channels {
		sub := insertSub("live-"+ch.platform, projA.MainSessionID, db.SourceUser, ch.peer, channelCtx(ch.id, 1, ch.account))
		call := engine.TaskContext{BotID: "coordinator", ConversationID: execA, SourceRequestID: sub.ID}
		got, err := r.service.ToolProjectUpdateCaller(ctx, call)
		if err != nil {
			t.Fatalf("paired %s: %v", ch.platform, err)
		}
		if err := got.Allow(projA.ID); err != nil {
			t.Fatalf("paired %s allow own: %v", ch.platform, err)
		}
		if err := got.Allow(projB.ID); !errors.Is(err, errBotCaller) {
			t.Fatalf("paired %s allow other = %v", ch.platform, err)
		}

		// Rebinding away and back bumps version 1 -> 2 -> 3 and revokes earlier receipts.
		n, err := r.q.SetChannelTarget(ctx, sqlc.SetChannelTargetParams{ID: ch.id, Version: 1, TargetSessionID: botMain.ID})
		if err != nil || n != 1 {
			t.Fatalf("switch %s away: n=%d err=%v", ch.platform, n, err)
		}
		n, err = r.q.SetChannelTarget(ctx, sqlc.SetChannelTargetParams{ID: ch.id, Version: 2, TargetSessionID: projA.MainSessionID})
		if err != nil || n != 1 {
			t.Fatalf("switch %s back: n=%d err=%v", ch.platform, n, err)
		}
		if _, err := r.service.ToolProjectUpdateCaller(ctx, call); !errors.Is(err, errBotCaller) || !errors.Is(err, ErrChannelUnauthorized) {
			t.Fatalf("switched %s (revoked): %v", ch.platform, err)
		}
		// Even without channel_revoked=1, bindingVersion mismatch alone must reject.
		if _, err := r.conn.ExecContext(ctx, "UPDATE submissions SET channel_revoked = 0 WHERE id = ?", sub.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := r.service.ToolProjectUpdateCaller(ctx, call); !errors.Is(err, errBotCaller) || !errors.Is(err, ErrChannelUnauthorized) {
			t.Fatalf("switched %s (version mismatch): %v", ch.platform, err)
		}

		// Fresh v3 receipt fails after channel_revoked=1 and after unpairing.
		revSub := insertSub("revoked-"+ch.platform, projA.MainSessionID, db.SourceUser, ch.peer, channelCtx(ch.id, 3, ch.account))
		if _, err := r.conn.ExecContext(ctx, "UPDATE submissions SET channel_revoked = 1 WHERE id = ?", revSub.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: execA, SourceRequestID: revSub.ID}); !errors.Is(err, errBotCaller) || !errors.Is(err, ErrChannelUnauthorized) {
			t.Fatalf("channel_revoked %s: %v", ch.platform, err)
		}

		unpairSub := insertSub("unpaired-"+ch.platform, projA.MainSessionID, db.SourceUser, ch.peer, channelCtx(ch.id, 3, ch.account))
		switch ch.platform {
		case "telegram":
			if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{ChannelID: ch.id, Token: "123:test", AllowedUsers: ""}); err != nil {
				t.Fatal(err)
			}
		case "feishu":
			if err := r.q.SetFeishuSettings(ctx, sqlc.SetFeishuSettingsParams{ChannelID: ch.id, AppID: "app", OwnerID: "", Brand: "feishu"}); err != nil {
				t.Fatal(err)
			}
		case "wechat":
			if err := r.q.DeleteWechatSettings(ctx, ch.id); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: execA, SourceRequestID: unpairSub.ID}); !errors.Is(err, errBotCaller) || !errors.Is(err, ErrChannelUnauthorized) {
			t.Fatalf("unpaired %s: %v", ch.platform, err)
		}
	}

	// Non-Owner sources in Project Main are all rejected.
	for _, tc := range []struct {
		name, source, origin string
		sender               bool
	}{
		{"wake", db.SourceWake, "web", false},
		{"task", db.SourceTask, "web", false},
		{"child", db.SourceChild, "", false},
		{"parent", db.SourceParent, "", true},
		{"automation", db.SourceAutomation, "", false},
		{"event_report", db.SourceEventReport, "", false},
		{"reset", db.SourceReset, "web", false},
		{"dream", db.SourceDream, "", false},
		{"unknown-origin", db.SourceUser, "unknown", false},
		{"empty-origin", db.SourceUser, "", false},
	} {
		t.Run("non-owner/"+tc.name, func(t *testing.T) {
			targetProj, targetExec := projA, execA
			if tc.source == db.SourceDream {
				// A dream submission makes GetSessionOwner mark its Session as Dream-owned,
				// so keep projA clean for later assertions on the same Project Main.
				targetProj = createProject("proj-dream", "Dream")
				targetExec = assignExec(targetProj.MainSessionID)
			}
			sub := insertSub("non-owner-"+tc.name, targetProj.MainSessionID, tc.source, tc.origin, "")
			if tc.sender {
				if _, err := r.conn.ExecContext(ctx, "UPDATE submissions SET session_sender_id = ? WHERE id = ?", botMain.ID, sub.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: targetExec, SourceRequestID: sub.ID}); !errors.Is(err, errBotCaller) {
				t.Fatalf("source=%s origin=%s err=%v, want errBotCaller", tc.source, tc.origin, err)
			}
		})
	}

	// Stopped or done submissions in Project Main are rejected.
	for _, tc := range []struct{ name, sql string }{
		{"stop_requested", "UPDATE submissions SET stop_requested = 1 WHERE id = ?"},
		{"done", "UPDATE submissions SET status = 'done' WHERE id = ?"},
	} {
		t.Run("inactive/"+tc.name, func(t *testing.T) {
			sub := insertSub("inactive-"+tc.name, projA.MainSessionID, db.SourceUser, "web", "")
			if _, err := r.conn.ExecContext(ctx, tc.sql, sub.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: execA, SourceRequestID: sub.ID}); !errors.Is(err, errBotCaller) || !errors.Is(err, errSessionInvalid) {
				t.Fatalf("%s: err=%v, want errBotCaller+errSessionInvalid", tc.name, err)
			}
		})
	}

	// Non-Main sessions inside a Project are rejected even on direct Web Owner input.
	insertProjSession := func(botID, key string, projectID string, parentID, forkedFrom sql.NullInt64) int64 {
		t.Helper()
		var id int64
		if err := r.conn.QueryRowContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, project_id, parent_id, forked_from, created_at) VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), ?, ?, ?, ?, ?, 1) RETURNING id`,
			botID, key, projectID, parentID, forkedFrom).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	childID := insertProjSession("coordinator", "chat:proj-child", projA.ID, sql.NullInt64{Int64: projA.MainSessionID, Valid: true}, sql.NullInt64{})
	standaloneID := insertProjSession("coordinator", "chat:proj-standalone", projA.ID, sql.NullInt64{}, sql.NullInt64{})
	taskID := insertProjSession("coordinator", "chat:proj-task", projA.ID, sql.NullInt64{}, sql.NullInt64{})
	if _, err := r.conn.ExecContext(ctx, `INSERT INTO tasks (id, assignee_bot_id, title, created_at, updated_at, number, status, creator_kind, creator_id, project_id, owner_bot_id, responsible_session_id) VALUES ('task-proj-a', 'coordinator', 'Work', 1, 1, 1, 'in_progress', 'owner', 'owner', ?, NULL, ?)`, projA.ID, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES ('task-proj-a', ?, 1)`, taskID); err != nil {
		t.Fatal(err)
	}
	forkID := insertProjSession("coordinator", "chat:proj-fork", projA.ID, sql.NullInt64{}, sql.NullInt64{Int64: projA.MainSessionID, Valid: true})
	eventID := insertProjSession("coordinator", "event:sub-1", projA.ID, sql.NullInt64{}, sql.NullInt64{})

	// Invalid Project Main #1: channel_key='project:<id>' whose project points to another main_session_id.
	createInvalidProject := func(id, name, botID, mainKey string, hash byte) int64 {
		t.Helper()
		tx, err := r.conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		var mainID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, project_id, created_at) VALUES ((SELECT last_id + 1 FROM session_id_watermark WHERE id = 1), ?, ?, ?, 1) RETURNING id`,
			botID, mainKey, id).Scan(&mainID); err != nil {
			t.Fatal(err)
		}
		if _, err := r.q.WithTx(tx).CreateProject(ctx, sqlc.CreateProjectParams{
			ID: id, Name: name, MainSessionID: mainID, CreationHash: []byte{hash}, Now: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return mainID
	}
	createInvalidProject("proj-bad-main", "BadMain", "coordinator", "chat:real-main", 2)
	badMainID := insertProjSession("coordinator", "project:proj-bad-main", "proj-bad-main", sql.NullInt64{}, sql.NullInt64{})

	// Invalid Project Main #2: channel_key='project:<id>' owned by a non-coordinator Bot.
	badBotMainID := createInvalidProject("proj-bad-bot", "BadBot", "bot", "project:proj-bad-bot", 3)

	for _, tc := range []struct {
		name, botID string
		sessionID   int64
	}{
		{"child", "coordinator", childID},
		{"standalone", "coordinator", standaloneID},
		{"task-delivery", "coordinator", taskID},
		{"fork", "coordinator", forkID},
		{"event", "coordinator", eventID},
		{"mismatched-main", "coordinator", badMainID},
		{"non-coordinator-main", "bot", badBotMainID},
	} {
		t.Run("non-main/"+tc.name, func(t *testing.T) {
			execID := assignExec(tc.sessionID)
			sub := insertSub("non-main-"+tc.name, tc.sessionID, db.SourceUser, "web", "")
			if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: tc.botID, ConversationID: execID, SourceRequestID: sub.ID}); !errors.Is(err, errBotCaller) || !errors.Is(err, errProjectExecution) {
				t.Fatalf("%s: err=%v, want errBotCaller+errProjectExecution", tc.name, err)
			}
		})
	}

	// Non-project ordinary sessions keep their existing behavior.
	botMainWeb := insertSub("bot-main-web", botMain.ID, db.SourceUser, "web", "")
	gotAny, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "bot", ConversationID: execBotMain, SourceRequestID: botMainWeb.ID})
	if err != nil {
		t.Fatalf("Bot Main web Owner: %v", err)
	}
	for _, target := range []string{projA.ID, projB.ID} {
		if err := gotAny.Allow(target); err != nil {
			t.Fatalf("Bot Main Allow(%q): %v", target, err)
		}
	}
	if err := gotAny.Allow(""); !errors.Is(err, errBotCaller) {
		t.Fatalf("Bot Main Allow(empty): %v", err)
	}
	childNonProj, err := r.q.CreateRelatedSession(ctx, sqlc.CreateRelatedSessionParams{
		BotID: "bot", ChannelKey: "chat:non-proj-child", CreatedAt: 1, ParentID: sql.NullInt64{Int64: botMain.ID, Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	execChildNonProj := assignExec(childNonProj.ID)
	delegatedSub := insertSub("non-proj-delegated", childNonProj.ID, db.SourceParent, "", "")
	if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "bot", ConversationID: execChildNonProj, SourceRequestID: delegatedSub.ID}); !errors.Is(err, errBotCaller) {
		t.Fatalf("non-project delegated child: %v", err)
	}
	wakeSub := insertSub("non-proj-wake", botMain.ID, db.SourceWake, "web", "")
	if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "bot", ConversationID: execBotMain, SourceRequestID: wakeSub.ID}); !errors.Is(err, errBotCaller) {
		t.Fatalf("non-project wake: %v", err)
	}
	autoConv, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "chat:non-proj-auto", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	execAuto := assignExec(autoConv.ID)
	if _, err := r.conn.ExecContext(ctx, "INSERT INTO automations (id,bot_id,name,prompt,schedule,time_zone,session,enabled,created_at,updated_at) VALUES ('auto-1','bot','fixture','p','{}','UTC','reuse',1,1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, "INSERT INTO automation_runs (id,automation_id,status,created_at,session_id) VALUES ('non-proj-auto','auto-1','started',1,?)", autoConv.ID); err != nil {
		t.Fatal(err)
	}
	autoSub := insertSub("non-proj-auto", autoConv.ID, db.SourceAutomation, "", "")
	if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "bot", ConversationID: execAuto, SourceRequestID: autoSub.ID}); !errors.Is(err, errBotCaller) {
		t.Fatalf("non-project automation: %v", err)
	}
	dreamConv, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "chat:non-proj-dream", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	execDream := assignExec(dreamConv.ID)
	dreamSub := insertSub("non-proj-dream", dreamConv.ID, db.SourceDream, "", "")
	if _, err := r.service.ToolProjectUpdateCaller(ctx, engine.TaskContext{BotID: "bot", ConversationID: execDream, SourceRequestID: dreamSub.ID}); !errors.Is(err, errBotCaller) {
		t.Fatalf("non-project dream: %v", err)
	}
}
