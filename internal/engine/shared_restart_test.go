package engine

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	sqlitestore "github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserMixedRestartWaitsForDependenciesAndKeepsData(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	data, home := t.TempDir(), t.TempDir()
	config := Config{DataDir: data, Home: home}
	a := coreEngine(t, config)
	refA := coreCreate(t, a, "alpha", coreOptions("echo"))
	doneSub := coreSubmit(t, a, refA, "done", "done-turn", "echo")
	doneOut := coreWait(t, doneSub)
	if doneOut.Status != "done" || doneOut.Answer != "echo: done-turn" {
		t.Fatalf("initial done turn = %+v", doneOut)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(data, "control.sqlite")
	store, err := sqlitestore.Open(ctx, path, sqlitestore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := harness.OpenHarness(ctx, store, harness.Options{
		Registry: harness.CreateRegistry(),
		Settings: func() *harness.Settings {
			return &harness.Settings{
				AfterFailedRun: durable.AfterFailedRunContinue,
				SteeringMode:   durable.QueueAll,
				FollowUpMode:   durable.QueueAll,
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	admit := func(conv harness.Conversation, request, text string) durable.SubmissionID {
		t.Helper()
		if err := h.PrepareConversation(ctx, conv.ID()); err != nil {
			t.Fatal(err)
		}
		var id durable.SubmissionID
		_, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			var err error
			id, err = conv.Admit(tx, durable.SubmissionDraft{
				Type:       durable.SubmissionTypeInput,
				RequestID:  &request,
				Content:    ai.UserText(text),
				InputEntry: &durable.InputEntry{Kind: "dex.user", Data: durable.JSONObject{"requestId": request, "kind": "message", "origin": "web"}},
			})
			return nil, err
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	newConversation := func() harness.Conversation {
		t.Helper()
		conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "echo"})},
		})
		if err != nil {
			t.Fatal(err)
		}
		return conv
	}
	convA, err := h.Conversation(ctx, durable.ConversationID(refA.ID))
	if err != nil || convA == nil {
		t.Fatalf("conversation A: %v", err)
	}
	normalID := admit(convA, "normal", "normal-turn")
	convB, convC := newConversation(), newConversation()
	busyID := admit(convB, "busy", "busy-turn")
	withdrawID := admit(convB, "withdraw-me", "withdraw-turn")
	abortID := admit(convC, "abort-me", "abort-turn")

	inspection, err := h.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tasks := map[durable.ConversationID]durable.TaskID{}
	for _, item := range inspection.Tasks {
		if _, exists := tasks[item.Record.ConversationID]; !exists {
			tasks[item.Record.ConversationID] = item.Record.ID
		}
	}
	taskA, taskB, taskC := tasks[convA.ID()], tasks[convB.ID()], tasks[convC.ID()]
	if taskA == 0 || taskB == 0 || taskC == 0 {
		t.Fatalf("seeded tasks = %+v", tasks)
	}
	if status, err := h.AbortTask(ctx, taskC); err != nil || status != "marked" {
		t.Fatalf("mark abort = %q, %v", status, err)
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []durable.ConversationID{convB.ID(), convC.ID()} {
		if _, err := conn.ExecContext(ctx, `INSERT INTO conversation_owners(conversation_id, bot_id, created_at) VALUES (?, 'alpha', 1)`, int64(id)); err != nil {
			_ = conn.Close()
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	entered, release, starts := heldBotMCP(t, &config)
	b := coreEngine(t, config)
	b.HoldScheduling()
	if err := b.Recover(ctx, nil, RecoveryWithdrawal{Ref: Ref{BotID: "alpha", ID: int64(convB.ID())}, RequestID: "withdraw-me"}); err != nil {
		t.Fatal(err)
	}
	if err := b.StartScheduling(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("alpha did not reach the held MCP server")
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		taskCNow, taskCErr := b.sharedHarness.GetTask(waitCtx, taskC)
		withdraw, withdrawErr := b.store.Submission(waitCtx, withdrawID)
		if taskCErr == nil && withdrawErr == nil && taskCNow != nil && taskCNow.State.Status == durable.TaskTerminal &&
			withdraw != nil && withdraw.Status == durable.SubmissionUnanswered && withdraw.Reason != nil && *withdraw.Reason == "aborted" {
			if taskCNow.State.Outcome == nil || taskCNow.State.Outcome.Status != durable.OutcomeAborted {
				t.Fatalf("aborted task outcome = %+v", taskCNow.State.Outcome)
			}
			break
		}
		if waitCtx.Err() != nil {
			t.Fatalf("abort or withdrawal did not settle: task=%+v,%v withdraw=%+v,%v", taskCNow, taskCErr, withdraw, withdrawErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	aborted, err := b.store.Submission(ctx, abortID)
	if err != nil || aborted == nil || aborted.Status != durable.SubmissionUnanswered || aborted.Reason == nil || *aborted.Reason != "aborted" {
		t.Fatalf("aborted submission = %+v, %v", aborted, err)
	}
	for _, id := range []durable.SubmissionID{normalID, busyID} {
		rec, err := b.store.Submission(ctx, id)
		if err != nil || rec == nil || rec.Status != durable.SubmissionPlaced {
			t.Fatalf("submission %d ran while dependencies were held: %+v, %v", id, rec, err)
		}
	}
	for _, id := range []durable.TaskID{taskA, taskB} {
		task, err := b.sharedHarness.GetTask(ctx, id)
		if err != nil || task == nil || task.State.Status != durable.TaskPending {
			t.Fatalf("task %d ran while dependencies were held: %+v, %v", id, task, err)
		}
	}
	assistantCount := func(conv durable.ConversationID) int {
		t.Helper()
		entries, err := scanPages(func(cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
			return b.store.ScanEntries(ctx, durable.EntryQuery{ConversationID: conv}, 128, cursor)
		})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, entry := range entries {
			if answer(entry) {
				count++
			}
		}
		return count
	}
	if got := assistantCount(convA.ID()); got != 1 {
		t.Fatalf("conversation A answers before dependencies = %d, want 1", got)
	}
	if got := assistantCount(convB.ID()); got != 0 {
		t.Fatalf("conversation B answers before dependencies = %d, want 0", got)
	}
	if got := assistantCount(convC.ID()); got != 0 {
		t.Fatalf("conversation C answers before dependencies = %d, want 0", got)
	}
	release()
	waitSubmission := func(id durable.SubmissionID, want string) {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		sub, err := b.sharedHarness.Submission(wait, id)
		if err != nil {
			t.Fatal(err)
		}
		settled, err := sub.Wait(wait)
		if err != nil {
			t.Fatal(err)
		}
		if settled.Status != durable.SubmissionDone || settled.Answer == nil {
			t.Fatalf("submission %d = %+v", id, settled)
		}
		entry, err := b.store.Entry(wait, *settled.Answer)
		if err != nil || entry == nil {
			t.Fatalf("answer entry %d: %v", *settled.Answer, err)
		}
		if got := answerText(entry.Entry.Model); got != want {
			t.Fatalf("submission %d answer = %q, want %q", id, got, want)
		}
	}
	waitSubmission(normalID, "echo: normal-turn")
	waitSubmission(busyID, "echo: busy-turn")
	if got := assistantCount(convA.ID()); got != 2 {
		t.Fatalf("conversation A answers after resume = %d, want 2", got)
	}
	if got := assistantCount(convB.ID()); got != 1 {
		t.Fatalf("conversation B answers after resume = %d, want 1", got)
	}
	if got := assistantCount(convC.ID()); got != 0 {
		t.Fatalf("conversation C answers after resume = %d, want 0", got)
	}
	replayed, err := b.Submit(ctx, refA, Input{RequestID: "done", Kind: "message", Origin: "web", Content: "changed", Options: coreOptions("echo")})
	if err != nil {
		t.Fatal(err)
	}
	replayOutcome := coreWait(t, replayed)
	if replayed.ID != doneSub.ID || replayOutcome.Answer != "echo: done-turn" {
		t.Fatalf("done replay = id %d/%d outcome %+v", replayed.ID, doneSub.ID, replayOutcome)
	}
	normalReplay, err := b.Submit(ctx, refA, Input{RequestID: "normal", Kind: "message", Origin: "web", Content: "changed", Options: coreOptions("echo")})
	if err != nil {
		t.Fatal(err)
	}
	normalOutcome := coreWait(t, normalReplay)
	if normalReplay.ID != int64(normalID) || normalOutcome.Answer != "echo: normal-turn" {
		t.Fatalf("normal replay = id %d/%d outcome %+v", normalReplay.ID, normalID, normalOutcome)
	}
	for _, check := range []struct {
		conv    durable.ConversationID
		request string
		id      durable.SubmissionID
		status  durable.SubmissionStatus
	}{{
		convA.ID(), "done", doneSub.native.ID(), durable.SubmissionDone,
	}, {
		convA.ID(), "normal", normalID, durable.SubmissionDone,
	}, {
		convB.ID(), "busy", busyID, durable.SubmissionDone,
	}, {
		convB.ID(), "withdraw-me", withdrawID, durable.SubmissionUnanswered,
	}, {
		convC.ID(), "abort-me", abortID, durable.SubmissionUnanswered,
	}} {
		var count int
		if err := b.control.QueryRowContext(ctx, `SELECT count(*) FROM exec_submissions WHERE conversation_id=? AND request_id=?`, int64(check.conv), check.request).Scan(&count); err != nil || count != 1 {
			t.Fatalf("request %q count = %d, %v", check.request, count, err)
		}
		record, err := b.store.SubmissionByRequest(ctx, check.conv, check.request)
		if err != nil || record == nil || record.ID != check.id || record.Status != check.status {
			t.Fatalf("request %q = %+v, %v", check.request, record, err)
		}
	}
	if starts.Load() != 1 {
		t.Fatalf("alpha MCP starts = %d, want 1 shared open", starts.Load())
	}
}
