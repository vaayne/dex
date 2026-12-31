package enginetest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserUpgradesSplitHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(c *sql.DB, q string, args ...any) {
		t.Helper()
		_, err := c.ExecContext(ctx, q, args...)
		check(err)
	}
	// Given two Bots with overlapping execution IDs and a mix of old and current turns.
	root := t.TempDir()
	control, err := sql.Open("sqlite", filepath.Join(root, "control.sqlite")+"?_pragma=foreign_keys(1)")
	check(err)
	defer control.Close()
	check(db.PrepareSplitControl(ctx, control))
	start := func(dir string) *engine.Bots {
		b, e := engine.New(engine.Config{DataDir: dir, Home: t.TempDir(), BaseEnv: map[string]string{"PATH": "/usr/bin:/bin"}, Vault: vaulttest.New(t, dir), FakeModel: true})
		check(e)
		t.Cleanup(func() { check(b.Close(context.Background())) })
		return b
	}
	opts := engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}, ThinkingLevel: "off"}
	turn := func(b *engine.Bots, ref engine.Ref, id string) {
		sub, e := b.Submit(ctx, ref, engine.Input{RequestID: id, Kind: "message", Content: id, Origin: "web", Options: opts})
		check(e)
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, e := sub.Wait(wait)
		check(e)
		if out.Answer != "echo: "+id {
			t.Fatal(out)
		}
	}
	for _, bot := range []string{"a", "b"} {
		dir := t.TempDir()
		b := start(dir)
		ref, e := b.Create(ctx, bot, opts)
		check(e)
		turn(b, ref, "root")
		if bot == "b" {
			for _, id := range []string{"report:1", "monitor:m:1", "task-wake:2", "task-alert:1", "new"} {
				turn(b, ref, id)
			}
			_, e = b.Create(ctx, bot, opts)
			check(e)
		}
		check(b.Close(ctx))
		exec(control, "insert into bots(id,name,model_provider,model_id,created_at) values(?,?,'faux','echo',1)", bot, bot)
		exec(control, "insert into sessions(id,bot_id,channel_key,execution_id,created_at) values((select coalesce(max(id),0)+1 from sessions),?,'main',?,1)", bot, ref.ID)
		c := LegacyState(t, filepath.Join(root, "agents", bot, "state.sqlite"), filepath.Join(dir, "control.sqlite"), "../../../harness/durable/storage/sqlite")
		if bot == "b" {
			exec(c, `update entries set record=json_set(record,'$.kind','dex.task_result',
 '$.data.kind',case record->>'$.data.requestId' when 'task-wake:2' then 'task_wake' else 'task_result' end,
 '$.data.content',case record->>'$.data.requestId' when 'report:1' then '{"task-result":{"outcome":"failed","reason":"model down","report":"private"}}'
 when 'monitor:m:1' then '[Monitor check changed: m]'||char(10)||'private' else 'private' end,
 '$.model[0].content','private') where record->>'kind'='dex.user' and record->>'$.data.requestId' not in ('root','new');
 insert into record_ids select next_id+3,'entry' from durable_metadata;
 insert into entries select next_id+3,2,null,next_seq,json_object('id',next_id+3,'conversationId',2,'kind','dex.environment','data',json_object('from','old'),'model',json_array(json_object('role','user','content','Moved','timestamp',1))) from durable_metadata;
 insert into record_ids select next_id,'document' from durable_metadata;
 insert into record_ids select next_id+1,'document' from durable_metadata;
 insert into record_ids select next_id+2,'document' from durable_metadata;
 insert into documents select r.id,case r.id-m.next_id when 0 then 'dex.task_binding' when 1 then 'pi.provider' else 'pi.inbox' end,0,'','conversation',2,m.next_seq,null,'{}'
 from record_ids r,durable_metadata m where r.record_type='document' and r.id>=cast(m.next_id as integer);
 update documents set retired_at=created_at+1 where record='{}' and kind='pi.inbox';
 update documents set record=json_object('id',id,'kind',kind,'scope',json_object('kind','conversation','conversationId',owner_id),'createdAt',created_at,'history','latest','fork','initial') where record='{}';
 update documents set record=json_set(record,'$.retiredAt',retired_at) where retired_at is not null;
 insert into document_revisions select id,created_at,'base',1,'{"sessionId":"018f62e4-b487-7c88-9905-cfef2d4d70b3"}' from documents where kind='pi.provider';
 insert into document_revisions select d.id,d.created_at,'base',1,json_object('root','root','sealed',json('true'),'inputs',json_object('root',json_object('id',s.id,'kind','dex.user'))) from documents d, submissions s where d.kind='dex.task_binding' and s.request_id='root';
 update durable_metadata set next_id=next_id+4,next_seq=next_seq+2`)
		}
		check(c.Close())
	}
	check(control.Close())
	// When startup upgrades the stores and opens the result again.
	cfg := app.Config{DataDir: root, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": "/usr/bin:/bin"}}
	for _, tc := range []struct{ name, mutation string }{
		{"request", `update document_revisions set content=json_set(content,'$.inputs.root.id',(select id from submissions where request_id='new')) where content->>'root'='root'`},
		{"conversation", `update documents set owner_id=(select max(id) from conversations),record=json_set(record,'$.scope.conversationId',(select max(id) from conversations)) where kind='dex.task_binding'`},
		{"active", `delete from document_revisions where document_id in(select id from documents where kind='pi.provider')`},
		{"unknown", `update documents set kind='unknown',record=json_set(record,'$.kind','unknown') where retired_at is not null`},
		{"rewindable", `update documents set kind='pi.agent',record=json_set(record,'$.kind','pi.agent','$.history','rewindable','$.fork','asOf') where retired_at is not null`},
		{"key", `update documents set family=1,key_value='x',record=json_set(record,'$.key','x') where kind='pi.provider'`},
		{"entry", `update entries set record=json_set(record,'$.kind','dex.unknown') where record->>'kind'='dex.environment'`},
		{"version", `update document_revisions set version=2 where content->>'sessionId' is not null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bad := cfg
			bad.DataDir = t.TempDir()
			bad.Home = t.TempDir()
			if err := os.CopyFS(bad.DataDir, os.DirFS(root)); err != nil {
				t.Fatal(err)
			}
			c, e := sql.Open("sqlite", filepath.Join(bad.DataDir, "agents/b/state.sqlite"))
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			if _, e = c.ExecContext(t.Context(), tc.mutation); e != nil {
				t.Fatal(e)
			}
			if e = c.Close(); e != nil {
				t.Fatal(e)
			}
			digest := func(path string) [32]byte {
				v, e := os.ReadFile(filepath.Join(bad.DataDir, path))
				if e != nil {
					t.Fatal(e)
				}
				return sha256.Sum256(v)
			}
			originals := map[string][32]byte{}
			for _, p := range []string{"control.sqlite", "agents/a/state.sqlite", "agents/b/state.sqlite"} {
				originals[p] = digest(p)
			}
			if a, e := app.Start(t.Context(), bad); e == nil {
				_ = a.Close()
				t.Fatal("accepted corrupt history")
			}
			for p, want := range originals {
				if digest(p) != want {
					t.Fatal("modified", p)
				}
			}
		})
	}
	cfg.DataDir = t.TempDir()
	check(os.CopyFS(cfg.DataDir, os.DirFS(root)))
	for range 2 {
		a, e := app.Start(ctx, cfg)
		check(e)
		check(a.Close())
	}
	// Then the private documents retain their identities and only display fields reach history.
	c, err := sql.Open("sqlite", filepath.Join(cfg.DataDir, "control.sqlite"))
	check(err)
	defer c.Close()
	ref := engine.Ref{BotID: "b"}
	check(c.QueryRowContext(ctx, `select d.owner_id from exec_documents d join exec_document_revisions r on r.document_id=d.id join exec_submissions s on s.id=r.content->>'$.inputs.root.id'
 where d.kind='dex.task_binding' and d.owner_id=s.conversation_id and d.owner_id<>2 and s.request_id='root' and r.content->>'sealed'=1
 and exists(select 1 from exec_documents p join exec_document_revisions v on v.document_id=p.id where p.owner_id=d.owner_id and p.kind='pi.provider' and v.content->>'sessionId'='018f62e4-b487-7c88-9905-cfef2d4d70b3')
 and exists(select 1 from exec_documents i where i.owner_id=d.owner_id and i.retired_at=i.created_at+1 and i.record->>'retiredAt'=i.retired_at)`).Scan(&ref.ID))
	b := start(cfg.DataDir)
	history := func() []engine.Item { h, e := b.History(ctx, ref, math.MaxInt64, 40); check(e); return h.Items }
	items := history()
	want := map[string]string{"report:1": "session_result", "monitor:m:1": "wake", "task-wake:2": "task_wake", "task-alert:1": "session_result"}
	moved := false
	for _, item := range items {
		if item.Boundary == "runner" && item.Text == "Moved" {
			moved = true
		}
		if strings.Contains(item.Text, "private") {
			t.Fatal("private body visible")
		}
		if kind, ok := want[item.ID]; ok {
			if item.Kind != kind || item.ID == "report:1" && (item.Status != "failed" || item.Reason != "model down") || item.ID == "monitor:m:1" && item.Status != "check changed" {
				t.Fatal(item)
			}
			delete(want, item.ID)
		}
	}
	if !moved || len(want) != 0 {
		t.Fatal("missing history", want)
	}
	turn(b, ref, "root")
	turn(b, ref, "continue")
	if len(history()) != len(items)+2 {
		t.Fatal("replayed input or lost history")
	}
}
