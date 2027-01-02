package bot_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/task"
)

func TestPreviewConversion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	q := sqlc.New(c)
	s := bot.New(q, c, new(sync.Mutex), nil)
	b, err := s.CreateBot(ctx, bot.Patch{Name: new("Research")})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Research", "Research (2)"} {
		if _, err := s.CreateProject(ctx, nil, bot.ProjectPatch{Name: &name}); err != nil {
			t.Fatal(err)
		}
	}
	c.SetMaxOpenConns(1)
	if _, err := c.ExecContext(ctx, "PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"coordinator", "default"} {
		if _, err := s.PreviewConversion(ctx, id); !errors.Is(err, db.ErrDefaultBot) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	p, err := s.PreviewConversion(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.ProjectName != "Research (3)" || p.MainSessionID != 0 || p.Digest == "" {
		t.Fatalf("preview=%+v", p)
	}
	again, err := s.PreviewConversion(ctx, b.ID)
	if err != nil || again != p {
		t.Fatalf("repeat=%+v err=%v", again, err)
	}
}

func TestConfirmConversion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	s := bot.New(sqlc.New(c), c, new(sync.Mutex), nil)
	b, err := s.CreateBot(ctx, bot.Patch{Name: new("Research")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PreviewConversion(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := uuid.NewV7().String()
	if _, err := s.CreateProject(ctx, nil, bot.ProjectPatch{Name: &b.Name}); err != nil {
		t.Fatal(err)
	}
	current, err := s.PreviewConversion(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			receipt, err := s.ConfirmConversion(ctx, b.ID, request, p.Digest)
			if err != nil || receipt.Phase != "expired" || receipt.RequestID != request || receipt.ProjectName != "Research (2)" {
				t.Errorf("receipt=%+v err=%v", receipt, err)
			}
		})
	}
	wg.Wait()
	if _, err := s.ConfirmConversion(ctx, b.ID, request, current.Digest); !errors.Is(err, bot.ErrProjectConflict) {
		t.Fatalf("different digest: %v", err)
	}
	fresh, err := s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), current.Digest)
	if err != nil || fresh.Phase != "draining" {
		t.Fatalf("fresh %+v %v", fresh, err)
	}
	if _, err := s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), current.Digest); !errors.Is(err, bot.ErrProjectConflict) {
		t.Fatalf("duplicate source: %v", err)
	}
}

