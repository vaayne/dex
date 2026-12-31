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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

// Only the synthetic, settled T-321 record shapes are accepted.
func (s *store321) validNext(schema string) bool {
	var raw string
	var maxID int64
	s.check(s.QueryRow("select next_id,coalesce((select max(id) from "+schema+".record_ids),0) from "+schema+".durable_metadata").Scan(&raw, &maxID))
	id, e := strconv.ParseInt(raw, 10, 64)
	return e == nil && id >= 2 && id < 1<<52 && id > maxID && strconv.FormatInt(id, 10) == raw
}

func (s *store321) native(schema string) bool {
	if !s.validNext(schema) {
		return false
	}
	for _, bad := range []string{
		`tasks where status is not 'terminal' or abort_requested is not 0 or background is not 0 or kind is null or kind not in ('pi.tool','pi.generation') or json_extract(record,'$.kind') is not kind or json_extract(record,'$.state.status') is not 'terminal' or json_extract(record,'$.state.outcome.status') is not 'completed'`,
		`submissions where status is not 'done' or json_extract(record,'$.status') is not 'done' or json_extract(record,'$.type') is not 'input'`,
		`entries where head is not null or (json_extract(record,'$.kind') in ('dex.user','dex.task_wake','dex.wake','dex.session_result','pi.system','pi.assistant','pi.tool-result')) is not true`,
		// Also reject orphan user entries that a submission-first check cannot see.
		`entries e where json_extract(e.record,'$.kind')='dex.user' and not exists(
			select 1 from ` + schema + `.submissions a
			where a.conversation_id=e.conversation_id and json_extract(a.record,'$.entry')=e.id)`,
		`record_ids where (record_type in ('entry','document','submission','task','conversation')) is not true`,
		`conversations where owner_task_id is not null or owner_conversation_id is not null`,
		`documents where (kind in ('pi.agent','pi.inbox','pi.live','pi.usage')) is not true or json_extract(record,'$.kind') is not kind or scope_kind is not 'conversation' or json_extract(record,'$.scope.kind') is not 'conversation' or retired_at is not null`,
		`document_revisions r left join ` + schema + `.documents d on d.id=r.document_id where d.id is null or r.kind is not 'base' or r.version is not case d.kind when 'pi.live' then 4 else 1 end or (d.kind='pi.live' and cast(content as text) is not '{}') or (d.kind='pi.inbox' and (json_type(content,'$.items') is not 'array' or json_array_length(content,'$.items') is not 0)) or (d.kind='pi.agent' and exists(select 1 from json_tree(r.content) where key in ('runnerId','cliRunnerId') and value is not '' and value is not 'local'))`,
	} {
		if s.num("select count(*) from "+schema+"."+bad) != 0 {
			return false
		}
	}
	return s.num(strings.ReplaceAll(`select (select version from @.durable_schema) is 3 and
(select count(*) from @.sqlite_master where type='table')=9 and
((select next_seq from @.durable_metadata)>coalesce((select max(seq) from (select commit_seq seq from @.entries union all select seq from @.document_revisions)),0)) is true`, "@", schema)) == 1
}

