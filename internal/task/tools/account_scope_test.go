package tools

import (
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func TestUserCannotReadOrChangeAnotherUsersTasksFromSharedBot(t *testing.T) {
	t.Parallel()
	service, conn := openTools(t)
	ctx := t.Context()
	owner := toolCall("assignee", 1, "user", "owner-creates")
	private, err := service.New(ctx, owner, TaskNewArgs{Title: "Owner task", Note: "owner-private"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		UPDATE bots SET shareable=1 WHERE id='assignee';
		INSERT INTO users (id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','assignee',2);
		INSERT INTO resource_grants (kind,resource_id,user_id,granted_by,created_at) VALUES ('bot','assignee','member','owner',2);
		INSERT INTO bot_workspaces (user_id,bot_id,runtime_id) VALUES ('member','assignee','shared-member-runtime');
		INSERT INTO sessions (id,user_id,bot_id,channel_key,execution_id,created_at)
		  VALUES ((SELECT last_id+1 FROM session_id_watermark WHERE id=1),'member','assignee','main',1,2);
		INSERT INTO submissions (user_id, id,session_id,content,status,created_at,source,origin)
		  VALUES ('member', 'member-user',(SELECT last_id FROM session_id_watermark WHERE id=1),'x','pending',2,'user','web');
	`); err != nil {
		t.Fatal(err)
	}
	member := toolCall("shared-member-runtime", 1, "member-user", "member-input")
	if listed, err := service.List(ctx, member, TaskListArgs{}); err != nil || len(listed) != 0 {
		t.Errorf("shared Bot member list includes another user's Task: %+v, %v", listed, err)
	}
	for i, key := range []string{private.ID, private.Key} {
		read, err := service.Read(ctx, member, TaskReadArgs{ID: key})
		if !errors.Is(err, ErrInvalid) || read.ID != "" {
			t.Errorf("member read another user's Task by %q: %+v, %v", key, read, err)
		}
		updateCall := toolCall("shared-member-runtime", 1, "member-user", "update-"+string(rune('a'+i)))
		if _, err := service.Update(ctx, updateCall, TaskUpdateArgs{ID: key, Title: "Unauthorized edit"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("member edit by %q: %v", key, err)
		}
	}
	mine, err := service.New(ctx, member, TaskNewArgs{Title: "Member task"})
	if err != nil || mine.AssigneeBotID != "assignee" {
		t.Fatalf("member's own Task with default assignee: %+v, %v", mine, err)
	}
	q := sqlc.New(conn)
	row, err := q.GetTask(ctx, mine.ID)
	if err != nil || row.UserID != "member" {
		t.Fatalf("member's Task persisted under a different user: %+v, %v", row, err)
	}
	if listed, err := service.List(ctx, member, TaskListArgs{}); err != nil || len(listed) != 1 || listed[0].ID != mine.ID {
		t.Fatalf("member's own Task list: %+v, %v", listed, err)
	}
	own, err := service.Read(ctx, owner, TaskReadArgs{ID: private.ID})
	if err != nil || own.Title != "Owner task" || own.Goal != "owner-private" {
		t.Fatalf("owner's Task changed: %+v, %v", own, err)
	}
	if _, err := service.Read(ctx, owner, TaskReadArgs{ID: mine.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner can read member's Task: %v", err)
	}
	if count, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: "member", BotID: row.AssigneeBotID}); err != nil || count != "shared-member-runtime" {
		t.Fatalf("incorrect runtime %q for authorized shared Bot: %v", count, err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE resource_grants SET revoked_at=3 WHERE kind='bot' AND user_id='member'"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.New(ctx, toolCall("shared-member-runtime", 1, "member-user", "after-revoke"), TaskNewArgs{Title: "Denied"}); !errors.Is(err, tasksvc.ErrForbidden) && !errors.Is(err, ErrInvalid) {
		t.Fatalf("old shared input wrote after revoke: %v", err)
	}
	if _, err := service.List(ctx, member, TaskListArgs{}); err == nil {
		t.Fatal("old shared input retained tool access after revoke")
	}
	if detail, err := tasksvc.New(conn, nil).ForUser("member").Detail(ctx, mine.ID); err != nil || detail.Task.UserID != "member" {
		t.Fatalf("user cannot read personal Task using the application service after revoke: %+v, %v", detail, err)
	}
}