func TestResumeConversion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	open := func() (*bot.Service, *sqlc.Queries, func()) {
		c, err := db.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		q := sqlc.New(c)
		return bot.New(q, c, new(sync.Mutex), nil), q, func() {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	s, q, closeDB := open()
	b, err := s.CreateBot(ctx, bot.Patch{Name: new("Research"), Instructions: new("private instructions")})
	if err != nil {
		t.Fatal(err)
	}
	main, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: b.ID, ChannelKey: "main"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PreviewConversion(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := uuid.NewV7().String()
	_, err = s.ConfirmConversion(ctx, b.ID, request, p.Digest)
	if err != nil {
		t.Fatal(err)
	}
	// A changed configuration requires a fresh confirmation.
	b.Instructions = "edited while draining"
	if err := s.SaveBot(ctx, b.ID, b, bot.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = s.ResumeConversions(ctx); err != nil {
		t.Fatal(err)
	}
	if old, err := s.Conversion(ctx, request); err != nil || old.Phase != "expired" {
		t.Fatalf("stale receipt %+v %v", old, err)
	}
	p, err = s.PreviewConversion(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	request = uuid.NewV7().String()
	receipt, err := s.ConfirmConversion(ctx, b.ID, request, p.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetExecutionProfile(ctx, b.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("public Bot also has a project profile: %v", err)
	}
	for _, id := range []string{"queued-one", "queued-two"} {
		if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: id, SessionID: main.ID, Source: db.SourceUser, Origin: "web", Attachments: "[]", Content: id}); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := q.ListPendingSubmissions(ctx, main.ID); err != nil || len(rows) != 0 {
		t.Fatalf("admission before conversion: %+v %v", rows, err)
	}
	closeDB()
	s, _, closeDB = open()
	if err := s.ResumeConversions(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after the transfer commit and before admission wakes.
	closeDB()
	s, q, closeDB = open()
	defer closeDB()
	if err := s.ResumeConversions(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, err := q.ListPendingSubmissions(ctx, main.ID); err != nil || len(rows) != 2 || rows[0].ID != "queued-one" || rows[1].ID != "queued-two" || rows[0].BotID != "coordinator" {
		t.Fatalf("released inputs: %+v %v", rows, err)
	}
	project, err := s.Project(ctx, receipt.ProjectID)
	if err != nil || project.MainSessionID != main.ID {
		t.Fatalf("project=%+v err=%v", project, err)
	}
	if _, err := q.GetBot(ctx, b.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("source remains: %v", err)
	}
	if _, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: b.ID, ChannelKey: "main"}); err == nil {
		t.Fatal("recreated the source Main")
	}
	profile, err := q.GetExecutionProfile(ctx, b.ID)
	if err != nil || profile.Instructions != b.Instructions {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
	replay, err := s.ConfirmConversion(ctx, b.ID, request, p.Digest)
	if err != nil || replay.Phase != "complete" || replay.ProjectID != project.ID {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestConvertedProjectBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	q := sqlc.New(conn)
	s := bot.New(q, conn, new(sync.Mutex), nil)
	b, err := s.CreateBot(ctx, bot.Patch{Name: new("Research"), Instructions: new("retained")})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(ctx, nil, bot.ProjectPatch{Name: new("Existing")})
	if err != nil {
		t.Fatal(err)
	}
	for i, project := range []string{"", other.ID} {
		_, err = q.CreateTask(ctx, sqlc.CreateTaskParams{ID: []string{"private", "existing"}[i], BotID: b.ID, Title: "test", Number: int64(i + 1), Status: "ready", CreatorKind: "owner", ProjectID: sql.NullString{String: project, Valid: project != ""}})
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO plugins(name,enabled) VALUES ('sample',1)")
	grant := func(name string) {
		exec("INSERT INTO bot_plugin_tools VALUES (?,'sample',?)", b.ID, name)
		exec("INSERT INTO mcp_servers(bot_id,name,config,position,updated_at) VALUES (?,?,'{}',1,1)", b.ID, name)
		exec("INSERT INTO vault_entries VALUES ('agent',?,?,x'00',1)", b.ID, name)
	}
	grant("prior")
	// A native child without a business Session must follow its owner into the existing Project.
	exec(`INSERT INTO exec_record_ids VALUES (101,'conversation'),(102,'conversation'),(103,'conversation')`)
	exec(`INSERT INTO exec_conversations(id,owner_conversation_id,record) VALUES (101,NULL,'{"id":101}'),(102,101,'{"id":102}'),(103,NULL,'{"id":103}')`)
	exec(`INSERT INTO conversation_owners VALUES (101,?,0),(102,?,0),(103,?,0)`, b.ID, b.ID, b.ID)
	exec(`INSERT INTO sessions(id,bot_id,channel_key,project_id,execution_id,created_at) VALUES (201,?,'chat:demo',?,101,0)`, b.ID, other.ID)
	exec("INSERT INTO sessions(id,bot_id,channel_key,runner_id,cwd,created_at) VALUES (202,?,'main','remote','/fixture',0)", b.ID)
	exec("INSERT INTO exec_record_ids VALUES (104,'conversation')")
	exec(`INSERT INTO exec_conversations(id,record) VALUES (104,'{"id":104}')`)
	exec("INSERT INTO conversation_owners VALUES (104,'coordinator',0)")
	exec(`INSERT INTO sessions(id,bot_id,channel_key,parent_id,cwd,execution_id,created_at) VALUES
 (203,'coordinator','chat:legacy',202,'/legacy',NULL,0),
 (204,'coordinator','chat:local',203,'',104,0)`)
	p, err := s.PreviewConversion(ctx, b.ID)
	if err != nil || p.MainSessionID != 202 {
		t.Fatalf("preview %+v %v", p, err)
	}
	job, err := s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), p.Digest)
	if err != nil {
		t.Fatal(err)
	}
	exec("CREATE TRIGGER fail_transfer BEFORE DELETE ON bots BEGIN SELECT RAISE(ABORT,'synthetic crash'); END")
	if err := s.ResumeConversions(ctx); err == nil {
		t.Fatal("expected rollback")
	}
	if _, err := q.GetBot(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetProject(ctx, job.ProjectID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("partial project: %v", err)
	}
	if c, err := q.GetSession(ctx, 203); err != nil || c.ProjectID.Valid || c.RunnerID != "" {
		t.Fatal("failed transfer changed descendant")
	}
	if r, err := s.Conversion(ctx, job.RequestID); err != nil || r.InstructionsOwned.Valid {
		t.Fatal("failed transfer acquired instructions")
	}
	exec("DROP TRIGGER fail_transfer")
	exec(`UPDATE exec_conversations SET record='{"id":102,"parent":{"conversationId":103}}' WHERE id=102`)
	if err = s.ResumeConversions(ctx); !errors.Is(err, bot.ErrProjectConflict) {
		t.Fatalf("cross-project edges: %v", err)
	}
	if got, err := s.Conversion(ctx, job.RequestID); err != nil || got.Phase != "expired" {
		t.Fatalf("conflict receipt %s: %v", got.Phase, err)
	}
	exec(`UPDATE exec_conversations SET record='{"id":102}' WHERE id=102`)
	job, err = s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), p.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeConversions(ctx); err != nil {
		t.Fatal(err)
	}
	dest, err := q.GetProject(ctx, job.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if dest.Instructions != b.Instructions || !dest.Workdir.Valid {
		t.Fatal("retry lost defaults")
	}
	for id, want := range map[int64]string{201: "", 202: "remote", 203: "local", 204: "local"} {
		c, err := q.GetSession(ctx, id)
		if err != nil || c.RunnerID != want || id == 203 && c.Cwd != "/legacy" {
			t.Fatalf("session %d runner=%q err=%v", id, c.RunnerID, err)
		}
	}
	coordinator, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "coordinator", ChannelKey: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for key, main := range map[string]int64{"private": dest.MainSessionID, "existing": other.MainSessionID} {
		item, err := q.GetTask(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{dest.MainSessionID, other.MainSessionID, coordinator.ID} {
			c, err := q.GetSession(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			actor, err := task.BotForInput(ctx, q, c, sqlc.Submission{ID: "input"})
			if err != nil {
				t.Fatal(err)
			}
			role, err := task.CanAct(ctx, q, actor, db.SourceUser, item)
			if err != nil || (role == task.RoleManager) != (main == id) {
				t.Fatalf("task %s session %d role %v err %v", key, id, role, err)
			}
		}
	}
	var runtime string
	if err := conn.QueryRowContext(ctx, "SELECT runtime_key FROM project_runtimes WHERE project_id=?", other.ID).Scan(&runtime); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{101: runtime, 102: runtime, 103: b.ID} {
		if got, err := q.ConversationRuntime(ctx, id); err != nil || got != want {
			t.Fatalf("conversation %d runtime %q want %q: %v", id, got, want, err)
		}
	}
	grant("later")
	check := func(want int) {
		t.Helper()
		grants, err := q.ListBotToolPlugins(ctx, runtime)
		if err != nil || len(grants) != want || want > 0 && grants[0].ToolName != "prior" {
			t.Fatalf("plugin grants %+v %v", grants, err)
		}
		servers, err := q.ListMCPServers(ctx, runtime)
		if err != nil || len(servers) != want || want > 0 && servers[0].Name != "prior" {
			t.Fatalf("server count %d %v", len(servers), err)
		}
		refs, err := q.RuntimeVaultEntries(ctx, runtime)
		if err != nil || len(refs) != want || want > 0 && refs[0].Name != "prior" {
			t.Fatalf("reference count %d %v", len(refs), err)
		}
	}
	check(1)
	exec("DELETE FROM bot_plugin_tools WHERE tool_name='prior'")
	exec("DELETE FROM mcp_servers WHERE name='prior'")
	exec("DELETE FROM vault_entries WHERE name='prior'")
	check(0)
	grant("prior")
	check(0)
}

func TestConversionKeepsEventOwnershipAndDeliverySeparate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	q := sqlc.New(conn)
	s := bot.New(q, conn, new(sync.Mutex), nil)
	create := func(name string) string {
		t.Helper()
		b, err := s.CreateBot(ctx, bot.Patch{Name: &name})
		if err != nil {
			t.Fatal(err)
		}
		return b.ID
	}
	owner, target := create("Collector"), create("Reader")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO plugins(name,enabled) VALUES ('sample',1)")
	exec(`INSERT INTO event_subscriptions(id,plugin_name,name,enabled,config,bot_id,notify_bot_id,mode,consumed_seq,poll_cursor)
 VALUES ('feed','sample','Feed',1,'{}',?,?,'realtime',7,'[7]')`, owner, target)
	exec(`INSERT INTO event_batches(id,subscription_id,event_ids,last_event_seq,report_event_ids,created_at)
 VALUES ('batch','feed','["eight"]',8,'["eight"]',1)`)
	keys := map[string]string{owner: "event:feed", target: db.EventChannel("feed", owner, target)}
	ids := map[string]int64{}
	for profile, key := range keys {
		c, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: profile, ChannelKey: key})
		if err != nil {
			t.Fatal(err)
		}
		ids[profile] = c.ID
	}
	// Convert the destination first. The ordinary deletion trigger would
	// settle the batch and silently change the subscription to collect.
	for _, profile := range []string{target, owner} {
		p, err := s.PreviewConversion(ctx, profile)
		if err != nil {
			t.Fatal(err)
		}
		job, err := s.ConfirmConversion(ctx, profile, uuid.NewV7().String(), p.Digest)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ResumeConversions(ctx); err != nil {
			t.Fatal(err)
		}
		c, err := q.GetProfileSession(ctx, sqlc.GetProfileSessionParams{Profile: profile, Channel: keys[profile]})
		if err != nil || c.ID != ids[profile] || c.ProjectID.String != job.ProjectID || c.BotID != "coordinator" {
			t.Fatalf("session %+v %v", c, err)
		}
		var count int
		err = conn.QueryRowContext(ctx, `SELECT count(*) FROM event_subscriptions s JOIN event_batches b ON b.subscription_id=s.id
 WHERE s.bot_id=? AND s.notify_bot_id=? AND s.mode='realtime' AND s.enabled=1 AND s.consumed_seq=7 AND s.poll_cursor='[7]'
 AND b.id='batch' AND b.settled_at IS NULL AND b.report_event_ids='["eight"]' AND b.last_event_seq=8`, owner, target).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("lost subscription or report: %d %v", count, err)
		}
	}
}

func TestUserCancelsOrRetriesConversion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	c, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	q := sqlc.New(c)
	s := bot.New(q, c, new(sync.Mutex), nil)
	b, err := s.CreateBot(ctx, bot.Patch{Name: new("Lab")})
	if err != nil {
		t.Fatal(err)
	}
	// Given one bound declaration, a replacement must invalidate the preview even at the same count.
	if _, err = c.ExecContext(ctx, "INSERT INTO mcp_servers(bot_id,name,config,position,updated_at) VALUES (?,'first','{}',0,1)", b.ID); err != nil {
		t.Fatal(err)
	}
	claim := func() sqlc.ProjectConversion {
		t.Helper()
		p, err := s.PreviewConversion(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), p.Digest)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	stale := claim()
	if _, err = c.ExecContext(ctx, "UPDATE mcp_servers SET name='second' WHERE bot_id=?", b.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.ResumeConversions(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Conversion(ctx, stale.RequestID); err != nil || got.Phase != "expired" {
		t.Fatalf("expired %+v %v", got, err)
	}
	// When cancellation wins before the transaction, replay returns the same final state.
	cancelled := claim()
	for range 2 {
		if got, err := s.CancelConversion(ctx, cancelled.RequestID); err != nil || got.Phase != "cancelled" {
			t.Fatalf("cancel %+v %v", got, err)
		}
	}
	// Then cancellation after commit cannot undo ownership. Recovery finishes the same request.
	if _, err = c.ExecContext(ctx, `INSERT INTO automations(id,bot_id,name,prompt,schedule,time_zone,enabled,created_at,updated_at,cwd) VALUES('auto',?,'Daily','check','{}','UTC',1,1,1,'')`, b.ID); err != nil {
		t.Fatal(err)
	}
	if err = db.CheckDeleteBot(ctx, q, b.ID); !errors.Is(err, db.ErrBotBusy) {
		t.Fatalf("delete with automation: %v", err)
	}
	retry := claim()
	failure := errors.New("resource close failed")
	s.RefreshConverted = func(context.Context, string, []int64) error { return failure }
	if err = s.ResumeConversions(ctx); !errors.Is(err, failure) {
		t.Fatalf("refresh %v", err)
	}
	if got, err := s.CancelConversion(ctx, retry.RequestID); err != nil || got.Phase != "releasing" {
		t.Fatalf("committed %+v %v", got, err)
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	q = sqlc.New(reopened)
	s = bot.New(q, reopened, new(sync.Mutex), nil)
	if err = s.RecoverConversions(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Conversion(ctx, retry.RequestID); err != nil || got.Phase != "complete" {
		t.Fatalf("recovered %+v %v", got, err)
	}
	if a, err := q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: "auto", BotID: b.ID}); err != nil || a.ProjectID.String != retry.ProjectID {
		t.Fatalf("converted automation project %q: %v", a.ProjectID.String, err)
	}
	if p, err := s.Project(ctx, retry.ProjectID); err != nil || p.Instructions != "" || p.Workdir != nil {
		t.Fatal("conversion without Main must keep empty defaults")
	}
}

func TestUserRecoversConvertedDefaults(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	q := sqlc.New(conn)
	s := bot.New(q, conn, new(sync.Mutex), nil)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const original = " first\nsecond  "
	for _, tc := range []struct {
		name, change, want, result string
		owned                      int64
	}{
		{"release", "", original, "restored", 1},
		{"synced", "instructions=?,updated_at=created_at+1", original, "edited", 1},
		{"different", "instructions='custom'", "custom", "edited", 0},
		{"cleared", "updated_at=created_at+1", "", "edited", 0},
		{"renamed", "name='Different'", "", "edited", 0},
		{"unknown", "creation_hash=randomblob(32)", "", "unverified", 0},
		{"malformed", "", "", "unverified", 0},
		{"mismatch", "", "", "unverified", 0},
		{"rollback", "", original, "restored", 1},
		{"moved", "", original, "unverified", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := s.CreateBot(ctx, bot.Patch{Name: &tc.name, Instructions: new(original)})
			if err != nil {
				t.Fatal(err)
			}
			main, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: b.ID, ChannelKey: "main"})
			if err != nil {
				t.Fatal(err)
			}
			preview, err := s.PreviewConversion(ctx, b.ID)
			if err != nil {
				t.Fatal(err)
			}
			exec("UPDATE sessions SET runner_id='remote',cwd='/fixture' WHERE id=?", main.ID)
			stale, err := s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), preview.Digest)
			if err != nil || stale.Phase != "expired" {
				t.Fatalf("stale location: %s %v", stale.Phase, err)
			}
			preview, err = s.PreviewConversion(ctx, b.ID)
			if err != nil {
				t.Fatal(err)
			}
			job, err := s.ConfirmConversion(ctx, b.ID, uuid.NewV7().String(), preview.Digest)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.ResumeConversions(ctx); err != nil {
				t.Fatal(err)
			}
			project, err := s.Project(ctx, job.ProjectID)
			if err != nil || project.Instructions != original || project.Workdir == nil || project.Workdir.RunnerID != "remote" {
				t.Fatalf("initial defaults: %v", err)
			}
			// Reproduce a legacy transfer that committed before the upgrade.
			exec("UPDATE projects SET instructions='',workdir=NULL WHERE id=?", job.ProjectID)
			exec("UPDATE project_conversions SET instructions_owned=NULL,workdir_result='' WHERE request_id=?", job.RequestID)
			switch tc.name {
			case "release":
				exec("UPDATE project_conversions SET phase='releasing' WHERE request_id=?", job.RequestID)
			case "malformed":
				// SQLite requires valid JSON. Keep the identity fields but break a typed field.
				exec("UPDATE project_conversions SET current_preview=json_set(current_preview,'$.sessionsToMove','invalid') WHERE request_id=?", job.RequestID)
			case "mismatch":
				exec("UPDATE project_conversions SET current_preview=json_set(current_preview,'$.digest','different') WHERE request_id=?", job.RequestID)
			case "rollback":
				exec(`CREATE TRIGGER fail_defaults BEFORE UPDATE OF instructions_owned ON project_conversions
					BEGIN SELECT RAISE(ABORT,'fixture defaults write failed'); END`)
				if err := s.RecoverConversions(ctx); err == nil || !strings.Contains(err.Error(), "fixture defaults write failed") {
					t.Fatalf("missing database error: %v", err)
				}
				got, err := s.Project(ctx, job.ProjectID)
				if err != nil || got.Instructions != "" || got.Workdir != nil {
					t.Fatalf("partial default restoration: %v", err)
				}
				receipt, err := s.Conversion(ctx, job.RequestID)
				if err != nil || receipt.InstructionsOwned.Valid || receipt.WorkdirResult != "" {
					t.Fatalf("partial recovery receipt: %v", err)
				}
				exec("DROP TRIGGER fail_defaults")
			case "moved":
				exec("UPDATE sessions SET cwd='/later' WHERE id=?", main.ID)
			case "synced":
				exec("UPDATE projects SET "+tc.change+" WHERE id=?", original, job.ProjectID)
			default:
				exec("UPDATE projects SET "+tc.change+" WHERE id=?", job.ProjectID)
			}
			if err = s.RecoverConversions(ctx); err != nil {
				t.Fatal(err)
			}
			receipt, err := s.Conversion(ctx, job.RequestID)
			if err != nil || receipt.Phase != "complete" || !receipt.InstructionsOwned.Valid || receipt.InstructionsOwned.Int64 != tc.owned || receipt.WorkdirResult != tc.result {
				t.Fatalf("ownership=%v workdir=%s err=%v", receipt.InstructionsOwned, receipt.WorkdirResult, err)
			}
			got, err := s.Project(ctx, job.ProjectID)
			if err != nil || got.Instructions != tc.want || (got.Workdir != nil) != (tc.result == "restored") {
				t.Fatalf("legacy defaults mismatch: %v", err)
			}
			exec("UPDATE projects SET instructions='',workdir=NULL,updated_at=created_at WHERE id=?", job.ProjectID)
			if err = s.RecoverConversions(ctx); err != nil {
				t.Fatal(err)
			}
			got, err = s.Project(ctx, job.ProjectID)
			if err != nil || got.Instructions != "" || got.Workdir != nil {
				t.Fatal("repeated startup overwrote a clear")
			}
		})
	}
}

