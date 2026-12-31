//go:build rehearsal

package enginetest

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserImportsDuplicateLegacyIDs(t *testing.T) {
	t.Parallel()
	l := New321(t)
	ctx := t.Context()
	data := l.source
	conn, err := sql.Open("sqlite", filepath.Join(data, "control.sqlite")+"?_pragma=foreign_keys(1)")
	l.check(err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	s := &store321{l, conn}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS("../../db/migrations"))
	l.check(err)
	_, err = provider.UpTo(ctx, 20261230150000)
	l.check(err)
	q := sqlc.New(conn)
	start := func(dir string) *engine.Bots {
		b, e := engine.New(engine.Config{DataDir: dir, Home: t.TempDir(), BaseEnv: map[string]string{"PATH": "/usr/bin:/bin"}, Vault: vaulttest.New(t, dir), FakeModel: true})
		l.check(e)
		t.Cleanup(func() { l.check(b.Close(context.Background())) })
		return b
	}
	opts := engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"}
	turn := func(b *engine.Bots, ref engine.Ref, id string) {
		options, content := opts, id
		if id == ref.BotID {
			options.Model.ModelID = "tool"
			content = `read {"path":"note.txt"}`
		}
		sub, e := b.Submit(ctx, ref, engine.Input{RequestID: id, Kind: "message", Content: content, Origin: "web", Source: "dex:" + ref.BotID + "/chat/1", Options: options})
		l.check(e)
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, e := sub.Wait(wait)
		l.check(e)
		if id == ref.BotID && !strings.Contains(out.Answer, "tool: "+id) || id != ref.BotID && out.Answer != "echo: "+id {
			t.Fatal(out)
		}
	}
	var childAnswer int64
	var refs []engine.Ref
	for _, bot := range []string{"Dex", "Cherry"} {
		dir := t.TempDir()
		b := start(dir)
		ref, e := b.Create(ctx, bot, opts)
		l.check(e)
		if ref.ID != 2 {
			t.Fatal(ref)
		}
		ws := filepath.Join(dir, "agents", bot, "workspace")
		l.check(os.MkdirAll(ws, 0700))
		l.check(os.WriteFile(filepath.Join(ws, "note.txt"), []byte(bot), 0600))
		turn(b, ref, bot)
		forked, ok, e := b.Fork(ctx, ref, 0, false, nil)
		l.check(e)
		if !ok {
			t.Fatal("no fork")
		}
		l.check(b.Close(ctx))
		// Rebuild a v3 fixture from real, isolated Harness output.
		folder := filepath.Join(data, "agents", bot)
		l.check(os.MkdirAll(folder, 0700))
		path := filepath.Join(folder, "state.sqlite")
		legacy, e := sql.Open("sqlite", path)
		l.check(e)
		legacy.SetMaxOpenConns(1)
		fixture := &store321{l, legacy}
		fixture.run("create table durable_schema(singleton integer primary key,version integer) strict;insert into durable_schema values(1,3)")
		for _, v := range []string{"v1", "v2", "v3"} {
			raw, e := os.ReadFile("../../../harness/durable/storage/sqlite/" + v + ".sql")
			l.check(e)
			fixture.run(string(raw))
		}
		fixture.run("attach ? as seed", "file:"+filepath.Join(dir, "control.sqlite")+"?mode=ro")
		fixture.run("update durable_metadata set (next_id,next_seq)=(select next_id,next_seq from seed.durable_metadata)")
		fixture.run("insert into record_ids select id,record_type from seed.exec_record_ids")
		for _, table := range []string{"conversations", "tasks", "submissions", "entries", "documents", "document_revisions"} {
			fixture.run("insert into " + table + " select * from seed.exec_" + table)
		}
		// Local reads do not emit control receipts. Model a settled control tool memo and receipt.
		fixture.run(`update tasks set record=json_set(record,'$.memos."dex.sourceRequestId"',?) where kind='pi.tool'`, bot)
		tool := fixture.num("select id from tasks where kind='pi.tool'")
		answer := fixture.num("select record->>'answer' from submissions")
		input := fixture.num("select record->>'entry' from submissions")
		l.check(legacy.Close())
		l.check(q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: bot, Name: bot}))
		row, e := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: bot, ChannelKey: "main", Title: bot})
		l.check(e)
		_, e = q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: bot, SessionID: row.ID, Source: db.SourceUser, Origin: "web", Attachments: "null"})
		l.check(e)
		s.run("update sessions set execution_id=2 where id=?", row.ID)
		s.run("update submissions set status='done',answer=? where id=?", "tool: "+bot, bot)
		s.run("insert into operations values(?,?,?,?,'read','{}')", fmt.Sprintf("%s/%d", bot, tool), bot, row.ID, bot)
		fork, e := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: bot, ChannelKey: "other", Title: "branch"})
		l.check(e)
		s.run("update sessions set execution_id=? where id=?", forked.ID, fork.ID)
		s.run("insert into operations values(?,?,?,'','fork',json_object('entryId',?,'forkId',?,'before',json('false')))", bot+"-fork", bot, row.ID, answer, fork.ID)
		l.check(q.CreateCliBinding(ctx, sqlc.CreateCliBindingParams{SessionID: row.ID, ProviderID: "demo", RunnerID: "local", Runtime: "oar"}))
		s.run("update cli_bindings set seen_input=? where session_id=?", input, row.ID)
		_, e = q.CreateMonitor(ctx, sqlc.CreateMonitorParams{ID: bot, OperationKey: fmt.Sprintf("%s/%d", bot, tool), BotID: bot, SessionID: row.ID, RootRequestID: bot, SourceSubmissionID: bot, DueAt: time.Now().Add(time.Hour).UnixMilli(), TimeZone: "UTC", Prompt: "check", MaxRuns: 1, CheckEnv: "{}", TargetExecutionID: ref.ID})
		l.check(e)
		if bot == "Dex" {
			childAnswer = answer
		}
		refs = append(refs, ref)
	}
	s.require("(select count(*) from sessions where execution_id=2)=2")
	s.run("update sessions set parent_id=(select id from sessions where bot_id='Cherry' and channel_key='main') where bot_id='Dex' and channel_key='main'")
	n, err := q.CreateTurnResult(ctx, sqlc.CreateTurnResultParams{ID: "child-answer", TurnID: "Dex", NativeAnswerID: sql.NullInt64{Int64: childAnswer, Valid: true}})
	l.check(err)
	if n != 1 {
		t.Fatal("missing child result")
	}
	s.run("update submissions set status='done',answer='ok' where id='child-answer'")
	s.run("insert into bot_deletions(bot_id,created_at) values('removed',1)")
	l.check(os.CopyFS(filepath.Join(data, "agents", "removed"), os.DirFS(filepath.Join(data, "agents", "Dex"))))
	l.check(conn.Close())
	before := l.digest(data)
	// When Dex starts on the split databases, it must import before opening services.
	convert := func(source, fault string) (string, error) {
		work := l.clone(source)
		if fault == "missing" {
			l.check(os.Rename(filepath.Join(work, "agents", "Cherry", "state.sqlite"), filepath.Join(work, "misplaced")))
		}
		for range 2 {
			a, e := app.Start(ctx, app.Config{DataDir: work, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": "/usr/bin:/bin"}})
			if e != nil {
				return "", e
			}
			l.check(a.Close())
		}
		return work, nil
	}
	work, e := convert(data, "")
	l.check(e)
	if _, e := convert(data, "missing"); e == nil {
		t.Fatal("accepted missing store")
	}
	// Then valid history remains readable and corrupt requests stop startup.
	// Restore only snapshots, without the archived originals. Repeat from both
	// sides of the atomic rename, with one Bot already archived after commit.
	backups, e := filepath.Glob(filepath.Join(work, "execution-backup-*"))
	l.check(e)
	if len(backups) != 1 {
		t.Fatal("unexpected backup count", backups)
	}
	copyFile := func(src, dst string) {
		raw, e := os.ReadFile(src)
		l.check(e)
		l.check(os.MkdirAll(filepath.Dir(dst), 0700))
		l.check(os.WriteFile(dst, raw, 0600))
	}
	restart := func(root string) error {
		a, e := app.Start(ctx, app.Config{DataDir: root, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": "/usr/bin:/bin"}})
		if e != nil {
			return e
		}
		return a.Close()
	}
	for _, stage := range []string{"restore", "before", "after", "write", "wal", "orphan", "v1", "v2"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			control := filepath.Join(root, "control.sqlite")
			backup := filepath.Join(root, "execution-backup-test")
			marker := filepath.Join(root, ".execution-upgrade")
			copyFile(filepath.Join(backups[0], "control.sqlite"), control)
			for _, bot := range []string{"Cherry", "Dex", "removed"} {
				rel := filepath.Join("agents", bot, "state.sqlite")
				copyFile(filepath.Join(backups[0], rel), filepath.Join(root, rel))
			}
			switch stage {
			case "before", "after":
				l.check(os.CopyFS(backup, os.DirFS(backups[0])))
				l.check(os.Symlink(filepath.Base(backup), marker))
				if stage == "after" {
					copyFile(filepath.Join(work, "control.sqlite"), control)
					for _, bot := range []string{"Cherry", "Dex"} {
						l.check(os.Remove(filepath.Join(backup, "agents", bot, "original")))
					}
					l.check(os.Remove(filepath.Join(root, "agents", "removed", "state.sqlite")))
				}
			case "write":
				// SQLite refuses a write to the candidate after the backup is complete.
				c := l.open(root)
				c.run("create trigger fail_write before update of execution_id on sessions begin select raise(abort,'synthetic write failure'); end")
				l.check(c.Close())
				if err := restart(root); err == nil || !strings.Contains(err.Error(), "synthetic write failure") {
					t.Fatal(err)
				}
				c = l.open(root)
				c.require("(select count(*) from sessions where execution_id=2)=2")
				c.run("drop trigger fail_write")
				l.check(c.Close())
			case "orphan":
				l.check(os.Rename(filepath.Join(root, "agents", "removed"), filepath.Join(root, "agents", "unknown")))
				if err := restart(root); err == nil || !strings.Contains(err.Error(), "unknown Bot") {
					t.Fatal(err)
				}
				return
			case "wal":
				tmp := t.TempDir()
				copyFile(control, filepath.Join(tmp, "control.sqlite"))
				c := l.open(tmp)
				c.run("pragma journal_mode=WAL")
				c.run("update sessions set title='WAL only' where bot_id='Dex'")
				for _, suf := range []string{"", "-wal"} {
					copyFile(filepath.Join(tmp, "control.sqlite")+suf, control+suf)
				}
				l.check(c.Close())
			case "v1", "v2":
				path := filepath.Join(root, "agents", "Dex", "state.sqlite")
				previous := filepath.Join(t.TempDir(), "v3")
				l.check(os.Rename(path, previous))
				legacy, e := sql.Open("sqlite", path)
				l.check(e)
				legacy.SetMaxOpenConns(1)
				fixture := &store321{l, legacy}
				fixture.run("create table durable_schema(singleton integer primary key,version integer) strict")
				fixture.run("insert into durable_schema values(1,?)", stage[1:])
				for _, v := range []string{"v1", "v2"} {
					raw, e := os.ReadFile("../../../harness/durable/storage/sqlite/" + v + ".sql")
					l.check(e)
					fixture.run(string(raw))
					if v == stage {
						break
					}
				}
				fixture.run("attach ? as seed", previous)
				fixture.run("delete from durable_metadata")
				for _, table := range []string{"durable_metadata", "record_ids", "conversations", "tasks", "submissions", "entries", "documents", "document_revisions"} {
					fixture.run("insert into " + table + " select * from seed." + table)
				}
				fixture.run("update tasks set kind=json_quote(kind);update submissions set request_id=json_quote(request_id);update documents set key_value=json_quote(key_value),kind=json_quote(kind)")
				l.check(legacy.Close())
			}
			l.check(restart(root))
			c := l.open(root)
			defer c.Close()
			c.require("(select count(*) from exec_conversations)=4 and (select count(*) from exec_submissions)=2")
			if stage == "wal" {
				c.require("(select count(*) from sessions where title='WAL only')=2")
				saved, e := filepath.Glob(filepath.Join(root, "execution-backup-*"))
				l.check(e)
				restored := l.open(saved[0])
				defer restored.Close()
				restored.require("(select count(*) from sessions where title='WAL only')=2")
			}
		})
	}
	// Corrupt only the synthetic v3 JSON. Keep the lookup column, user entry
	// and control receipt intact, then verify the rejected source byte for byte.
	for _, tc := range []struct{ name, expr string }{
		{"foreign", `json_set(record,'$.requestId','Dex')`},
		{"missing", `json_remove(record,'$.requestId')`},
		{"null", `json_set(record,'$.requestId',null)`},
		{"number", `json_set(record,'$.requestId',42)`},
		{"wrong-answer", `json_set(record,'$.answer',json_extract(record,'$.entry'))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := l.clone(data)
			legacy, err := sql.Open("sqlite", filepath.Join(source, "agents", "Cherry", "state.sqlite"))
			l.check(err)
			result, err := legacy.ExecContext(t.Context(), "update submissions set record="+tc.expr+" where request_id='Cherry'")
			l.check(err)
			n, err := result.RowsAffected()
			l.check(err)
			l.check(legacy.Close())
			if n != 1 {
				t.Fatal("expected one changed Cherry submission", n)
			}
			digest := l.digest(source)
			work, err := convert(source, "")
			if !maps.Equal(digest, l.digest(source)) {
				t.Fatal("corrupt source changed")
			}
			if work != "" || err == nil || !strings.Contains(err.Error(), "Cherry") || !strings.Contains(err.Error(), "submissions") {
				t.Fatalf("expected rejection of invalid Cherry submission, got work=%q err=%v", work, err)
			}
			t.Log(err)
		})
	}
	if !maps.Equal(before, l.digest(data)) {
		t.Fatal("source changed")
	}
	s = l.open(work)
	defer s.Close()
	for i := range refs {
		refs[i].ID = s.num("select execution_id from sessions where bot_id=? and channel_key='main'", refs[i].BotID)
	}
	b := start(work)
	s.require("not exists(select 1 from exec_record_ids where bot_id='removed')")
	s.require("(select count(*) from monitors m join sessions c on m.session_id=c.id join exec_tasks t on m.operation_key=m.bot_id||'/'||t.id where c.execution_id=m.target_execution_id and t.conversation_id=c.execution_id)=2")
	s.require("(select count(*) from operations o join exec_tasks t on o.key=o.bot_id||'/'||t.id where t.kind='pi.tool')=2")
	currentAnswer := s.num("select record->>'answer' from exec_submissions where request_id='Dex'")
	n, err = sqlc.New(s.DB).CreateTurnResult(ctx, sqlc.CreateTurnResultParams{ID: "retry", TurnID: "Dex", NativeAnswerID: sql.NullInt64{Int64: currentAnswer, Valid: true}})
	l.check(err)
	if n != 0 {
		t.Fatal("duplicated child result")
	}
	service := session.New(s.DB, b, time.Now, nil, nil)
	for _, ref := range refs {
		r := engine.TaskContext{BotID: ref.BotID, ConversationID: ref.ID, SourceRequestID: ref.BotID}
		c, receipt, e := session.ToolSource(ctx, sqlc.New(s.DB), r)
		l.check(e)
		if c.ID != receipt.SessionID || c.BotID != ref.BotID {
			t.Fatal("wrong receipt")
		}
		seen := s.num("select seen_input from cli_bindings where session_id=?", c.ID)
		_, resumed, e := b.CLIResumeHistory(ctx, ref, 0, seen)
		l.check(e)
		if !resumed {
			t.Fatal("CLI lost history")
		}
		entry := s.num("select record->>'answer' from exec_submissions where request_id=?", ref.BotID)
		fork, e := service.Fork(ctx, ref.BotID, c.ID, entry, false, ref.BotID+"-fork", "")
		l.check(e)
		if fork.ID != s.num("select id from sessions where bot_id=? and channel_key='other'", ref.BotID) {
			t.Fatal("replayed fork")
		}
		r.SourceRequestID = refs[0].BotID
		if r.SourceRequestID == ref.BotID {
			r.SourceRequestID = refs[1].BotID
		}
		if _, _, e = session.ToolSource(ctx, sqlc.New(s.DB), r); e == nil {
			t.Fatal("accepted foreign receipt")
		}
		h, e := b.History(ctx, ref, math.MaxInt64, 10)
		l.check(e)
		if len(h.Items) < 3 || !strings.Contains(h.Items[len(h.Items)-1].Text, ref.BotID) {
			t.Fatal(h)
		}
		original := len(h.Items)
		found := false
		for _, item := range h.Items {
			if item.Kind == "tool" && item.Name == "read" && item.EntryID > 0 {
				found = true
			}
		}
		if !found {
			t.Fatal("missing tool", h)
		}
		turn(b, ref, ref.BotID)
		turn(b, ref, "continue")
		h, e = b.History(ctx, ref, math.MaxInt64, 10)
		l.check(e)
		if len(h.Items) != original+2 {
			t.Fatal("replayed", h)
		}
	}
}
