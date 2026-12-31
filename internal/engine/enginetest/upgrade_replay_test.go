//go:build rehearsal

package enginetest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	storage "github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserKeepsToolReceiptsAcrossUpgrade(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, ext, receipts string }{
		{"session_report", "child-outbox", "submissions where id like 'report:bot/%'"},
		{"notify_user", "outbox", "outbox_messages where event_id like 'notify:bot/%'"},
		{"session_send", "sessions", "submissions where source='parent'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Given a legacy tool interrupted after its business commit, before native settlement.
			l := New321(t)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			dir := t.TempDir()
			conn, e := sql.Open("sqlite", filepath.Join(l.source, "control.sqlite")+"?_pragma=foreign_keys(1)")
			l.check(e)
			defer conn.Close()
			l.check(db.PrepareSplitControl(ctx, conn))
			s := &store321{l, conn}
			q := sqlc.New(conn)
			for _, bot := range []string{"alpha", "bot"} {
				l.check(q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: bot, Name: bot}))
			}
			first := l.legacyStore(l.source, "alpha", "")
			first.run("update durable_metadata set next_id='42'")
			l.check(first.Close())
			parent, e := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "bot", ChannelKey: "chat:parent", Title: "Parent"})
			l.check(e)
			child, e := q.CreateRelatedSession(ctx, sqlc.CreateRelatedSessionParams{BotID: "bot", ChannelKey: "chat:child", Title: "Child", ParentID: sql.NullInt64{Int64: parent.ID, Valid: true}})
			l.check(e)
			caller := parent
			if tc.name == "session_report" {
				caller = child
			}
			prompt := tc.name + ` {"content":"report"}`
			if tc.name == "session_send" {
				prompt = fmt.Sprintf(`session_send {"id":"%d","message":"hello"}`, child.ID)
			}
			_, e = q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: "input", SessionID: caller.ID, Source: db.SourceUser, Origin: "web", Attachments: "null", Content: prompt})
			l.check(e)
			bots, e := engine.New(engine.Config{DataDir: dir, Vault: vaulttest.New(t, dir), Home: t.TempDir(), BaseEnv: map[string]string{"PATH": os.Getenv("PATH")}, FakeModel: true})
			l.check(e)
			defer bots.Close(context.WithoutCancel(ctx))
			svc := session.New(conn, bots, time.Now, nil, nil)
			reached := make(chan error, 1)
			tool := &durable.ToolRegistration{Name: tc.name, Description: "Commit then pause", Replay: durable.ReplaySafe, Parameters: map[string]any{"type": "object", "properties": map[string]any{"content": map[string]any{"type": "string"}, "id": map[string]any{"type": "string"}, "message": map[string]any{"type": "string"}}},
				Execute: func(ctx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					call := engine.TaskContext{BotID: "bot", ConversationID: int64(api.ConversationID()), Key: fmt.Sprintf("bot/%d", api.TaskID()), SourceRequestID: "input", RunInputIDs: []string{"input"}}
					var err error
					switch tc.name {
					case "session_report":
						_, err = svc.ToolReportParent(ctx, call, session.ReportParentArgs{Content: "report"})
					case "notify_user":
						_, err = svc.ToolNotify(ctx, call, session.NotifyUserArgs{Content: "report"})
					case "session_send":
						_, err = svc.ToolSessionSend(ctx, call, session.SendArgs{ID: fmt.Sprint(child.ID), Message: "hello"})
					}
					reached <- err
					<-ctx.Done()
					return durable.ToolExecutionResult{}, ctx.Err()
				}}
			ext := &durable.Extension{Name: tc.ext, Tools: []*durable.ToolRegistration{tool}}
			registry := harness.CreateRegistry()
			l.check(registry.Install(ext))
			st, e := storage.Open(ctx, filepath.Join(dir, "control.sqlite"), storage.Options{BotID: "bot"})
			l.check(e)
			defer st.Close(context.WithoutCancel(ctx))
			old, e := harness.OpenHarness(ctx, st, harness.Options{Registry: registry, Models: bots.Catalog.Models})
			l.check(e)
			defer old.Close(context.WithoutCancel(ctx))
			change := harness.AgentChange{ModelTools: harness.SetTo(harness.ToolChange{List: []*durable.ToolRegistration{tool}}), Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "direct"}), Extensions: harness.SetTo(harness.ExtensionChange{List: []*durable.Extension{ext}})}
			conv, e := old.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &change})
			l.check(e)
			s.run("update sessions set execution_id=? where id=?", conv.ID(), caller.ID)
			_, e = conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, RequestID: new("input"), Content: ai.UserText(prompt), InputEntry: &durable.InputEntry{Kind: "dex.user", Data: map[string]any{"requestId": "input", "kind": "message", "origin": "web"}}})
			l.check(e)
			select {
			case e := <-reached:
				l.check(e)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			l.check(old.Close(ctx))
			l.check(st.Close(ctx))
			l.check(bots.Close(ctx))
			s.require("(select count(*) from " + tc.receipts + ")=1")
			source := l.legacyStore(l.source, "bot", dir)
			id := source.num("select id from tasks where kind='pi.tool'")
			l.check(source.Close())
			l.check(conn.Close())
			// When app.Start merges the second Bot, recovery must execute the parked call.
			a, e := app.Start(ctx, app.Config{DataDir: l.source, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": os.Getenv("PATH")}})
			l.check(e)
			defer a.Close()
			current := l.open(l.source)
			defer current.Close()
			ticker := time.NewTicker(20 * time.Millisecond)
			defer ticker.Stop()
			for current.num("select count(*) from exec_tasks where id=? and status='terminal'", id+41) == 0 {
				select {
				case <-ctx.Done():
					t.Fatal("tool did not settle")
				case <-ticker.C:
				}
			}
			// Then the old receipt wins even though the native task ID changed.
			if n := current.num("select count(*) from " + tc.receipts); n != 1 {
				t.Fatalf("%s produced %d receipts after recovery", tc.name, n)
			}
			current.require("exists(select 1 from exec_entries where record->>'kind'='pi.tool-result' and record->>'byTaskId'=? and coalesce(record->>'$.model[0].isError',0)=0)", id+41)
		})
	}
}
