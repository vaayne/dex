package automation_test

import (
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/engine"
)

type isolationFixture struct {
	*routineFixture
	tools *automation.ToolService
	p1    string
	p2    string
}

func newIsolationFixture(t *testing.T) *isolationFixture {
	t.Helper()
	f := newRoutineFixture(t)
	ctx := t.Context()
	exec := func(withTx bool, stmts ...string) {
		t.Helper()
		if !withTx {
			for _, stmt := range stmts {
				if _, err := f.conn.ExecContext(ctx, stmt); err != nil {
					t.Fatalf("execute %s: %v", stmt, err)
				}
			}
			return
		}
		tx, err := f.conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
			t.Fatal(err)
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("execute %s: %v", stmt, err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	exec(false, `INSERT INTO bots (id,name,model_provider,model_id,created_at) VALUES
		('coordinator','Coordinator','faux','echo',1),
		('coder','Coder','faux','echo',1),
		('profile','Profile','faux','echo',1)`)
	exec(true,
		`INSERT INTO sessions (id, bot_id, project_id, channel_key, title, execution_id, created_at) VALUES
			(201,'coordinator','proj-one','project:proj-one','Project One',NULL,1),
			(202,'coordinator','proj-two','project:proj-two','Project Two',NULL,1),
			(211,'coder','proj-one','chat:coder-one','Coder One',1001,1),
			(212,'coder','proj-two','chat:coder-two','Coder Two',1002,1),
			(221,'coordinator','proj-one','chat:coord-one','Coordinator One',1003,1),
			(222,'coordinator','proj-two','chat:coord-two','Coordinator Two',1004,1),
			(231,'coordinator',NULL,'chat:legacy','Legacy Profile',1005,1),
			(241,'a',NULL,'chat:normal','Normal Bot',1006,1)`,
		`INSERT INTO projects (id, name, instructions, main_session_id, workdir, creation_hash, created_at, updated_at) VALUES
			('proj-one','Project One','',201,'{"runnerId":"local","path":""}',X'',1,1),
			('proj-two','Project Two','',202,'{"runnerId":"local","path":""}',X'',1,1)`,
		`INSERT INTO session_storage (session_id, storage_key, project_id) VALUES (231,'profile','bot:coordinator')`,
	)
	exec(false, `INSERT INTO submissions (id, session_id, content, status, created_at, source, origin, attachments) VALUES
		('src-coord-p1',221,'check','pending',1,'user','web','null'),
		('src-coord-p2',222,'check','pending',1,'user','web','null'),
		('src-coder-p1',211,'check','pending',1,'user','web','null'),
		('src-coder-p2',212,'check','pending',1,'user','web','null'),
		('src-legacy',231,'check','pending',1,'user','web','null'),
		('src-normal',241,'check','pending',1,'user','web','null')`)
	return &isolationFixture{
		routineFixture: f,
		tools:          automation.NewToolService(f.conn, f.routines, f.sessions.WakeSession),
		p1:             "proj-one",
		p2:             "proj-two",
	}
}

func createIsolationAutomation(t *testing.T, f *isolationFixture, bot, project, name string) automation.Automation {
	t.Helper()
	in := automation.Input{
		ProjectID: project, Name: name, Prompt: "Check " + name,
		Schedule: automation.Schedule{Kind: "every", Minutes: 5}, TimeZone: "UTC", Session: "new", Enabled: true,
	}
	a, err := f.routines.Create(t.Context(), bot, in)
	if err != nil {
		t.Fatalf("create automation for %s/%s: %v", bot, project, err)
	}
	return a
}

type isolationCounts struct {
	runs, submissions, operations int
	name                          string
	updated                       int64
}

func isolationSnapshot(t *testing.T, f *isolationFixture, automationID string) isolationCounts {
	t.Helper()
	var c isolationCounts
	for q, dst := range map[string]*int{
		`SELECT count(*) FROM automation_runs`: &c.runs,
		`SELECT count(*) FROM submissions`:     &c.submissions,
		`SELECT count(*) FROM operations`:      &c.operations,
	} {
		if err := f.conn.QueryRowContext(t.Context(), q).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.conn.QueryRowContext(t.Context(), `SELECT name, updated_at FROM automations WHERE id=?`, automationID).Scan(&c.name, &c.updated); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAutomationToolsIsolateProjectScopes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bot      string
		context  engine.TaskContext
		listWant []string // names created in the caller scope, in addition to own
		deny     string
		allowed  string
	}{
		{
			name: "fresh projects share coordinator",
			bot:  "coordinator",
			context: engine.TaskContext{
				BotID: "coordinator", ConversationID: 1003, SourceRequestID: "src-coord-p1",
			},
			deny:    "coord-two",
			allowed: "coord-one",
		},
		{
			name: "two projects share coder",
			bot:  "coder",
			context: engine.TaskContext{
				BotID: "coder", ConversationID: 1001, SourceRequestID: "src-coder-p1",
			},
			deny:    "coder-two",
			allowed: "coder-one",
		},
		{
			name: "legacy projectless delegate keeps projectless scope",
			bot:  "profile",
			context: engine.TaskContext{
				BotID: "profile", ConversationID: 1005, SourceRequestID: "src-legacy",
			},
			deny:    "legacy-project",
			allowed: "legacy-none",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIsolationFixture(t)
			ctx := t.Context()
			var one, denied automation.Automation
			if tc.bot == "profile" {
				// The legacy delegate has no Project: its own automation is projectless
				// and one created inside a Project is out of scope.
				one = createIsolationAutomation(t, f, tc.bot, "", tc.allowed)
				denied = createIsolationAutomation(t, f, tc.bot, f.p1, tc.deny)
			} else {
				one = createIsolationAutomation(t, f, tc.bot, f.p1, tc.allowed)
				denied = createIsolationAutomation(t, f, tc.bot, f.p2, tc.deny)
			}
			list, err := f.tools.List(ctx, tc.context)
			if err != nil {
				t.Fatal(err)
			}
			gotList := make(map[string]bool, len(list))
			for _, item := range list {
				gotList[item.Name] = true
			}
			if !gotList[tc.allowed] || gotList[tc.deny] {
				t.Fatalf("List = %+v, want only %q (not %q)", gotList, tc.allowed, tc.deny)
			}
			if _, err := f.tools.Get(ctx, tc.context, one.ID); err != nil {
				t.Fatalf("Get own automation: %v", err)
			}
			before := isolationSnapshot(t, f, denied.ID)
			if _, err := f.tools.Get(ctx, tc.context, denied.ID); !errors.Is(err, automation.ErrNotFound) {
				t.Fatalf("Get out-of-scope err = %v, want ErrNotFound", err)
			}
			rename := "mutated"
			updateCtx := tc.context
			updateCtx.Key = tc.context.BotID + "/isolation-update"
			if _, err := f.tools.Update(ctx, updateCtx, automation.ToolPatch{ID: denied.ID, Name: &rename}); !errors.Is(err, automation.ErrNotFound) {
				t.Fatalf("Update out-of-scope err = %v, want ErrNotFound", err)
			}
			runCtx := tc.context
			runCtx.Key = tc.context.BotID + "/isolation-run"
			if _, err := f.tools.Run(ctx, runCtx, denied.ID); !errors.Is(err, automation.ErrNotFound) {
				t.Fatalf("Run out-of-scope err = %v, want ErrNotFound", err)
			}
			after := isolationSnapshot(t, f, denied.ID)
			if after != before {
				t.Fatalf("rejected operations changed state: before=%+v after=%+v", before, after)
			}
		})
	}

	t.Run("ordinary projectless bot keeps original behavior", func(t *testing.T) {
		f := newIsolationFixture(t)
		ctx := t.Context()
		task := engine.TaskContext{BotID: "a", ConversationID: 1006, SourceRequestID: "src-normal"}
		none := createIsolationAutomation(t, f, "a", "", "normal-none")
		project := createIsolationAutomation(t, f, "a", f.p1, "normal-project")
		list, err := f.tools.List(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]bool, len(list))
		for _, item := range list {
			got[item.Name] = true
		}
		if !got[none.Name] || !got[project.Name] {
			t.Fatalf("ordinary bot List = %+v, want both %q and %q", got, none.Name, project.Name)
		}
		if _, err := f.tools.Get(ctx, task, project.ID); err != nil {
			t.Fatalf("ordinary bot Get: %v", err)
		}
		rename := "normal-project-renamed"
		updateTask := task
		updateTask.Key = "a/normal-update"
		if _, err := f.tools.Update(ctx, updateTask, automation.ToolPatch{ID: project.ID, Name: &rename}); err != nil {
			t.Fatalf("ordinary bot Update: %v", err)
		}
		runTask := task
		runTask.Key = "a/normal-run"
		if _, err := f.tools.Run(ctx, runTask, project.ID); err != nil {
			t.Fatalf("ordinary bot Run: %v", err)
		}
	})
}
