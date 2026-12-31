package engine_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	storage "github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserKeepsChildReportReceiptsAfterRestart(t *testing.T) {
	t.Parallel()
	for _, cut := range []string{"before intent", "before report commit", "after report commit"} {
		t.Run(cut, func(t *testing.T) {
			// Given an admitted child report before restart.
			const botID, request, content = "bot", "child-input", "Verified before upgrade."
			dir := t.TempDir()
			conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			q := sqlc.New(conn)
			if err := q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: botID, Name: "Bot"}); err != nil {
				t.Fatal(err)
			}
			parent, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: botID, ChannelKey: "chat:fixture-parent", Title: "Routine"})
			if err != nil {
				t.Fatal(err)
			}
			child, err := q.CreateRelatedSession(ctx, sqlc.CreateRelatedSessionParams{BotID: botID, ChannelKey: "chat:fixture", Title: "Child", ParentID: sql.NullInt64{Int64: parent.ID, Valid: true}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: request, SessionID: child.ID, Source: db.SourceUser, Origin: "web", Attachments: "null"}); err != nil {
				t.Fatal(err)
			}
			var service *session.Service
			report := func(ctx context.Context, call engine.TaskContext, args session.ReportParentArgs) (string, error) {
				return service.ToolReportParent(ctx, call, args)
			}
			bots, err := engine.New(engine.Config{DataDir: dir, Vault: vaulttest.New(t, dir), Home: t.TempDir(), BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}, FakeModel: true, Extensions: func(_ context.Context, rt engine.ExtensionRuntime) engine.ExtensionSet {
				return engine.ExtensionSet{Optional: []*engine.Extension{session.ChildOutboxExtension(rt.BotID, rt.CLITools, session.OutboxTools{ReportParent: report})}}
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer bots.Close(context.WithoutCancel(ctx))
			service = session.New(conn, bots, time.Now, nil, nil)

			oldModel := aitest.NewProvider(aitest.Config{ProviderID: "upgrade", Models: []aitest.ModelDefinition{{ID: "script"}}, TokensPerSecond: 10000})
			oldModel.SetResponses([]aitest.ResponseStep{aitest.ResponseFactory(func(context.Context, ai.TranscriptContext, ai.StreamOptions, *ai.Model) (ai.AssistantMessage, error) {
				return aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("session_report", map[string]any{"content": content}, nil)}, aitest.AssistantMessageOptions{StopReason: "toolUse"}), nil
			})})
			bots.Catalog.Models.SetProvider(oldModel.Provider())
			reached := make(chan string, 1)
			park := func(ctx context.Context, id durable.TaskID) error {
				reached <- fmt.Sprintf("report:%s/%d", botID, id)
				<-ctx.Done()
				return ctx.Err()
			}
			interrupted := &durable.Extension{Name: "child-outbox", Tools: []*durable.ToolRegistration{{
				Name: "session_report", Description: "Report to the direct parent.", Replay: durable.ReplaySafe,
				Parameters: map[string]any{"type": "object", "required": []string{"content"}, "properties": map[string]any{"content": map[string]any{"type": "string"}, "final": map[string]any{"type": "boolean"}}},
				Execute: func(ctx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					if cut == "after report commit" {
						if _, err := report(ctx, engine.TaskContext{BotID: botID, ConversationID: int64(api.ConversationID()), SourceRequestID: request, RunInputIDs: []string{request}, Key: fmt.Sprintf("%s/%d", botID, api.TaskID())}, session.ReportParentArgs{Content: content}); err != nil {
							return durable.ToolExecutionResult{}, err
						}
					}
					return durable.ToolExecutionResult{}, park(ctx, api.TaskID())
				},
			}}}
			if cut == "before intent" {
				interrupted.Hooks = []durable.HookRegistration{harness.Hook(harness.ToolTask, &harness.ToolHooks{BeforeTool: func(ctx context.Context, _ harness.ToolHookCall, api harness.HookAPI) (*harness.BeforeToolResult, error) {
					return nil, park(ctx, api.TaskID())
				}})}
			}
			registry := harness.CreateRegistry()
			if err := registry.Install(interrupted); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "control.sqlite")
			store, err := storage.Open(t.Context(), path, storage.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))
			old, err := harness.OpenHarness(ctx, store, harness.Options{Registry: registry, Models: bots.Catalog.Models})
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close(context.WithoutCancel(ctx))
			change := harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "upgrade", ModelID: "script"}), Extensions: harness.SetTo(harness.ExtensionChange{List: []*durable.Extension{interrupted}})}
			conv, err := old.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &change})
			if err != nil {
				t.Fatal(err)
			}
			ref := engine.Ref{BotID: botID, ID: int64(conv.ID())}
			if _, err := conn.ExecContext(ctx, "INSERT INTO conversation_owners(conversation_id, bot_id) VALUES (?, ?)", ref.ID, botID); err != nil {
				t.Fatal(err)
			}
			if err := q.SetExecution(ctx, sqlc.SetExecutionParams{ID: child.ID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}}); err != nil {
				t.Fatal(err)
			}
			data, err := durable.ToJSONValue(map[string]any{"requestId": request, "kind": "message", "origin": "web"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, RequestID: new(request), Content: ai.UserText("Report the result."), InputEntry: &durable.InputEntry{Kind: "dex.user", Data: data}}); err != nil {
				t.Fatal(err)
			}
			var reportID string
			select {
			case reportID = <-reached:
			case <-ctx.Done():
				t.Fatal("old tool did not reach the restart point", ctx.Err())
			}
			if err := old.Close(ctx); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(ctx); err != nil {
				t.Fatal(err)
			}

			// When Dex reopens the same execution and attaches to the saved input.
			oldModel.SetResponses([]aitest.ResponseStep{aitest.ResponseFactory(func(context.Context, ai.TranscriptContext, ai.StreamOptions, *ai.Model) (ai.AssistantMessage, error) {
				t.Error("a replayed final report must end without another model call")
				return aitest.AssistantMessage("Child turn completed.", aitest.AssistantMessageOptions{}), nil
			})})
			replay, err := bots.Submit(ctx, ref, engine.Input{RequestID: request})
			if err != nil {
				t.Fatal(err)
			}
			if outcome, err := replay.Wait(ctx); err != nil || outcome.Status != "done" {
				t.Fatalf("recovered child turn = %+v, %v", outcome, err)
			}

			// Then the committed report stays visible exactly once.
			var n int
			if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE source = 'child'`).Scan(&n); err != nil || n != 1 {
				t.Fatalf("report count = %d, want 1; %v", n, err)
			}
			result, err := q.GetSubmission(ctx, reportID)
			if err != nil || result.SessionID != parent.ID || result.Status != "pending" || !strings.Contains(result.Content, content) {
				t.Fatalf("direct parent report = %+v, %v", result, err)
			}
		})
	}
}
