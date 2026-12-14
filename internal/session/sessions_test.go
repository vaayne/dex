package session

import (
	"database/sql"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

func taskParent(t *testing.T, r *nativeTest) (int64, engine.TaskContext) {
	t.Helper()
	c, err := r.service.Main(t.Context(), "bot")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := r.service.createExecution(t.Context(), c.ID, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "source", SessionID: c.ID, Content: "delegate", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c.ID, engine.TaskContext{BotID: "bot", ConversationID: ref.ID, SourceRequestID: "source", Key: "bot/spawn-1"}
}

func taskInput(t *testing.T, r *nativeTest, id string) sqlc.ListPendingSubmissionsRow {
	t.Helper()
	rows, err := r.q.ListPendingSubmissions(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("missing pending input %s", id)
	return sqlc.ListPendingSubmissionsRow{}
}

func TestUserSessionNewReplayKeepsIdentity(t *testing.T) {
	t.Parallel()
	// Given a parent run that calls session_new.
	r := startNative(t, "echo")
	parent, source := taskParent(t, r)
	first, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "One", Message: "one"})
	if err != nil {
		t.Fatal(err)
	}
	// When the same tool call runs again with other arguments.
	replay, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "Replay", Message: "different"})
	if err != nil {
		t.Fatal(err)
	}
	// Then the first child stays, with its own turn.
	if replay.ID != first.ID || replay.Title != "One" {
		t.Fatalf("replay changed the child: %+v, %+v", first, replay)
	}
	children, err := r.q.ListSessions(t.Context(), sqlc.ListSessionsParams{BotID: "bot", ParentID: sql.NullInt64{Int64: parent, Valid: true}, MaxRows: 20})
	if err != nil || len(children) != 1 {
		t.Fatalf("children: %+v, %v", children, err)
	}
	turn, err := r.q.GetTurn(t.Context(), turnID(source.Key))
	if err != nil || turn.Content != "one" || turn.Origin != "" {
		t.Fatalf("turn: %+v, %v", turn, err)
	}
	link, err := r.q.GetSubmission(t.Context(), turn.ID)
	if err != nil || link.Source != db.SourceParent || link.ParentRequestID.String != "source" || link.SessionID != children[0].ID || children[0].ParentID.Int64 != parent {
		t.Fatalf("parent link: %+v, %v", link, err)
	}
}

func TestUserSessionNewReplayKeepsTheSavedDirectory(t *testing.T) {
	t.Parallel()
	// Given a call that created a child in project A.
	r := startNative(t, "echo")
	parent, source := taskParent(t, r)
	a, b := t.TempDir(), t.TempDir()
	first, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "One", Message: "one", Cwd: a})
	if err != nil {
		t.Fatal(err)
	}
	// When the parent switches to project B and the same call runs again.
	if _, err := r.service.SetProject(t.Context(), "bot", parent, b); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"", b} {
		replay, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "One", Message: "one", Cwd: cwd})
		if err != nil {
			t.Fatal(err)
		}
		if replay.ID != first.ID {
			t.Fatalf("replay with cwd %q made another child: %+v", cwd, replay)
		}
	}
	// Then the child keeps project A, and no second child exists.
	id, err := strconv.ParseInt(first.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	child, err := r.q.GetSession(t.Context(), id)
	if err != nil || child.Cwd != a {
		t.Fatalf("child cwd = %q, want %q (%v)", child.Cwd, a, err)
	}
	children, err := r.q.ListSessions(t.Context(), sqlc.ListSessionsParams{BotID: "bot", ParentID: sql.NullInt64{Int64: parent, Valid: true}, MaxRows: 20})
	if err != nil || len(children) != 1 {
		t.Fatalf("children: %+v, %v", children, err)
	}
}

