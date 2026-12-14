package session

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

func TestUserSessionCompactQueuesForAfterTheTurn(t *testing.T) {
	t.Parallel()
	// Given a parent run that asks to compact itself.
	r := startNative(t, "echo")
	parent, call := taskParent(t, r)
	call.Key = "bot/compact-1"
	queued, err := r.service.ToolSessionCompact(t.Context(), call, CompactArgs{Instructions: "keep the names"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(queued.Message, "queued") {
		t.Fatalf("result does not say the compaction waits: %+v", queued)
	}
	rows, err := r.q.ListSessionActions(t.Context(), parent)
	if err != nil || len(rows) != 1 {
		t.Fatalf("queued actions: %+v, %v", rows, err)
	}
	// When the queue applies while the turn is still pending, nothing runs.
	r.service.applySessionActions(t.Context(), parent)
	if rows, err = r.q.ListSessionActions(t.Context(), parent); err != nil || len(rows) != 1 {
		t.Fatalf("the action ran inside its own turn: %+v, %v", rows, err)
	}
	// A replay with the same arguments queues one action, and other arguments reuse no key.
	if _, err := r.service.ToolSessionCompact(t.Context(), call, CompactArgs{Instructions: "  keep the names  "}); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if _, err := r.service.ToolSessionCompact(t.Context(), call, CompactArgs{Instructions: "other"}); !errors.Is(err, ErrOperationID) {
		t.Fatalf("reused key: %v", err)
	}
	if rows, err = r.q.ListSessionActions(t.Context(), parent); err != nil || len(rows) != 1 {
		t.Fatalf("replays changed the queue: %+v, %v", rows, err)
	}
	// Then the turn settles, and the compaction runs once and leaves no row.
	if _, err := r.q.SettleSubmission(t.Context(), sqlc.SettleSubmissionParams{
		Status: "done", Answer: sql.NullString{String: "echo: delegate", Valid: true}, SettledAt: sql.NullInt64{Int64: 2, Valid: true}, ID: "source",
	}); err != nil {
		t.Fatal(err)
	}
	r.service.applySessionActions(t.Context(), parent)
	if rows, err = r.q.ListSessionActions(t.Context(), parent); err != nil || len(rows) != 0 {
		t.Fatalf("the action did not run: %+v, %v", rows, err)
	}
	// The compaction is the one of the durable operation key of this action.
	receipt, err := r.q.GetOperation(t.Context(), "bot/compact-1")
	if err != nil || receipt.Action != actionCompact || receipt.SessionID != parent {
		t.Fatalf("compaction receipt: %+v, %v", receipt, err)
	}
}

func TestUserSessionStopInterruptsAChild(t *testing.T) {
	t.Parallel()
	// Given a parent run and a child with a queued turn.
	r := startNative(t, "echo")
	parent, call := taskParent(t, r)
	child, err := r.service.ToolSessionNew(t.Context(), call, NewArgs{Title: "Child", Message: "work"})
	if err != nil {
		t.Fatal(err)
	}
	childID, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	// Stop refuses the calling session, because this turn would end before it applied.
	call.Key = "bot/stop-self"
	if _, err := r.service.ToolSessionStop(t.Context(), call, StopArgs{Session: strconv.FormatInt(parent, 10)}); !errors.Is(err, errActionSelf) {
		t.Fatalf("stop of the caller: %v", err)
	}
	// When Stop names the child, its queued turn is withdrawn at once.
	call.Key = "bot/stop-child"
	stopped, err := r.service.ToolSessionStop(t.Context(), call, StopArgs{Session: child.ID})
	if err != nil {
		t.Fatal(err)
	}
	if stopped.State != "idle" {
		t.Fatalf("stopped child: %+v", stopped)
	}
	pending, err := r.q.PendingCount(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("stopped child still has %d pending inputs", pending)
	}
	// Another conversation cannot stop a child of this one.
	if err := r.q.CreateBotIfMissing(t.Context(), sqlc.CreateBotIfMissingParams{ID: "other", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	other, err := r.service.Main(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	otherRef, err := r.service.createExecution(t.Context(), other.ID, "other", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "foreign", SessionID: other.ID, Content: "delegate", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	foreign := engine.TaskContext{BotID: "other", ConversationID: otherRef.ID, SourceRequestID: "foreign", Key: "other/stop"}
	if _, err := r.service.ToolSessionStop(t.Context(), foreign, StopArgs{Session: child.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign stop: %v", err)
	}
}

func TestAcpCompactKeepsTheAuthorityOfItsCaller(t *testing.T) {
	t.Parallel()
	// Given a parent session of a CLI provider.
	r := startNative(t, "echo")
	if _, err := r.conn.ExecContext(t.Context(), `INSERT INTO providers (id, name, api, command, created_at) VALUES ('cli', 'Local', 'acp', 'acp', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := r.q.UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{ID: "bot", Name: "Bot", ModelProvider: "cli", ModelID: "default", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	parent, call := taskParent(t, r)
	if err := r.q.SetSessionSettings(t.Context(), sqlc.SetSessionSettingsParams{ID: parent, BotID: "bot", ModelProvider: "cli", ModelID: "default", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	// A delegated turn is the caller, which is how a child asks on behalf of its parent.
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "delegated", SessionID: parent, Content: "compact yourself", Attachments: "null", Source: db.SourceParent, CreatedAt: 2}); err != nil {
		t.Fatal(err)
	}
	call.SourceRequestID = "delegated"
	// A delegated caller cannot make the next turn of the CLI an Owner turn.
	if _, err := r.service.ToolSessionCompact(t.Context(), call, CompactArgs{Session: "1"}); !errors.Is(err, ErrAcpCompactOwner) {
		t.Fatalf("delegated compaction of a CLI session: %v", err)
	}
	if rows, err := r.q.ListSessionActions(t.Context(), parent); err != nil || len(rows) != 0 {
		t.Fatalf("a refused compaction queued a row: %+v, %v", rows, err)
	}
	// The Owner reaches the CLI through the Web input that it could type itself.
	if err := r.service.Compact(t.Context(), "bot", parent, "keep the names", ""); err != nil {
		t.Fatal(err)
	}
	queued := compactInput(t, r, parent)
	if queued.Content != "/compact keep the names" || queued.Source != db.SourceUser || queued.Origin != "web" {
		t.Fatalf("compact input: %+v", queued)
	}
}

// compactInput reads the pending compact input of a session.
func compactInput(t *testing.T, r *nativeTest, session int64) sqlc.Submission {
	t.Helper()
	rows, err := r.q.ListPendingSubmissions(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if !strings.HasPrefix(row.ID, "compact:") || row.SessionID != session {
			continue
		}
		sub, err := r.q.GetSubmission(t.Context(), row.ID)
		if err != nil {
			t.Fatal(err)
		}
		return sub
	}
	t.Fatal("no compact input")
	return sqlc.Submission{}
}

func TestAcpCompactNeedsTheAdvertisedCommand(t *testing.T) {
	t.Parallel()
	commands := []engine.ACPCommand{{Name: "/clear"}, {Name: "compact"}}
	if !acceptsAcpCompact(commands) {
		t.Fatal("an advertised compact command was not found")
	}
	// A CLI that lists its commands without a compact command would read the prompt as text.
	if acceptsAcpCompact([]engine.ACPCommand{{Name: "/clear"}}) {
		t.Fatal("a CLI without a compact command was accepted")
	}
	// A CLI that lists no commands leaves the prompt to its adapter, like a typed input.
	if !acceptsAcpCompact(nil) {
		t.Fatal("a CLI that advertises no commands was rejected")
	}
}
