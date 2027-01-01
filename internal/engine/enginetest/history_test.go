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
	"github.com/vaayne/dex/internal/engine/upgrade"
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
			bad.DataDir = splitHistoryCopy(t, root, tc.mutation)
			bad.Home = t.TempDir()
			before := splitDigests(t, bad.DataDir)
			if a, e := app.Start(t.Context(), bad); e == nil {
				_ = a.Close()
				t.Fatal("accepted corrupt history")
			}
			if splitDigests(t, bad.DataDir) != before {
				t.Fatal("modified original database")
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

// Exercise the startup storage boundary without dispatching pending work.
func TestUserUpgradesPendingWork(t *testing.T) {
	t.Parallel()
	// Given a PiG round with one started call, two pending calls and a patched queue.
	root := t.TempDir()
	control, err := sql.Open("sqlite", filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	if err = db.PrepareSplitControl(t.Context(), control); err != nil {
		t.Fatal(err)
	}
	if _, err = control.ExecContext(t.Context(), "insert into bots(id,name,model_provider,model_id,created_at) values('a','A','faux','echo',1),('b','B','faux','echo',1)"); err != nil {
		t.Fatal(err)
	}
	if err = control.Close(); err != nil {
		t.Fatal(err)
	}
	for _, bot := range []string{"a", "b"} {
		c := LegacyState(t, filepath.Join(root, "agents", bot, "state.sqlite"), "", "../../../harness/durable/storage/sqlite")
		_, err = c.ExecContext(t.Context(), `
 update durable_metadata set next_id=17,next_seq=5;
 insert into record_ids values(2,'conversation'),(3,'conversation'),(4,'document'),(5,'submission'),(6,'submission'),(7,'submission'),(8,'submission'),(9,'entry'),(10,'task'),(11,'task'),(12,'submission'),(14,'submission'),(15,'entry'),(16,'document');
 insert into conversations values(2,null,null,'{"id":2}'),(3,null,null,'{"id":3}');
 insert into documents values(4,'pi.inbox',0,'','conversation',2,1,null,'{"id":4,"kind":"pi.inbox","scope":{"kind":"conversation","conversationId":2},"history":"latest","fork":"initial","createdAt":1}');
 insert into submissions select id,owner,request,'queued',json_object('id',id,'conversationId',owner,'requestId',request,'type',kind,'status','queued') from
 (select 5 id,2 owner,'report:1' request,'input' kind union all select 6,3,'report:1','input' union all select 7,2,'other','input' union all select 8,2,null,'write' union all select 12,2,null,'input');
 insert into document_revisions values
 (4,1,'base',1,'{"items":[{"id":14,"mode":"followUp","entry":{"kind":"dex.user","data":{"requestId":"settled"}},"content":"old"}]}'),
 (4,2,'delta',1,'[["p",["items"],0,1,[{"id":5,"mode":"followUp","entry":{"kind":"dex.task_result","data":{"requestId":"report:1"}},"content":"private"}]]]'),
 (4,3,'delta',1,'[["s",["items",0,"id"],5],["p",["items"],1,0,[{"id":8,"mode":"write","entry":{"kind":"pi.reset","head":"self"}},{"id":12,"mode":"steer","content":"legacy"}]]]');
 insert into entries values(15,2,null,2,'{"id":15,"conversationId":2,"kind":"dex.user","data":{"requestId":"settled"}}');
 insert into submissions values(14,2,'settled','done','{"id":14,"conversationId":2,"requestId":"settled","type":"input","status":"done","entry":15,"answer":9}');
 insert into documents select 16,kind,family,key_value,scope_kind,owner_id,1,1,json_set(record,'$.id',16,'$.retiredAt',1) from documents where id=4;
 insert into document_revisions select 16,seq,kind,version,content from document_revisions where document_id=4 and seq=1;
 insert into entries values(9,2,null,4,'{"id":9,"conversationId":2,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"toolCall","id":"a","name":"read","arguments":{}},{"type":"toolCall","id":"c","name":"read","arguments":{}},{"type":"toolCall","id":"b","name":"read","arguments":{}}]}]}');
 insert into tasks values
 (10,2,'pi.generation','waiting',0,0,'{"id":10,"conversationId":2,"kind":"pi.generation","version":1,"input":{},"background":false,"abortRequested":false,"state":{"status":"waiting","checkpoint":{"phase":"tools","assistant":9,"tools":[11],"pending":["c","b"]},"on":[11],"policy":"allSettled"}}'),
 (11,2,'pi.tool','pending',0,0,'{"id":11,"conversationId":2,"kind":"pi.tool","version":2,"input":{"kind":"model","assistant":9,"callId":"a"},"owner":10,"background":false,"abortRequested":false,"state":{"status":"pending"}}');`)
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	const nextRound = `insert into record_ids values(13,'task');
 insert into tasks select 13,conversation_id,kind,status,abort_requested,background,json_set(record,'$.id',13,'$.input.callId','c') from tasks where id=11;
 update tasks set record=json_set(record,'$.state.on[0]',13,'$.state.checkpoint',json('{"phase":"tools","round":[13],"pending":[{"assistant":9,"callId":"b","name":"read"}]}')) where id=10;`
	// The current scheduler keeps only the last task in a sequential round.
	t.Run("current-sequential", func(t *testing.T) {
		if err := upgrade.Storage(t.Context(), splitHistoryCopy(t, root, nextRound)); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct{ name, mutation string }{
		{"ordered", ""},
		{"empty-pending", `update tasks set record=json_set(record,'$.state.checkpoint.pending',json('[]')) where id=10`},
		{"current-earlier-replay", nextRound + `update tasks set record=json_set(record,'$.state.checkpoint.pending[0].callId','a') where id=10`},
		{"omitted-started", `update tasks set record=json_set(record,'$.state.checkpoint.tools',json('[]'),'$.state.checkpoint.pending[0]','a') where id=10`},
		{"unlisted-started", `insert into record_ids values(13,'task');
 insert into tasks select 13,conversation_id,kind,status,abort_requested,background,json_set(record,'$.id',13,'$.input.callId','c') from tasks where id=11`},
		{"missing-tools", `update tasks set record=json_remove(record,'$.state.checkpoint.tools','$.state.checkpoint.pending') where id=10`},
		{"missing-pending", `update tasks set record=json_remove(record,'$.state.checkpoint.pending') where id=10`},
		{"current-replay", `update tasks set record=json_set(record,'$.state.checkpoint',json('{"phase":"tools","round":[11],"pending":[{"assistant":9,"callId":"a","name":"read"}]}')) where id=10`},
		{"already-started", `update tasks set record=json_set(record,'$.state.checkpoint.pending[0]','a') where id=10`},
		{"duplicate-tools", `update tasks set record=json_set(record,'$.state.checkpoint.tools[#]',11) where id=10`},
		{"duplicate-call", `insert into record_ids values(13,'task');
 insert into tasks select 13,conversation_id,kind,status,abort_requested,background,json_set(record,'$.id',13) from tasks where id=11;
 update tasks set record=json_set(record,'$.state.checkpoint.tools[#]',13) where id=10`},
		{"duplicate-pending", `update tasks set record=json_set(record,'$.state.checkpoint.pending[1]','c') where id=10`},
		{"settled-latest", `update document_revisions set content=json_set(content,'$[0][2]',14,'$[#]',json('["s",["items",0,"entry","data","requestId"],"settled"]')) where document_id=4 and seq=3`},
		{"unanswered-latest", `update submissions set status='unanswered',record=json_set(record,'$.status','unanswered','$.reason','aborted') where id=5`},
		{"placed-latest", `update submissions set status='placed',record=json_set(record,'$.status','placed','$.entry',9) where id=12`},
		{"queued-with-entry", `update submissions set record=json_set(record,'$.entry',9) where id=8`},
		{"queued-with-answer", `update submissions set record=json_set(record,'$.answer',9) where id=5`},
		{"foreign-owner", `update document_revisions set content=json_set(content,'$[0][4][0].id',6) where seq=2`},
		{"wrong-request", `update document_revisions set content=json_set(content,'$[0][2]',7) where seq=3`},
		{"repeated-input", `update document_revisions set content=json_set(content,'$[1][4][1].id',5) where seq=3`},
		{"wrong-mode", `update document_revisions set content=json_set(content,'$[1][4][0].id',7) where seq=3`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := splitHistoryCopy(t, root, tc.mutation)
			before := splitDigests(t, dir)
			// When startup reaches the second Bot, reject contradictions before replacement.
			e := upgrade.Storage(t.Context(), dir)
			if tc.mutation != "" {
				if e == nil {
					t.Fatal("accepted conflicting pending work")
				}
				if splitDigests(t, dir) != before {
					t.Fatal("modified original database")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			// Then the valid call sequence and queue still point into the same Bot.
			c, e := sql.Open("sqlite", filepath.Join(dir, "control.sqlite"))
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			var valid bool
			e = c.QueryRowContext(t.Context(), `select json_extract(t.record,'$.state.checkpoint.pending[0].callId')='c'
 and t.record->>'$.state.checkpoint.pending[1].callId'='b' and t.record->>'$.state.checkpoint.round[0]'=u.id
 and t.record->>'$.state.checkpoint.pending[0].assistant'=u.record->>'$.input.assistant'
 and r.content->>'$.items[0].entry.kind'='dex.session_result' and r.content->>'$.items[0].id'=s.id
 and r.content->>'$.items[1].entry.head'='self' and r.content->>'$.items[2].mode'='steer'
 from exec_tasks t join exec_tasks u on u.record->>'owner'=t.id join exec_documents d on d.owner_id=t.conversation_id
 join exec_document_revisions r on r.document_id=d.id join exec_submissions s on s.conversation_id=d.owner_id
 where d.retired_at is null and t.id>16 and s.request_id='report:1' order by r.seq desc limit 1`).Scan(&valid)
			if e != nil || !valid {
				t.Fatal("lost pending work", e)
			}
		})
	}
}

func splitHistoryCopy(t *testing.T, root, mutation string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
	if mutation != "" {
		c, e := sql.Open("sqlite", filepath.Join(dir, "agents/b/state.sqlite"))
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		if _, e = c.ExecContext(t.Context(), mutation); e != nil {
			t.Fatal(e)
		}
	}
	return dir
}

func splitDigests(t *testing.T, dir string) [3][32]byte {
	t.Helper()
	var result [3][32]byte
	for i, p := range []string{"control.sqlite", "agents/a/state.sqlite", "agents/b/state.sqlite"} {
		data, e := os.ReadFile(filepath.Join(dir, p))
		if e != nil {
			t.Fatal(e)
		}
		result[i] = sha256.Sum256(data)
	}
	return result
}

func TestUserUpgradesToolResultAnswerAndCleansFailedBackup(t *testing.T) {
	t.Parallel()
	// Given two split Bots where Bot b completes an input with a terminating tool-result entry
	// referenced by both exec_submissions.answer and control.sqlite submissions.native_answer_id.
	root := t.TempDir()
	control, err := sql.Open("sqlite", filepath.Join(root, "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	if err = db.PrepareSplitControl(t.Context(), control); err != nil {
		t.Fatal(err)
	}
	if _, err = control.ExecContext(t.Context(), `
 insert into bots(id,name,model_provider,model_id,created_at) values('a','A','faux','echo',1),('b','B','faux','echo',1);
 insert into sessions(id,bot_id,channel_key,execution_id,created_at) values(1,'a','main',2,1),(2,'b','child',2,1);
 update sessions set parent_id=1 where id=2;
 insert into submissions(id,session_id,content,attachments,source_key,origin,source,status,created_at,result_child_id,native_answer_id,channel_context,channel_revoked)
 values('child-turn-result',1,'reported','null','child-turn-result','','child','pending',1,2,4,'{}',0);`); err != nil {
		t.Fatal(err)
	}
	if err = control.Close(); err != nil {
		t.Fatal(err)
	}
	for _, bot := range []string{"a", "b"} {
		c := LegacyState(t, filepath.Join(root, "agents", bot, "state.sqlite"), "", "../../../harness/durable/storage/sqlite")
		q := `
 update durable_metadata set next_id=6,next_seq=4;
 insert into record_ids values(2,'conversation'),(3,'entry'),(4,'entry'),(5,'submission');
 insert into conversations values(2,null,null,'{"id":2}');
 insert into entries values
 (3,2,null,1,'{"id":3,"conversationId":2,"kind":"dex.user","data":{"requestId":"turn-1"},"model":[{"role":"user","content":"report","timestamp":1}]}'),
 (4,2,null,2,'{"id":4,"conversationId":2,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop","timestamp":2}]}');
 insert into submissions values(5,2,'turn-1','done','{"id":5,"conversationId":2,"requestId":"turn-1","type":"input","status":"done","entry":3,"answer":4}');`
		if bot == "b" {
			q = `
 update durable_metadata set next_id=6,next_seq=4;
 insert into record_ids values(2,'conversation'),(3,'entry'),(4,'entry'),(5,'submission');
 insert into conversations values(2,null,null,'{"id":2}');
 insert into entries values
 (3,2,null,1,'{"id":3,"conversationId":2,"kind":"dex.user","data":{"requestId":"turn-1"},"model":[{"role":"user","content":"report","timestamp":1}]}'),
 (4,2,null,2,'{"id":4,"conversationId":2,"kind":"pi.tool-result","model":[{"role":"toolResult","toolCallId":"call-1","toolName":"session_report","content":[{"type":"text","text":"Reported to parent"}],"isError":false,"timestamp":2}]}');
 insert into submissions values(5,2,'turn-1','done','{"id":5,"conversationId":2,"requestId":"turn-1","type":"input","status":"done","entry":3,"answer":4}');`
		}
		if _, err = c.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("tool-result-answer", func(t *testing.T) {
		t.Parallel()
		// When storage upgrade imports both Bots.
		dir := splitHistoryCopy(t, root, "")
		if err := upgrade.Storage(t.Context(), dir); err != nil {
			t.Fatalf("expected tool-result answer to upgrade cleanly: %v", err)
		}
		// Then both exec_submissions.answer and submissions.native_answer_id shift to the same pi.tool-result entry,
		// and one execution-backup-* directory is preserved.
		backups, err := filepath.Glob(filepath.Join(dir, "execution-backup-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(backups) != 1 {
			t.Fatalf("expected 1 backup directory after successful upgrade, got %v", backups)
		}
		c, err := sql.Open("sqlite", filepath.Join(dir, "control.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var subAnswer, nativeAnswer int64
		var entryKind string
		if err := c.QueryRowContext(t.Context(), `
 select cast(es.record->>'answer' as integer), u.native_answer_id, e.record->>'kind'
 from submissions u
 join sessions s on s.id=u.result_child_id
 join exec_submissions es on es.conversation_id=s.execution_id and es.request_id='turn-1'
 join exec_entries e on e.id=u.native_answer_id and e.conversation_id=s.execution_id
 where u.id='child-turn-result'`).Scan(&subAnswer, &nativeAnswer, &entryKind); err != nil {
			t.Fatal(err)
		}
		if subAnswer <= 4 || subAnswer != nativeAnswer || entryKind != "pi.tool-result" {
			t.Fatalf("got subAnswer=%d nativeAnswer=%d kind=%q; want shifted equal IDs > 4 with kind=pi.tool-result", subAnswer, nativeAnswer, entryKind)
		}
	})

	t.Run("reject-invalid-answer-and-cleanup", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, botMutation, controlMutation string
		}{
			{
				name:        "answer-user-entry",
				botMutation: `update submissions set record=json_set(record,'$.answer',3) where id=5`,
			},
			{
				name:        "answer-missing-entry",
				botMutation: `update submissions set record=json_set(record,'$.answer',999) where id=5`,
			},
			{
				name:            "native-answer-user-entry",
				controlMutation: `update submissions set native_answer_id=3 where id='child-turn-result'`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dir := splitHistoryCopy(t, root, tc.botMutation)
				if tc.controlMutation != "" {
					c, err := sql.Open("sqlite", filepath.Join(dir, "control.sqlite"))
					if err != nil {
						t.Fatal(err)
					}
					if _, err = c.ExecContext(t.Context(), tc.controlMutation); err != nil {
						t.Fatal(err)
					}
					if err = c.Close(); err != nil {
						t.Fatal(err)
					}
				}
				before := splitDigests(t, dir)
				// When startup validates the invalid reference.
				err := upgrade.Storage(t.Context(), dir)
				// Then upgrade fails, originals stay byte-identical, and no temp backup or marker remains.
				if err == nil {
					t.Fatal("accepted invalid answer reference")
				}
				if splitDigests(t, dir) != before {
					t.Fatal("modified original database")
				}
				backups, globErr := filepath.Glob(filepath.Join(dir, "execution-backup-*"))
				if globErr != nil {
					t.Fatal(globErr)
				}
				if len(backups) != 0 {
					t.Fatalf("expected failed upgrade to clean up backup directories, left %v", backups)
				}
				if _, statErr := os.Lstat(filepath.Join(dir, ".execution-upgrade")); !os.IsNotExist(statErr) {
					t.Fatalf("expected no .execution-upgrade marker, got err=%v", statErr)
				}
			})
		}
	})
}
