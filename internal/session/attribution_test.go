package session

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

type attributionFixture struct {
	q   *sqlc.Queries
	svc *Service
}

func newAttributionFixture(t *testing.T) *attributionFixture {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetMaxOpenConns(1)
	if _, err := conn.ExecContext(t.Context(), `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	exec := func(stmts ...string) {
		t.Helper()
		tx, err := conn.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(t.Context(), stmt); err != nil {
				t.Fatalf("execute %s: %v", stmt, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	exec(
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES
			('coordinator','Coordinator','faux','echo',1),
			('coder','Coder','faux','echo',1),
			('helper','Helper','faux','echo',1),
			('other','Other','faux','echo',1)`,
		`INSERT INTO sessions (id, bot_id, project_id, channel_key, title, created_at, parent_id, forked_from) VALUES
			(101,'coordinator','proj-alpha','project:proj-alpha','Alpha',1,NULL,NULL),
			(102,'coordinator','proj-beta','project:proj-beta','Beta',1,NULL,NULL),
			(110,'coder','proj-alpha','chat:d1','Delivery',1,NULL,NULL),
			(111,'helper','proj-alpha','chat:c1','Child',1,110,NULL),
			(112,'other','proj-alpha','chat:g1','Grandchild',1,111,NULL),
			(113,'coder','proj-alpha','chat:f1','Managed fork active',1,NULL,110),
			(114,'coder','proj-alpha','chat:f2','Managed fork history',1,NULL,110),
			(115,'coder','proj-alpha','chat:f3','Ordinary fork',1,NULL,110),
			(116,'coder','proj-alpha','chat:p1','Project chat',1,NULL,NULL),
			(117,'coder',NULL,'chat:b1','Bot chat',1,NULL,NULL),
			(118,'coder','proj-alpha','chat:mp','Missing parent',1,9999,NULL),
			(119,'coder','proj-alpha','chat:cy1','Cycle 1',1,NULL,NULL),
			(120,'coder','proj-alpha','chat:cy2','Cycle 2',1,NULL,NULL),
			(121,'coder','proj-beta','chat:xp','Cross project child',1,110,NULL),
			(122,'coder','proj-alpha','chat:xtl','Cross project task',1,NULL,NULL),
			(123,'helper','proj-alpha','chat:wb','Wrong bot responsible',1,NULL,NULL),
			(124,'coder','proj-alpha','chat:ct','Conflicting task ancestor',1,110,NULL)`,
		`UPDATE sessions SET parent_id=120 WHERE id=119`,
		`UPDATE sessions SET parent_id=119 WHERE id=120`,
		`INSERT INTO projects (id, name, instructions, main_session_id, workdir, creation_hash, created_at, updated_at) VALUES
			('proj-alpha','Alpha','',101,'{"runnerId":"local","path":""}',X'',1,1),
			('proj-beta','Beta','',102,'{"runnerId":"local","path":""}',X'',1,1)`,
		`INSERT INTO tasks (id, number, project_id, assignee_bot_id, title, status, generation, responsible_session_id, runner_id, cwd, creator_kind, creator_id, created_at, updated_at) VALUES
			('task-t1',1,'proj-alpha','coder','Task One','in_progress',2,110,'local','/tmp/a','owner','',1,1),
			('task-beta',2,'proj-beta','coder','Task Beta','in_progress',1,122,'local','/tmp/b','owner','',1,1),
			('task-wb',3,'proj-alpha','coder','Task Wrong Bot','in_progress',1,123,'local','/tmp/c','owner','',1,1),
			('task-t2',4,'proj-alpha','coder','Task Two','done',1,NULL,'local','/tmp/d','owner','',1,1)`,
		`INSERT INTO task_sessions (task_id, session_id, linked_at) VALUES
			('task-t1',110,1),
			('task-t2',124,1)`,
		`INSERT INTO submissions (id, session_id, content, status, created_at, source, session_sender_id, attachments) VALUES
			('sub-d1',110,'work','pending',1,'task',NULL,'null'),
			('sub-f1',113,'fork active','pending',1,'parent',101,'null'),
			('sub-f2',114,'fork history','pending',1,'parent',101,'null'),
			('sub-p1',116,'chat','done',1,'user',NULL,'null'),
			('sub-b1',117,'chat','done',1,'user',NULL,'null'),
			('sub-q-main',101,'question','done',1,'user',NULL,'null'),
			('sub-q-c1',111,'question','done',1,'parent',NULL,'null')`,
		`INSERT INTO task_inputs (submission_id, task_id, generation) VALUES
			('sub-f1','task-t1',2),
			('sub-f2','task-t1',1)`,
		`INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, created_at)
			VALUES
			('q-main','coordinator',101,'sub-q-main','op-q-main','Which scope?','["A","B"]','open',500),
			('q-c1','helper',111,'sub-q-c1','op-q-c1','Need input?','["A","B"]','open',600)`,
	)
	return &attributionFixture{q: q, svc: &Service{q: q, db: conn}}
}