func (s *store321) audit(schema, bot string) error {
	s.integrity(schema)
	// SubmissionByRequest looks up the indexed key but returns the JSON record.
	// Reject disagreement before remapping IDs, including SQLite type coercions.
	if s.num(strings.ReplaceAll(`select exists(
		select 1 from @.submissions a
		left join @.entries e on e.id=json_extract(a.record,'$.entry') and e.conversation_id=a.conversation_id
		where json_type(a.record,'$.requestId') is not 'text'
		   or json_extract(a.record,'$.requestId') is not a.request_id
		   or length(trim(a.request_id))=0
		   or json_type(a.record,'$.conversationId') is not 'integer'
		   or json_extract(a.record,'$.conversationId') is not a.conversation_id
		   or json_type(a.record,'$.entry') is not 'integer'
		   or json_extract(e.record,'$.kind') is not 'dex.user'
		   or json_type(e.record,'$.data.requestId') is not 'text'
		   or json_extract(e.record,'$.data.requestId') is not a.request_id
	) or exists(select 1 from @.submissions group by conversation_id,request_id having count(*)>1)`, "@", schema)) != 0 {
		return fmt.Errorf("%s submission requestId does not uniquely match request_id and its input", bot)
	}
	if s.num(strings.ReplaceAll(`select exists(
		select 1 from @.submissions a
		left join @.entries e on e.id=json_extract(a.record,'$.answer') and e.conversation_id=a.conversation_id
		where json_type(a.record,'$.answer') is not 'integer'
		   or json_extract(e.record,'$.kind') is not 'pi.assistant'
	)`, "@", schema)) != 0 {
		return fmt.Errorf("%s submission answer does not reference an assistant entry", bot)
	}
	if !s.native(schema) {
		return fmt.Errorf("%s unsupported native records in %s", bot, schema)
	}
	for _, bad := range []string{
		`entries e where json_extract(record,'$.conversationId') is not conversation_id or (json_extract(record,'$.byTaskId') is not null and not exists(select 1 from @.tasks t where t.id=json_extract(e.record,'$.byTaskId') and t.conversation_id=e.conversation_id))`,
		`documents where json_extract(record,'$.scope.conversationId') is not owner_id or json_extract(record,'$.createdAt') is not created_at`,
		`tasks t where json_extract(record,'$.conversationId') is not conversation_id or (kind='pi.tool' and (not exists(select 1 from @.tasks g where g.id=json_extract(t.record,'$.owner') and g.conversation_id=t.conversation_id) or not exists(select 1 from @.entries e where e.id=json_extract(t.record,'$.input.assistant') and e.conversation_id=t.conversation_id) or not exists(select 1 from @.entries e where e.id=json_extract(t.record,'$.state.outcome.result.entryId') and e.conversation_id=t.conversation_id)))`,
	} {
		s.require("not exists(select 1 from " + schema + "." + strings.ReplaceAll(bad, "@", schema) + ")")
	}
	var total int64
	for _, k := range []string{"conversation", "entry", "task", "submission", "document"} {
		table := schema + "." + k + "s"
		if k == "entry" {
			table = schema + ".entries"
		}
		total += s.num("select count(*) from " + table)
		s.require("not exists(select 1 from "+table+" x left join "+schema+".record_ids r using(id) where r.record_type is not ? or json_extract(x.record,'$.id') is not x.id)", k)
	}
	s.require("(select count(*) from "+schema+".record_ids)=?", total)
	s.t.Log(schema, "records", total, "next_id", s.num("select next_id from "+schema+".durable_metadata"), "next_seq", s.num("select next_seq from "+schema+".durable_metadata"))
	return nil
}

