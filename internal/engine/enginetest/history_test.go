package enginetest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"slices"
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
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Given two Bots and a child whose first generation admitted two more inputs.
	root := t.TempDir()
	control, err := sql.Open("sqlite", filepath.Join(root, "control.sqlite")+"?_pragma=foreign_keys(1)")
	check(err)
	defer control.Close()
	check(db.PrepareSplitControl(ctx, control))
	_, err = control.ExecContext(ctx, `
 insert into bots(id,name,model_provider,model_id,created_at) values('a','A','faux','echo',1),('b','B','faux','echo',1);
 insert into sessions(id,bot_id,channel_key,execution_id,created_at) values(1,'a','main',2,1);
 insert into sessions(id,bot_id,channel_key,parent_id,execution_id,created_at) values(2,'b','child',1,2,1);
 insert into submissions(id,session_id,content,attachments,source_key,origin,source,status,created_at,result_child_id,native_answer_id)
 values('result:q0',1,'{}','null','result:q0','','child','done',1,2,21)`)
	check(err)
	check(control.Close())
	const schema = "../../../harness/durable/storage/sqlite"
	first := LegacyState(t, filepath.Join(root, "agents/a/state.sqlite"), "", schema)
	_, err = first.ExecContext(ctx, `
 update durable_metadata set next_id=22,next_seq=4;
 insert into record_ids values(2,'conversation'),(3,'entry'),(21,'entry'),(5,'submission');
 insert into conversations values(2,null,null,'{"id":2}');
 insert into entries values
 (3,2,null,1,'{"id":3,"conversationId":2,"kind":"dex.user","data":{"requestId":"q0"},"model":[{"role":"user","content":"report","timestamp":1}]}'),
 (21,2,null,2,'{"id":21,"conversationId":2,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop","timestamp":2}]}');
 insert into submissions values(5,2,'q0','done','{"id":5,"conversationId":2,"requestId":"q0","type":"input","status":"done","entry":3,"answer":21}');`)
	check(err)
	check(first.Close())
	child := LegacyState(t, filepath.Join(root, "agents/b/state.sqlite"), "", schema)
	_, err = child.ExecContext(ctx, terminalHistory)
	check(err)
	check(child.Close())
	// The receipt can be missing even after native settlement. Only q0 and
	// q3 need recovery. q1 and q2 still determine who owns the shared reply.
	pending := func(t *testing.T, dir string) {
		t.Helper()
		c, err := sql.Open("sqlite", filepath.Join(dir, "control.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, err = c.ExecContext(t.Context(), `insert into submissions(id,session_id,content,attachments,origin,source,status,created_at)
 values('q0',2,'q0','null','web','user','pending',1),('q1',2,'q1','null','web','user','done',2),
 ('q2',2,'q2','null','web','user','done',3),('q3',2,'q3','null','web','user','pending',4),
 ('legacy',2,'legacy','null','web','user','done',5),('parent',1,'delegate','null','web','user','done',1);
 update submissions set parent_request_id='parent' where id='q0'`)
		if err != nil {
			t.Fatal(err)
		}
	}
	// A declared call need not have been dispatched.
	const direct = `update submissions set record=json_set(record,'$.answer',26) where request_id='q3';
 delete from entries where id in (28,30);
 delete from tasks where id in (27,29);
 delete from record_ids where id in (27,28,29,30);`
	const failedGeneration = `update tasks set record=json_set(record,'$.state.outcome.status','failed') where id=25`
	const v1 = `update tasks set record=json_remove(json_set(record,'$.version',1),'$.input.kind','$.state.outcome.result.kind') where id=12;`
	const v1Dispatch = `update tasks set record=json_remove(json_set(record,'$.version',1),'$.input.kind','$.state.outcome.result.kind') where id in (27,29);`
	for _, tc := range []struct {
		name, history string
		recover       bool
	}{
		{"v1-history", v1, false},
		{"v1-completing", v1 + `update tasks set status='completing',record=json_set(record,'$.state.status','completing') where id=12`, false},
		{"v1-tool-answer", v1Dispatch, true},
		{"direct-generation", direct, true},
		{"direct-unowned", direct + `update entries set record=json_remove(record,'$.byTaskId') where id=26`, true},
		{"settled-failed-generation", direct + failedGeneration, false},
		{"settled-mixed", legacyRounds + legacyMixed, true},
		{"settled-interleaved", legacyRounds + `insert into entries select 111,2,null,111,json_set(record,'$.id',111,'$.byTaskId',99) from entries where id=105; insert into record_ids values(111,'entry')`, true},
		{"settled-independent", `update tasks set record=json_remove(record,'$.state.outcome.result.control') where id=19`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := splitHistoryCopy(t, root, tc.history)
			if tc.recover {
				pending(t, dir)
			}
			if err := upgrade.Storage(t.Context(), dir); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range []struct{ name, mutation string }{
		{"direct-tool-owner", direct + `update entries set record=json_set(record,'$.byTaskId',12) where id=26`},
		{"direct-failed", direct + failedGeneration},
		{"direct-nonterminal", direct + `update tasks set status='running',record=json_set(record,'$.state.status','running') where id=25`},
		{"v1-dispatched", v1Dispatch + `update submissions set record=json_set(record,'$.answer',26) where request_id='q3'`},
		{"v1-null-input", v1 + `update tasks set record=json_set(record,'$.input.kind',null) where id=12`},
		{"v1-null-result", v1 + `update tasks set record=json_set(record,'$.state.outcome.result.kind',null) where id=12`},
		{"v1-bad-result", v1 + `update tasks set record=json_set(record,'$.state.outcome.result.kind','nested') where id=12`},
		{"v1-bad-link", v1 + `update tasks set record=json_set(record,'$.state.outcome.result.entryId',21) where id=12`},
		{"modern-missing-input", `update tasks set record=json_remove(record,'$.input.kind') where id=12`},
		{"modern-missing-result", `update tasks set record=json_remove(record,'$.state.outcome.result.kind') where id=12`},
		{"answer-user-entry", "update submissions set record=json_set(record,'$.answer',16) where request_id='q1'"},
		{"answer-missing-entry", "update submissions set record=json_set(record,'$.answer',999) where request_id='q1'"},
		{"native-answer-user-entry", "update submissions set native_answer_id=6"},
		{"legacy-generation-link", legacyRounds + `update tasks set record=json_set(record,'$.state.outcome.result.entryId',105) where id=99`},
		{"legacy-tool-link", legacyRounds + `update tasks set record=json_remove(record,'$.state.outcome.result.entryId') where id=102`},
		{"legacy-missing-owner", legacyRounds + `update entries set record=json_remove(record,'$.byTaskId') where id=101`},
		{"reset-after-dispatch", `update durable_metadata set next_id=32,next_seq=32;
 update entries set id=31,commit_seq=31,record=json_set(record,'$.id',31) where id=30;
 update tasks set record=json_set(record,'$.state.outcome.result.entryId',31) where id=29;
 update submissions set record=json_set(record,'$.answer',31) where request_id='q3';
 insert into entries values(30,2,null,30,'{"id":30,"conversationId":2,"kind":"pi.reset"}'); insert into record_ids values(31,'entry')`},
		{"reset", `insert into entries values(10,2,null,10,'{"id":10,"conversationId":2,"kind":"pi.reset"}'); insert into record_ids values(10,'entry')`},
		{"orphan-result", "update entries set record=json_remove(record,'$.byTaskId') where id=21"},
		{"forward", "update submissions set record=json_set(record,'$.answer',30) where request_id='q1'"},
		{"backward", "update submissions set record=json_set(record,'$.answer',21) where request_id='q3'"},
		{"assistant", "update submissions set record=json_set(record,'$.answer',26) where request_id='q1'"},
		{"mixed-answer", "update submissions set record=json_set(record,'$.answer',18) where request_id='q1'"},
		{"single-assistant", "update submissions set record=json_set(record,'$.answer',26) where request_id='q3'"},
		{"shared-assistant", "update submissions set record=json_set(record,'$.answer',18) where request_id in ('q0','q1','q2')"},
		{"intermediate", "update submissions set record=json_set(record,'$.answer',11) where request_id='q1'"},
		{"conversation", "update submissions set conversation_id=3,record=json_set(record,'$.conversationId',3) where request_id='q3'"},
		{"input", "update submissions set record=json_set(record,'$.entry',15) where request_id='q1'"},
		{"owner", "update tasks set record=json_set(record,'$.owner',25) where id=19"},
		{"generation", "update tasks set record=json_set(record,'$.state.outcome.status','failed') where id=8"},
		{"unfinished", "update tasks set record=json_set(record,'$.state.outcome.status','failed') where id=20"},
		{"prefix", "update tasks set record=json_set(record,'$.input.callId','c3') where id=29; update entries set record=json_set(record,'$.model[0].toolCallId','c3','$.model[0].toolName','unused') where id=30"},
		{"outcome", "update tasks set record=json_set(record,'$.state.outcome.result.entryId',21) where id=19"},
		{"backlink", "update entries set record=json_set(record,'$.byTaskId',19) where id=21"},
		{"name", "update entries set record=json_set(record,'$.model[0].toolName','stop') where id=21"},
		{"call", "update entries set record=json_set(record,'$.model[0].toolCallId','c1') where id=21"},
		{"parallel-order", "update submissions set record=json_set(record,'$.answer',22) where request_id='q2'"},
		{"serial-order", "update submissions set record=json_set(record,'$.answer',28) where request_id='q3'"},
		{"wrong-group", "update tasks set record=json_set(record,'$.state.outcome.result.control.terminate',json(iif(id=27,'true','false'))) where id in (27,29)"},
		{"no-terminate", "update tasks set record=json_remove(record,'$.state.outcome.result.control') where id=19"},
		{"native", "update submissions set native_answer_id=22"},
		{"native-turn", "update submissions set native_answer_id=30"},
		{"native-child", "update sessions set execution_id=3 where id=2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := splitHistoryCopy(t, root, "")
			switch tc.name {
			case "direct-tool-owner", "direct-failed", "direct-nonterminal", "v1-dispatched",
				"reset-after-dispatch", "reset", "forward", "backward", "assistant", "mixed-answer", "single-assistant", "shared-assistant", "intermediate",
				"generation", "unfinished", "prefix", "parallel-order", "serial-order", "wrong-group", "no-terminate":
				pending(t, dir)
			}
			path := filepath.Join(dir, "agents/b/state.sqlite")
			if strings.HasPrefix(tc.name, "native") {
				path = filepath.Join(dir, "control.sqlite")
			}
			c, e := sql.Open("sqlite", path)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			if tc.name == "shared-assistant" {
				// Keep the child receipt consistent so the execution check must reject the answer.
				if _, e = c.ExecContext(t.Context(), "attach ? as control", filepath.Join(dir, "control.sqlite")); e != nil {
					t.Fatal(e)
				}
				if _, e = c.ExecContext(t.Context(), "update control.submissions set native_answer_id=18 where id='result:q0'"); e != nil {
					t.Fatal(e)
				}
			}
			if _, e = c.ExecContext(t.Context(), tc.mutation); e != nil {
				t.Fatal(e)
			}
			if e = c.Close(); e != nil {
				t.Fatal(e)
			}
			keep := filepath.Join(dir, "execution-backup-keep")
			if e := os.Mkdir(keep, 0700); e != nil {
				t.Fatal(e)
			}
			before := splitDigests(t, dir)
			attempts := 1
			if tc.name == "owner" {
				attempts = 3
			}
			for range attempts {
				if e := upgrade.Storage(t.Context(), dir); e == nil {
					t.Fatal("accepted inconsistent answer")
				}
				if _, err := os.Lstat(filepath.Join(dir, ".execution-upgrade")); !os.IsNotExist(err) {
					t.Fatal("unexpected pending marker", err)
				}
				backups, e := filepath.Glob(filepath.Join(dir, "execution-backup-*"))
				if e != nil || len(backups) != 1 || backups[0] != keep || splitDigests(t, dir) != before {
					t.Fatal("failed upgrade changed source or left a backup", backups, e)
				}
			}
		})
	}
	// When two restarts import and then reopen the same history.
	dir := splitHistoryCopy(t, root, legacyRounds+v1)
	pending(t, dir)
	before := splitDigests(t, dir)
	for range 2 {
		a, e := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": "/usr/bin:/bin"}})
		check(e)
		check(a.Close())
	}
	backups, err := filepath.Glob(filepath.Join(dir, "execution-backup-*"))
	check(err)
	if len(backups) != 1 {
		t.Fatal("expected one backup after two starts", backups)
	}
	for i, bot := range []string{"a", "b"} {
		data, err := os.ReadFile(filepath.Join(backups[0], "agents", bot, "original"))
		check(err)
		if sha256.Sum256(data) != before[i+1] {
			t.Fatalf("upgrade changed source for %s", bot)
		}
	}
	// Then the native key, task identity and both directions of the result link agree.
	c, err := sql.Open("sqlite", filepath.Join(dir, "control.sqlite"))
	check(err)
	defer c.Close()
	var conversation int64
	check(c.QueryRowContext(ctx, `select s.execution_id from sessions s join submissions u on u.result_child_id=s.id
 join exec_entries e on e.id=u.native_answer_id and e.conversation_id=s.execution_id
 join exec_tasks t on t.id=e.record->>'byTaskId' and t.record->>'$.state.outcome.result.entryId'=e.id
 where s.bot_id='b' and s.execution_id<>2 and e.id>21 and e.record->>'kind'='pi.tool-result'
 and exists(select 1 from exec_submissions where conversation_id=2 and request_id='q0' and record->>'answer'=21)
 and exists(select 1 from exec_submissions where conversation_id=s.execution_id and request_id='q0' and record->>'answer'=e.id) and t.record->>'$.memos."dex.legacyTaskId"'=20
 and exists(select 1 from exec_tasks v join exec_entries r on r.id=v.record->>'$.state.outcome.result.entryId'
 where v.conversation_id=s.execution_id and v.record->>'$.memos."dex.legacyTaskId"'=12 and v.record->>'version'=1
 and v.record->>'$.input.kind'='model' and v.record->>'$.state.outcome.result.kind'='model' and r.record->>'byTaskId'=v.id)
 and (select count(*) from exec_submissions where conversation_id=s.execution_id and record->>'answer'=e.id)=3
 and (select count(*) from submissions where id in ('q0','q3') and status='done')=2
 and (select count(*) from submissions where result_child_id=s.id)=1
 and (select count(*) from exec_submissions)=6 and (select count(*) from exec_tasks)=10`).Scan(&conversation))
	b, err := engine.New(engine.Config{DataDir: dir, Home: t.TempDir(), BaseEnv: map[string]string{"PATH": "/usr/bin:/bin"}, Vault: vaulttest.New(t, dir), FakeModel: true})
	check(err)
	defer b.Close(t.Context())
	ref := engine.Ref{BotID: "b", ID: conversation}
	history := func() []engine.Item { h, e := b.History(ctx, ref, math.MaxInt64, 40); check(e); return h.Items }
	items := history()
	var ids []string
	for _, item := range items {
		if item.Kind == "user" {
			ids = append(ids, item.ID)
		}
	}
	if !slices.Equal(ids, []string{"q0", "q1", "q2", "q3", "legacy"}) {
		t.Fatal("lost original inputs", items)
	}
	sub, err := b.Submit(ctx, ref, engine.Input{RequestID: "legacy", Kind: "message", Origin: "web", Content: "legacy", Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}})
	check(err)
	out, err := sub.Wait(ctx)
	check(err)
	if out.Status != "done" || out.AnswerID != conversation+103 || len(history()) != len(items) {
		t.Fatal(out, items)
	}
	sub, err = b.Submit(ctx, ref, engine.Input{RequestID: "q0", Kind: "message", Origin: "web", Content: "q0", Model: engine.ModelRef{Provider: "faux", ModelID: "echo"}})
	check(err)
	out, err = sub.Wait(ctx)
	check(err)
	if out.Status != "done" || out.AnswerID != conversation+19 || !slices.Equal(out.RunInputIDs, ids[:3]) || len(history()) != len(items) {
		t.Fatal(out, items)
	}
}

// Reduced bdea26ac records. Tasks 19 and 20 run together and finish in reverse.
// Tasks 27 and 29 run sequentially. Termination leaves c3 unstarted.
const terminalHistory = `
 update durable_metadata set next_id='31',next_seq=31;
 insert into conversations values(2,null,null,'{"id":2}'),(3,null,null,'{"id":3}');
 with inputs(id,request,entry,answer) as (values(7,'q0',6,21),(13,'q1',16,21),(14,'q2',17,21),(24,'q3',23,30))
 insert into submissions select id,2,request,'done',json_object('id',id,'conversationId',2,'requestId',request,'type','input','status','done','entry',entry,'answer',answer) from inputs;
 insert into entries select record->>'entry',2,null,record->>'entry',json_object('id',record->>'entry','conversationId',2,'kind','dex.user',
 'data',json_object('requestId',request_id,'kind','message','origin','web'),'model',json_array(json_object('role','user','content',request_id,'timestamp',1))) from submissions;
 insert into tasks select id,2,'pi.generation','terminal',0,0,json_object('id',id,'conversationId',2,'kind','pi.generation','version',3,'input',json('{}'),
 'background',json('false'),'abortRequested',json('false'),'state',json('{"status":"terminal","outcome":{"status":"completed"}}')) from (select 8 id union all select 25);
 with assistants(id,gen,calls) as (values(11,8,'["hold"]'),(18,8,'["stop","plain"]'),(26,25,'["plain","stop","unused"]'))
 insert into entries select id,2,null,id,json_object('id',id,'conversationId',2,'kind','pi.assistant','byTaskId',gen,
 'model',json_array(json_object('role','assistant','content',json((select json_group_array(json_object('type','toolCall','id','c'||(key+1),'name',value,'arguments',json('{}'))) from json_each(calls)))))) from assistants;
 with tools(id,gen,assistant,call,result,stop) as (values(12,8,11,'c1',15,0),(19,8,18,'c1',22,1),(20,8,18,'c2',21,0),(27,25,26,'c1',28,0),(29,25,26,'c2',30,1))
 insert into tasks select id,2,'pi.tool','terminal',0,0,json_object('id',id,'conversationId',2,'kind','pi.tool','version',5,'owner',gen,
 'input',json_object('kind','model','assistant',assistant,'callId',call),'background',json('false'),'abortRequested',json('false'),
 'state',json_object('status','terminal','outcome',json_object('status','completed','result',json_object('kind','model','entryId',result,'control',json_object('terminate',json(iif(stop,'true','false'))))))) from tools;
 with results(id,task,call,name) as (values(15,12,'c1','hold'),(22,19,'c1','stop'),(21,20,'c2','plain'),(28,27,'c1','plain'),(30,29,'c2','stop'))
 insert into entries select id,2,null,id,json_object('id',id,'conversationId',2,'kind','pi.tool-result','byTaskId',task,
 'model',json_array(json_object('role','toolResult','toolCallId',call,'toolName',name,'content',json_array(json_object('type','text','text',name))))) from results;
 insert into record_ids select id,'conversation' from conversations union all select id,'entry' from entries union all select id,'task' from tasks union all select id,'submission' from submissions;`

// A legacy run spans two model tasks. The first assistant (101) dispatches
// a tool and the next assistant (105) answers the original input.
const legacyRounds = `
 update durable_metadata set next_id=120,next_seq=120;
 insert into submissions values(97,2,'legacy','done','{"id":97,"conversationId":2,"requestId":"legacy","type":"input","status":"done","entry":98,"answer":105}');
 insert into entries values
 (98,2,null,98,'{"id":98,"conversationId":2,"kind":"dex.user","data":{"requestId":"legacy","kind":"message","origin":"web"},"model":[{"role":"user","content":"legacy","timestamp":1}]}'),
 (101,2,null,101,'{"id":101,"conversationId":2,"kind":"pi.assistant","byTaskId":99,"model":[{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"hold","arguments":{}}]}]}'),
 (103,2,null,103,'{"id":103,"conversationId":2,"kind":"pi.tool-result","byTaskId":102,"model":[{"role":"toolResult","toolCallId":"c1","toolName":"hold","content":[]}]}'),
 (105,2,null,105,'{"id":105,"conversationId":2,"kind":"pi.assistant","byTaskId":104,"model":[{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}]}');
 insert into tasks select 102,2,kind,status,0,0,json_set(record,'$.id',102,'$.owner',99,'$.input.assistant',101,'$.state.outcome.result.entryId',103) from tasks where id=12;
 update tasks set record=json_set(json_remove(record,'$.state.outcome.result.control'),'$.state.outcome.status','failed',
 '$.state.outcome.error',json_object('message','Tool hold threw')) where id=102;
 update entries set record=json_set(record,'$.model[0].isError',json('true')) where id=103;
 with gens(g,a) as (values(99,101),(104,105))
 insert into tasks select g,2,kind,status,0,0,json_set(record,'$.id',g,'$.state.outcome.result',json_object('entryId',a)) from tasks,gens where id=8;
 insert into record_ids values(97,'submission'),(98,'entry'),(99,'task'),(101,'entry'),(102,'task'),(103,'entry'),(104,'task'),(105,'entry');`

const legacyMixed = `
 update entries set record=json_set(record,'$.model[0].content',json('[{"type":"toolCall","id":"c1","name":"stop","arguments":{}},{"type":"toolCall","id":"c2","name":"plain","arguments":{}}]'),'$.model[0].stopReason','toolUse') where id=105;
 insert into tasks select id+87,2,kind,status,0,0,json_set(record,'$.id',id+87,'$.owner',104,'$.input.assistant',105,'$.state.outcome.result.entryId',(record->>'$.state.outcome.result.entryId')+87) from tasks where id in (19,20);
 insert into entries select id+87,2,null,id+87,json_set(record,'$.id',id+87,'$.byTaskId',(record->>'byTaskId')+87) from entries where id in (21,22);
 insert into record_ids values(106,'task'),(107,'task'),(108,'entry'),(109,'entry');`