func TestResolveAttributionsMatrix(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newAttributionFixture(t)

	ids := []int64{101, 110, 111, 112, 113, 114, 115, 116, 117, 118, 119, 120, 121, 122, 123, 124}
	attrs, err := ResolveAttributionsIn(ctx, f.q, ids)
	if err != nil {
		t.Fatal(err)
	}
	check := func(id int64, want Attribution) {
		t.Helper()
		got, ok := attrs[id]
		if !ok {
			t.Fatalf("missing attribution for session %d", id)
		}
		if got.RootKind != want.RootKind || got.RootSessionID != want.RootSessionID ||
			got.EffectiveParentID != want.EffectiveParentID || got.ProjectID != want.ProjectID ||
			got.ExecutorBotID != want.ExecutorBotID || got.OwnerBotID != want.OwnerBotID ||
			got.IsProjectMain != want.IsProjectMain || got.TaskID != want.TaskID ||
			got.TaskKey != want.TaskKey || got.ActiveDelivery != want.ActiveDelivery ||
			got.Conflict != want.Conflict || got.ConflictReason != want.ConflictReason {
			t.Errorf("session %d attribution = %+v, want %+v", id, got, want)
		}
	}
	check(110, Attribution{SessionID: 110, RootKind: RootTask, RootSessionID: 110, ProjectID: "proj-alpha", ExecutorBotID: "coder", OwnerBotID: "coordinator", TaskID: "task-t1", TaskKey: "T-1", ActiveDelivery: true})
	check(111, Attribution{SessionID: 111, RootKind: RootTask, RootSessionID: 110, EffectiveParentID: 110, ProjectID: "proj-alpha", ExecutorBotID: "helper", OwnerBotID: "coordinator", TaskID: "task-t1", TaskKey: "T-1", ActiveDelivery: true})
	check(112, Attribution{SessionID: 112, RootKind: RootTask, RootSessionID: 110, EffectiveParentID: 111, ProjectID: "proj-alpha", ExecutorBotID: "other", OwnerBotID: "coordinator", TaskID: "task-t1", TaskKey: "T-1", ActiveDelivery: true})
	check(113, Attribution{SessionID: 113, RootKind: RootTask, RootSessionID: 113, ProjectID: "proj-alpha", ExecutorBotID: "coder", OwnerBotID: "coordinator", TaskID: "task-t1", TaskKey: "T-1", ActiveDelivery: true})
	check(114, Attribution{SessionID: 114, RootKind: RootTask, RootSessionID: 114, ProjectID: "proj-alpha", ExecutorBotID: "coder", OwnerBotID: "coordinator", TaskID: "task-t1", TaskKey: "T-1"})
	check(115, Attribution{SessionID: 115, RootKind: RootProject, RootSessionID: 115, ProjectID: "proj-alpha", ExecutorBotID: "coder", OwnerBotID: "coordinator"})
	check(116, Attribution{SessionID: 116, RootKind: RootProject, RootSessionID: 116, ProjectID: "proj-alpha", ExecutorBotID: "coder", OwnerBotID: "coordinator"})
	check(117, Attribution{SessionID: 117, RootKind: RootBot, RootSessionID: 117, ExecutorBotID: "coder", OwnerBotID: "coder"})
	check(101, Attribution{SessionID: 101, RootKind: RootProject, RootSessionID: 101, ProjectID: "proj-alpha", ExecutorBotID: "coordinator", OwnerBotID: "coordinator", IsProjectMain: true})
	check(118, Attribution{SessionID: 118, RootKind: RootConflict, RootSessionID: 118, ProjectID: "proj-alpha", ExecutorBotID: "coder", Conflict: true, ConflictReason: "missing_parent"})
	check(119, Attribution{SessionID: 119, RootKind: RootConflict, RootSessionID: 119, ProjectID: "proj-alpha", ExecutorBotID: "coder", Conflict: true, ConflictReason: "parent_cycle"})
	check(120, Attribution{SessionID: 120, RootKind: RootConflict, RootSessionID: 120, ProjectID: "proj-alpha", ExecutorBotID: "coder", Conflict: true, ConflictReason: "parent_cycle"})
	check(121, Attribution{SessionID: 121, RootKind: RootConflict, RootSessionID: 121, ProjectID: "proj-beta", ExecutorBotID: "coder", Conflict: true, ConflictReason: "cross_project_parent"})
	check(122, Attribution{SessionID: 122, RootKind: RootConflict, RootSessionID: 122, ProjectID: "proj-alpha", ExecutorBotID: "coder", Conflict: true, ConflictReason: "cross_project_task_link"})
	check(123, Attribution{SessionID: 123, RootKind: RootConflict, RootSessionID: 123, ProjectID: "proj-alpha", ExecutorBotID: "helper", Conflict: true, ConflictReason: "responsible_bot_mismatch"})
	check(124, Attribution{SessionID: 124, RootKind: RootConflict, RootSessionID: 124, ProjectID: "proj-alpha", ExecutorBotID: "coder", Conflict: true, ConflictReason: "conflicting_ancestor_task"})
}