func TestUserSessionToolsStayWithinTheParent(t *testing.T) {
	t.Parallel()
	// Given a child of bot and a session of another bot.
	r := startNative(t, "echo")
	_, source := taskParent(t, r)
	child, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "One", Message: "one"})
	if err != nil {
		t.Fatal(err)
	}
	warmOtherBot(t, r)
	other, err := r.service.Main(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	// When another bot writes to the child, the child is not found. It can read the child.
	otherRef, err := r.service.createExecution(t.Context(), other.ID, "other", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: "other-source", SessionID: other.ID, Content: "go", Attachments: "null", Origin: "web", Source: db.SourceUser, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	foreign := engine.TaskContext{BotID: "other", ConversationID: otherRef.ID, SourceRequestID: "other-source", Key: "other/send"}
	if _, err := r.service.ToolSessionSend(t.Context(), foreign, SendArgs{ID: child.ID, Message: "hi"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign send: %v", err)
	}
	// Reading is open to any bot.
	if page, err := r.service.ToolSessionRead(t.Context(), foreign, ReadArgs{ID: child.ID}); err != nil || page.BotID != "bot" {
		t.Fatalf("foreign read: %+v, %v", page, err)
	}
	// A child can start and send to its own child but cannot send to itself.
	childID, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := r.q.GetSession(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	childRef, err := r.service.createExecution(t.Context(), conv.ID, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	asChild := engine.TaskContext{BotID: "bot", ConversationID: childRef.ID, SourceRequestID: turnID(source.Key), Key: "bot/child-new"}
	grandchild, err := r.service.ToolSessionNew(t.Context(), asChild, NewArgs{Title: "Grandchild", Message: "go"})
	if err != nil {
		t.Fatalf("child new: %v", err)
	}
	asChild.Key = "bot/child-send"
	if _, err := r.service.ToolSessionSend(t.Context(), asChild, SendArgs{ID: grandchild.ID, Message: "follow up"}); err != nil {
		t.Fatalf("send to grandchild: %v", err)
	}
	asChild.Key = "bot/child-send-self"
	if _, err := r.service.ToolSessionSend(t.Context(), asChild, SendArgs{ID: child.ID, Message: "no"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("send to self: %v", err)
	}
	// A child may read.
	if _, err := r.service.ToolSessionList(t.Context(), asChild, ListArgs{Scope: "all"}); err != nil {
		t.Fatalf("child list: %v", err)
	}
}

func TestUserConcurrentSessionForkWithOneKeyCreatesOneFork(t *testing.T) {
	t.Parallel()
	// Given a child that has a finished turn.
	r := startNative(t, "echo")
	parent, source := taskParent(t, r)
	child, err := r.service.ToolSessionNew(t.Context(), source, NewArgs{Title: "Child", Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.service.admit(t.Context(), taskInput(t, r, turnID(source.Key))); err != nil {
		t.Fatal(err)
	}
	awaitReceipt(t, r, turnID(source.Key))
	// When eight calls with the same key fork it at once.
	call := source
	call.Key = "bot/fork-one"
	start := make(chan struct{})
	refs := make(chan Ref, 8)
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			ref, err := r.service.ToolSessionFork(t.Context(), call, ForkArgs{ID: child.ID, Message: "fork work"})
			refs <- ref
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(refs)
	close(errs)
	// Then every call succeeds with the same fork, and the parent has the source child and one fork.
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]bool{}
	for ref := range refs {
		ids[ref.ID] = true
	}
	if len(ids) != 1 {
		t.Fatalf("the calls returned %d different forks: %v", len(ids), ids)
	}
	var count int
	if err := r.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sessions WHERE parent_id = ?`, parent).Scan(&count); err != nil || count != 2 {
		t.Fatalf("children of the parent: %d, %v", count, err)
	}
}

func TestUserChildSendReplayReturnsTheOriginalDestination(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	_, call := taskParent(t, r)
	// Given two children and one committed send to the first.
	first, err := r.service.ToolSessionNew(ctx, call, NewArgs{Title: "One", Message: "start"})
	if err != nil {
		t.Fatal(err)
	}
	call.Key = "bot/second"
	second, err := r.service.ToolSessionNew(ctx, call, NewArgs{Title: "Two", Message: "start"})
	if err != nil {
		t.Fatal(err)
	}
	call.Key = "bot/send"
	if _, err := r.service.ToolSessionSend(ctx, call, SendArgs{ID: first.ID, Message: "follow up"}); err != nil {
		t.Fatal(err)
	}
	// When a replay names the other child, it must not claim to have sent work there.
	got, err := r.service.ToolSessionSend(ctx, call, SendArgs{ID: second.ID, Message: "new work"})
	if err != nil || got.ID != first.ID {
		t.Fatalf("replayed destination: %+v, %v", got, err)
	}
	page, err := r.service.ToolSessionRead(ctx, call, ReadArgs{ID: second.ID})
	if err != nil || len(page.Turns) != 1 {
		t.Fatalf("other child: %+v, %v", page, err)
	}
}