func TestConversionPreservesTaskOwner(t *testing.T) {
	ctx := t.Context()
	c, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	s := bot.New(sqlc.New(c), c, new(sync.Mutex), nil)
	owner, err := s.CreateBot(ctx, bot.Patch{Name: new("Lead")})
	if err != nil {
		t.Fatal(err)
	}
	executor, err := s.CreateBot(ctx, bot.Patch{Name: new("Worker")})
	if err != nil {
		t.Fatal(err)
	}
	tasks := task.New(c, nil)
	item, err := tasks.CreateTask(ctx, task.Owner, db.SourceUser, task.CreateTaskParams{Title: "Review", AssigneeBotID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PreviewConversion(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.ConfirmConversion(ctx, owner.ID, uuid.NewV7().String(), p.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.UpdateTask(ctx, task.FormatKey(item.Number), task.UpdateParams{AssigneeBotID: &executor.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeConversions(ctx); !errors.Is(err, bot.ErrProjectConflict) {
		t.Fatalf("resume: %v", err)
	}
	if got, err := s.Conversion(ctx, job.RequestID); err != nil || got.Phase != "expired" {
		t.Fatalf("receipt %s: %v", got.Phase, err)
	}
	for _, id := range []string{owner.ID, executor.ID} {
		if _, err := s.PreviewConversion(ctx, id); !errors.Is(err, bot.ErrProjectConflict) {
			t.Fatalf("preview %s: %v", id, err)
		}
	}
}

func TestConversionPreservesBotTemplateLink(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	q := sqlc.New(conn)
	s := bot.New(q, conn, new(sync.Mutex), nil)
	// Given a Bot created from the built-in assistant template.
	created, err := s.CreateBot(ctx, bot.Patch{Name: new("Templated"), TemplateID: new("assistant")})
	if err != nil {
		t.Fatal(err)
	}
	source, err := q.GetBot(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if source.TemplateID != "assistant" || source.TemplateVersion == 0 || source.TemplateHash == "" {
		t.Fatalf("source link: %+v", source)
	}
	// When the Bot converts into a Project.
	p, err := s.PreviewConversion(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmConversion(ctx, created.ID, uuid.NewV7().String(), p.Digest); err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeConversions(ctx); err != nil {
		t.Fatal(err)
	}
	// Then the execution profile keeps the template link untouched.
	profile, err := q.GetExecutionProfile(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.TemplateID != source.TemplateID || profile.TemplateVersion != source.TemplateVersion || profile.TemplateHash != source.TemplateHash || profile.Instructions != source.Instructions {
		t.Fatalf("profile link lost: source=%+v profile=%+v", source, profile)
	}
}