func (s *store321) importMain(bot string, session int64) int64 {
	s.check(s.audit("src", bot))
	s.require("(select count(*) from src.conversations)=1 and (select id from src.conversations)=2 and not exists(select 1 from src.conversations where json_type(record,'$.parent')='object')")
	s.require("not exists(select 1 from src.entries where conversation_id<>2) and not exists(select 1 from src.documents where owner_id<>2) and not exists(select 1 from src.tasks where conversation_id<>2) and not exists(select 1 from src.submissions where conversation_id<>2)")
	s.require("not exists(select 1 from src.submissions a left join main.submissions b on a.request_id=b.id where b.session_id is not ?)", session)
	s.require("not exists(select 1 from main.submissions b where session_id=? and not exists(select 1 from src.submissions a where a.request_id=b.id))", session)
	s.require("exists(select 1 from sessions where id=? and bot_id=? and execution_id=(select next_id from durable_metadata))", session, bot)
	id := s.num("select next_id-2 from durable_metadata")
	seq := s.num("select next_seq-1 from durable_metadata")
	s.require("(select next_seq+? < 9007199254740991 and next_id+? < 9007199254740991 from src.durable_metadata)", seq, id)
	s.run("insert into exec_record_ids(id,record_type,bot_id) select id+?,record_type,? from src.record_ids", id, bot)
	s.require(`not exists(select 1 from src.conversations c,json_each(c.record) j where j.key not in ('id'))`)
	s.require(`not exists(select 1 from src.submissions a,json_each(a.record) j where j.key not in ('id','conversationId','requestId','type','status','entry','answer','trace'))`)
	s.require(`not exists(select 1 from src.documents d,json_each(d.record) j where j.key not in ('id','kind','scope','history','fork','key','createdAt','retiredAt'))`)
	s.require(`not exists(select 1 from src.entries e, json_each(e.record) j where j.key not in ('id','conversationId','kind','model','data','byTaskId'))`)
	s.require(`not exists(select 1 from src.tasks t, json_each(t.record) j where j.key not in ('id','conversationId','kind','version','input','background','abortRequested','state','owner','memos','startedAt','endedAt'))`)
	// Only rewrite structural IDs. Model text, tool arguments, opaque receipts and historical authors remain evidence.
	for _, r := range []struct{ table, cols, refs string }{
		{"conversations", "id+@,null,null", "id"},
		{"entries", "id+@,conversation_id+@,null,commit_seq+#", "id conversationId byTaskId"},
		{"submissions", "id+@,conversation_id+@,request_id,status", "id conversationId entry answer"},
		{"documents", "id+@,kind,family,key_value,scope_kind,owner_id+@,created_at+#,null", "id scope.conversationId"},
		{"tasks", "id+@,conversation_id+@,kind,status,abort_requested,background", "id conversationId owner input.assistant state.outcome.result.entryId"},
	} {
		expr := "json_replace(record"
		for ref := range strings.FieldsSeq(r.refs) {
			p := "'$." + ref + "'"
			expr += "," + p + ",json_extract(record," + p + ")+@"
		}
		if r.table == "documents" {
			expr += ",'$.createdAt',json_extract(record,'$.createdAt')+#"
		}
		q := "insert into exec_" + r.table + " select " + r.cols + "," + expr + ") from src." + r.table
		s.run(strings.NewReplacer("@", fmt.Sprint(id), "#", fmt.Sprint(seq)).Replace(q))
	}
	s.run("insert into exec_document_revisions select document_id+?,seq+?,kind,version,content from src.document_revisions", id, seq)
	s.run("update durable_metadata set next_id=(select next_id+? from src.durable_metadata),next_seq=(select next_seq+? from src.durable_metadata)", id, seq)

	s.require("(select count(*) from exec_record_ids where bot_id=?)=(select count(*) from src.record_ids)", bot)
	s.require(`not exists(select 1 from operations o where o.bot_id=? and not exists(select 1 from src.tasks t where o.key=o.bot_id||'/'||t.id and t.kind='pi.tool' and o.session_id=? and o.source_request_id=json_extract(t.record,'$.memos."dex.sourceRequestId"')))`, bot, session)
	s.run("update operations set key=bot_id||'/'||(cast(substr(key,instr(key,'/')+1) as integer)+?) where bot_id=?", id, bot)
	s.require("not exists(select document_id+?,seq+?,kind,version,content from src.document_revisions except select document_id,seq,kind,version,content from exec_document_revisions)", id, seq)
	return id + 2
}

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
		fixture.run("begin")
		for _, raw := range []string{"1", "02", "bad", "9223372036854775808"} {
			fixture.run("update durable_metadata set next_id=?", raw)
			if fixture.native("main") {
				t.Fatal("accepted", raw)
			}
		}
		fixture.run("rollback")
		fixture.run("begin;update tasks set status='running'")
		if fixture.native("main") {
			t.Fatal("accepted running work")
		}
		fixture.run("rollback")
		// Local reads do not emit control receipts. Model a settled control tool memo and receipt.
		fixture.run(`update tasks set record=json_set(record,'$.memos."dex.sourceRequestId"',?) where kind='pi.tool'`, bot)
		tool := fixture.num("select id from tasks where kind='pi.tool'")
		l.check(legacy.Close())
		l.check(q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: bot, Name: bot}))
		row, e := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: bot, ChannelKey: "main", Title: bot})
		l.check(e)
		_, e = q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{ID: bot, SessionID: row.ID, Source: db.SourceUser, Origin: "web", Attachments: "null"})
		l.check(e)
		s.run("update sessions set execution_id=2 where id=?", row.ID)
		s.run("update submissions set status='done',answer=? where id=?", "tool: "+bot, bot)
		s.run("insert into operations values(?,?,?,?,'read','{}')", fmt.Sprintf("%s/%d", bot, tool), bot, row.ID, bot)
		refs = append(refs, ref)
	}
	s.require("(select count(*) from sessions where execution_id=2)=2")
	l.check(conn.Close())
	before := l.digest(data)
	convert := func(source, fault string) (string, error) {
		work := l.clone(source)
		old := l.open(work)
		defer old.Close()
		old.integrity("main")
		old.require("(select count(*) from sessions)=2 and not exists(select 1 from submissions where native_answer_id is not null or status!='done') and not exists(select 1 from operations o left join sessions c on c.id=o.session_id where c.bot_id is not o.bot_id)")
		if fault == "missing" {
			l.check(os.Rename(filepath.Join(work, "agents", "Cherry", "state.sqlite"), filepath.Join(work, "misplaced")))
		}
		directories, e := os.ReadDir(filepath.Join(work, "agents"))
		l.check(e)
		if len(directories) != len(refs) {
			return "", fmt.Errorf("unexpected legacy database set")
		}
		offset := int64(0)
		for _, ref := range refs {
			path := filepath.Join(work, "agents", ref.BotID, "state.sqlite")
			files, e := os.ReadDir(filepath.Dir(path))
			if e != nil {
				return "", e
			}
			if len(files) != 1 || files[0].Name() != "state.sqlite" {
				return "", fmt.Errorf("expected exactly one state.sqlite for %s", ref.BotID)
			}
			if _, e := os.Stat(path); e != nil {
				return "", e
			}
			old.run("attach ? as src", "file:"+path+"?mode=ro")
			if err := old.audit("src", ref.BotID); err != nil {
				return "", err
			}
			old.require("(select count(*) from src.conversations)=1 and (select id from src.conversations)=?", ref.ID)
			old.require("(select count(*) from sessions where bot_id=? and execution_id=?)=1", ref.BotID, ref.ID)
			old.run("update sessions set execution_id=? where bot_id=? and execution_id=?", ref.ID+offset, ref.BotID, ref.ID)
			offset += old.num("select next_id-2 from src.durable_metadata")
			old.run("detach src")
		}
		l.check(old.Close())
		migrated, e := db.Open(ctx, filepath.Join(work, "control.sqlite"))
		l.check(e)
		defer migrated.Close()
		migrated.SetMaxOpenConns(1)
		dst := &store321{l, migrated}
		for i, ref := range refs {
			path := filepath.Join(work, "agents", ref.BotID, "state.sqlite")
			dst.run("attach ? as src", "file:"+path+"?mode=ro")
			dst.run("begin immediate")
			sid := dst.num("select id from sessions where bot_id=?", ref.BotID)
			id := dst.importMain(ref.BotID, sid)
			if fault == "database" && i == 1 {
				_, e := dst.Exec("insert into exec_record_ids select * from exec_record_ids")
				dst.run("rollback")
				return "", e
			}
			dst.run("commit")
			dst.run("detach src")
			t.Log(ref.BotID, "legacy 2 imported as", id)
			target := filepath.Join(t.TempDir(), "legacy")
			if fault == "file" && i == 1 {
				l.check(os.Mkdir(target, 0700))
			}
			if e := os.Rename(path, target); e != nil {
				return "", e
			}
		}
		dst.integrity("main")
		dst.require("not exists(select 1 from sessions c left join exec_conversations x on x.id=c.execution_id left join exec_record_ids r on r.id=x.id where r.bot_id is not c.bot_id)")
		dst.require(`(select count(*) from operations o join exec_tasks t on o.key=o.bot_id||'/'||t.id join sessions c on c.id=o.session_id and c.execution_id=t.conversation_id where t.kind='pi.tool')=2`)
		return work, migrated.Close()
	}
	for _, fault := range []string{"missing", "database", "file"} {
		result, e := convert(data, fault)
		if result != "" || e == nil || !maps.Equal(before, l.digest(data)) {
			t.Fatal(fault, result, e)
		}
		t.Log("rejected partial import", fault, e)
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
			if work != "" || err == nil || !strings.Contains(err.Error(), "Cherry submission") {
				t.Fatalf("expected rejection of invalid Cherry submission, got work=%q err=%v", work, err)
			}
			t.Log(err)
		})
	}
	work, e := convert(data, "")
	l.check(e)
	if !maps.Equal(before, l.digest(data)) {
		t.Fatal("source changed")
	}
	s = l.open(work)
	defer s.Close()
	for i := range refs {
		refs[i].ID = s.num("select execution_id from sessions where bot_id=?", refs[i].BotID)
	}
	b := start(work)
	for _, ref := range refs {
		r := engine.TaskContext{BotID: ref.BotID, ConversationID: ref.ID, SourceRequestID: ref.BotID}
		c, receipt, e := session.ToolSource(ctx, sqlc.New(s.DB), r)
		l.check(e)
		if c.ID != receipt.SessionID || c.BotID != ref.BotID {
			t.Fatal("wrong receipt")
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
