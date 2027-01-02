package bot

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

func TestProjectUpdateRechecksCallerInsideWriteTransaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	var broker change.Broker
	botsSvc := New(q, conn, new(sync.Mutex), nil)
	botsSvc.Changes = &broker
	sessSvc := session.New(conn, nil, time.Now, nil, nil)
	sessSvc.ConfigureChannelPolicy(session.ChannelPolicy{
		CheckPeer: func(peer string) error {
			if strings.HasPrefix(peer, "telegram:") {
				return nil
			}
			return session.ErrChannelUnauthorized
		},
		CheckInputIn: func(ctx context.Context, q *sqlc.Queries, channelID, peer string, source session.ChannelContext) error {
			paired, err := q.ChannelPaired(ctx, sqlc.ChannelPairedParams{ChannelID: channelID, Peer: peer, AccountID: source.AccountID})
			if err == nil && !paired {
				return session.ErrChannelUnauthorized
			}
			return err
		},
		CheckCommandIn: func(context.Context, *sqlc.Queries, string, string, int64) error { return nil },
		Route: func(peer string) session.ChannelRoute {
			return session.ChannelRoute{User: strings.HasPrefix(peer, "telegram:")}
		},
	})
	tools := &Tools{Bots: botsSvc, Sessions: sessSvc}

	proj, err := botsSvc.CreateProject(ctx, nil, ProjectPatch{Name: new("Alpha"), Description: new("initial")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE sessions SET execution_id = 42 WHERE id = ?", proj.MainSessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateChannel(ctx, sqlc.CreateChannelParams{ID: "proj-tg", Platform: "telegram", TargetSessionID: proj.MainSessionID}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{ChannelID: "proj-tg", Token: "123:test", AllowedUsers: "7"}); err != nil {
		t.Fatal(err)
	}
	wake, drain, cancel := broker.Subscribe()
	defer cancel()

	nextDir := t.TempDir()
	assertUnchanged := func(t *testing.T) {
		t.Helper()
		row, err := q.GetProject(ctx, proj.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.Description != "initial" || row.Workdir.Valid {
			t.Fatalf("project mutated after revoked caller: %+v", row)
		}
		select {
		case <-wake:
			t.Fatalf("unexpected change broadcast: %v", drain())
		default:
		}
		if topics := drain(); len(topics) != 0 {
			t.Fatalf("unexpected dirty topics: %v", topics)
		}
	}

	// Sub-scenario 1: stop_requested flips before the write transaction acquires the SQLite writer.
	// ResolveWorkdirPath runs under botsSvc.mu (channelMu), so the hook executes SQL directly.
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "sub-stop", SessionID: proj.MainSessionID, Content: "update", Attachments: "null",
		Origin: "web", Source: db.SourceUser, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	hookCalls := 0
	botsSvc.ResolveWorkdirPath = func(_ context.Context, _, _, path string) (string, error) {
		hookCalls++
		if _, err := conn.ExecContext(ctx, "UPDATE submissions SET stop_requested = 1 WHERE id = 'sub-stop'"); err != nil {
			return "", err
		}
		return path, nil
	}
	_, err = tools.project(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: 42, SourceRequestID: "sub-stop"}, "project_update", false, projectArgs{
		Project:     proj.ID,
		Description: new("stale-stop"),
		Workdir:     &ProjectWorkdir{RunnerID: "local", Path: nextDir},
	})
	if hookCalls != 1 || err == nil || !strings.Contains(err.Error(), "bot tool not allowed here") {
		t.Fatalf("stop TOCTOU: hookCalls=%d err=%v", hookCalls, err)
	}
	assertUnchanged(t)

	// Sub-scenario 2a: channels.version increments mid-flight (without touching channel_revoked).
	channelCtx := func(version int64) string {
		return fmt.Sprintf(`{"channelId":"proj-tg","targetId":%d,"bindingVersion":%d,"accountId":"123"}`, proj.MainSessionID, version)
	}
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "sub-ver", SessionID: proj.MainSessionID, Content: "update", Attachments: "null",
		Origin: "telegram:7", ChannelContext: channelCtx(1), Source: db.SourceUser, CreatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
	hookCalls = 0
	botsSvc.ResolveWorkdirPath = func(_ context.Context, _, _, path string) (string, error) {
		hookCalls++
		if _, err := conn.ExecContext(ctx, "UPDATE channels SET version = version + 1 WHERE id = 'proj-tg'"); err != nil {
			return "", err
		}
		return path, nil
	}
	_, err = tools.project(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: 42, SourceRequestID: "sub-ver"}, "project_update", false, projectArgs{
		Project:     proj.ID,
		Description: new("stale-ver"),
		Workdir:     &ProjectWorkdir{RunnerID: "local", Path: nextDir},
	})
	if hookCalls != 1 || err == nil || !strings.Contains(err.Error(), "bot tool not allowed here") || !errors.Is(err, session.ErrChannelUnauthorized) {
		t.Fatalf("version TOCTOU: hookCalls=%d err=%v", hookCalls, err)
	}
	assertUnchanged(t)

	// Sub-scenario 2b: channel_revoked flips mid-flight on a matching version-2 submission.
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "sub-rev", SessionID: proj.MainSessionID, Content: "update", Attachments: "null",
		Origin: "telegram:7", ChannelContext: channelCtx(2), Source: db.SourceUser, CreatedAt: 3,
	}); err != nil {
		t.Fatal(err)
	}
	hookCalls = 0
	botsSvc.ResolveWorkdirPath = func(_ context.Context, _, _, path string) (string, error) {
		hookCalls++
		if _, err := conn.ExecContext(ctx, "UPDATE submissions SET channel_revoked = 1 WHERE id = 'sub-rev'"); err != nil {
			return "", err
		}
		return path, nil
	}
	_, err = tools.project(ctx, engine.TaskContext{BotID: "coordinator", ConversationID: 42, SourceRequestID: "sub-rev"}, "project_update", false, projectArgs{
		Project:     proj.ID,
		Description: new("stale-rev"),
		Workdir:     &ProjectWorkdir{RunnerID: "local", Path: nextDir},
	})
	if hookCalls != 1 || err == nil || !strings.Contains(err.Error(), "bot tool not allowed here") || !errors.Is(err, session.ErrChannelUnauthorized) {
		t.Fatalf("revoked TOCTOU: hookCalls=%d err=%v", hookCalls, err)
	}
	assertUnchanged(t)
}