func TestAttributionProjectionsAndControlTargetRejectCrossProjectChild(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newAttributionFixture(t)

	list, err := f.svc.ListWork(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[int64]Session, len(list))
	for _, c := range list {
		byID[c.ID] = c
	}
	for _, id := range []int64{110, 111, 112, 113, 114, 115, 116, 117, 121, 124} {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("ListWork missing session %d", id)
		}
		if c.Attribution.SessionID != id {
			t.Fatalf("session %d attribution missing: %+v", id, c.Attribution)
		}
		if c.ParentID != c.Attribution.EffectiveParentID {
			t.Errorf("session %d ParentID = %d, want effective %d", id, c.ParentID, c.Attribution.EffectiveParentID)
		}
		if c.Attribution.Conflict && (c.TaskKey != "" || c.TaskTitle != "" || c.ParentID != 0) {
			t.Errorf("conflict session %d leaked raw association: %+v", id, c)
		}
		if !c.Attribution.Conflict && c.TaskKey != c.Attribution.TaskKey {
			t.Errorf("session %d TaskKey = %q, want %q", id, c.TaskKey, c.Attribution.TaskKey)
		}
	}

	got, err := f.svc.Get(ctx, "coder", 110)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskKey != "T-1" || got.Attribution.RootKind != RootTask || got.Attribution.OwnerBotID != "coordinator" {
		t.Fatalf("Get delivery = %+v", got)
	}
	child, err := f.svc.Get(ctx, "helper", 111)
	if err != nil {
		t.Fatal(err)
	}
	if child.TaskKey != "T-1" || child.ParentID != 110 {
		t.Fatalf("Get child = %+v", child)
	}
	conflict, err := f.svc.Get(ctx, "coder", 118)
	if err != nil {
		t.Fatal(err)
	}
	if !conflict.Attribution.Conflict || conflict.TaskKey != "" || conflict.ParentID != 0 {
		t.Fatalf("Get conflict = %+v", conflict)
	}

	// Pending work on a cross-project conflicting child must not expose its raw ParentID on Board.
	if _, err := f.svc.db.ExecContext(ctx, `INSERT INTO submissions (id, session_id, source, content, status, created_at) VALUES ('sub-121-pending', 121, 'parent', 'work', 'pending', 5)`); err != nil {
		t.Fatal(err)
	}

	board, err := f.svc.BoardSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var main, childQ, conflictBoard *Session
	for i := range board {
		switch board[i].ID {
		case 101:
			main = &board[i]
		case 111:
			childQ = &board[i]
		case 121:
			conflictBoard = &board[i]
		}
	}
	if main == nil || main.Question == nil || !main.Attribution.IsProjectMain || main.ProjectID != "proj-alpha" || main.TaskKey != "" {
		t.Fatalf("BoardSessions Project Main = %+v", main)
	}
	if childQ == nil || childQ.Question == nil || childQ.Attribution.RootKind != RootTask || childQ.TaskKey != "T-1" {
		t.Fatalf("BoardSessions child question = %+v", childQ)
	}
	if conflictBoard == nil || !conflictBoard.Attribution.Conflict || conflictBoard.ParentID != 0 {
		t.Fatalf("BoardSessions conflicting cross-project child kept raw ParentID: %+v", conflictBoard)
	}

	caller, err := f.q.GetSession(ctx, 110)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.controlTarget(ctx, f.q, caller, sqlc.Submission{}, strconv.FormatInt(121, 10)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-project child controlTarget err = %v, want ErrNotFound", err)
	}
	allowed, err := f.svc.controlTarget(ctx, f.q, caller, sqlc.Submission{}, strconv.FormatInt(111, 10))
	if err != nil || allowed.session.ID != 111 {
		t.Fatalf("same-project child controlTarget = %+v, %v", allowed, err)
	}
}
