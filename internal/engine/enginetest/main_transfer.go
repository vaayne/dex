//go:build rehearsal

package enginetest

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The only entry point allocates all roots. No path, backup or DSN input.
type Lab321 struct {
	source string
	t      *testing.T
}

func New321(t *testing.T) *Lab321 { return &Lab321{t.TempDir(), t} }

func (l *Lab321) Source() string { return l.source }

func (l *Lab321) check(e error) {
	l.t.Helper()
	if e != nil {
		l.t.Fatal(e)
	}
}

func (l *Lab321) digest(root string) map[string][32]byte {
	m := map[string][32]byte{}
	l.check(fs.WalkDir(os.DirFS(root), ".", func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			m[path+"/"] = [32]byte{}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("special file %s", path)
		}
		b, e := os.ReadFile(filepath.Join(root, path))
		if strings.HasSuffix(path, "-wal") && len(b) > 0 {
			return fmt.Errorf("uncheckpointed %s", path)
		}
		m[path] = sha256.Sum256(b)
		return e
	}))
	return m
}

func (l *Lab321) clone(src string) string {
	m := l.digest(src)
	dst := l.t.TempDir()
	l.check(os.CopyFS(dst, os.DirFS(src)))
	if !maps.Equal(m, l.digest(dst)) || !maps.Equal(m, l.digest(src)) {
		l.t.Fatal("snapshot changed")
	}
	l.t.Log("verified snapshot entries", len(m))
	return dst
}

type store321 struct {
	*Lab321
	*sql.DB
}

func (l *Lab321) open(root string) *store321 {
	db, e := sql.Open("sqlite", "file:"+filepath.Join(root, "control.sqlite")+"?mode=rw&_pragma=foreign_keys(1)")
	l.check(e)
	db.SetMaxOpenConns(1)
	return &store321{l, db}
}

func (s *store321) run(q string, args ...any) {
	s.t.Helper()
	if _, e := s.Exec(q, args...); e != nil {
		s.t.Fatal(q, e)
	}
}

func (s *store321) num(q string, args ...any) int64 {
	s.t.Helper()
	var n int64
	s.check(s.QueryRow(q, args...).Scan(&n))
	return n
}

func (s *store321) require(q string, args ...any) {
	s.t.Helper()
	if s.num("select ("+q+") is true", args...) != 1 {
		s.t.Fatal(q, args)
	}
}

func (s *store321) integrity(schema string) {
	s.require("not exists(select * from pragma_foreign_key_check(NULL,?))", schema)
	var result string
	s.check(s.QueryRow("pragma " + schema + ".integrity_check").Scan(&result))
	if result != "ok" {
		s.t.Fatal(result)
	}
}

func (s *store321) quiet(current int64) bool {
	return current == 0 && s.num(`select not exists(select 1 from submissions where status is not 'done' or source is null or channel_context is not '{}' or (native_answer_id is not null and result_child_id is null) or stop_requested)
and not exists(select 1 from sessions where abort_pending)
and not exists(select 1 from tasks where status is not 'done' or responsible_session_id is not null)
and not exists(select 1 from outbox_messages)`) == 1
}

func (s *store321) empty(id int64) bool {
	return s.num("select count(*) from sessions where id=? and execution_id is null and not exists(select 1 from submissions where session_id=?)", id, id) == 1
}

// This fixture has exactly one plain-text upload. Reject other layouts, including
// model suffixes that cannot be distinguished from user content.
func (s *store321) rebaseUpload(root, bot, sourceBot string) {
	s.require("(select count(*) from submissions where json_array_length(attachments)>0)=1")
	s.require("(select count(*) from exec_entries where json_array_length(record,'$.data.attachments')>0)=1")
	var id int64
	var upload, rel, user, model string
	s.check(s.QueryRow(`select e.id,json_extract(a.attachments,'$[0].id'),json_extract(a.attachments,'$[0].path'),a.content,json_extract(e.record,'$.model[0].content')
from exec_entries e join submissions a on a.id=json_extract(e.record,'$.data.requestId')
join sessions c on c.id=a.session_id and c.execution_id=e.conversation_id
where c.bot_id=? and json_extract(e.record,'$.kind')='dex.user' and json_extract(e.record,'$.data.content')=a.content
and json_array_length(a.attachments)=1 and json_extract(e.record,'$.data.attachments[0].path')=json_extract(a.attachments,'$[0].path')
and json_extract(e.record,'$.data.attachments[0].id')=json_extract(a.attachments,'$[0].id')
and json_array_length(e.record,'$.data.attachments')=1 and json_array_length(e.record,'$.model')=1 and json_extract(e.record,'$.model[0].role')='user'`, bot).Scan(&id, &upload, &rel, &user, &model))
	if !filepath.IsLocal(rel) || upload == "" || upload == "." || upload == ".." || rel != "uploads/"+upload+"/notes.txt" || strings.ContainsAny(upload, "/\\") {
		s.t.Fatal("unsupported upload")
	}
	prefix := user + "\n\nAttached files:\n- "
	if model != prefix+filepath.Join(s.source, "agents", sourceBot, "workspace", rel) {
		s.t.Fatal("unsupported model attachment layout")
	}
	dst := filepath.Join(root, "agents", bot, "workspace", rel)
	s.run(`update exec_entries set record=json_replace(record,'$.model[0].content',?) where id=?`, prefix+dst, id)

}

// At this baseline Bot defaults resolve to local. A provider can pin a Runner.
// Reject pins across the source Bot, and any target override of Project defaults.
func (s *store321) compatible(old, next int64) bool {
	return s.num(`select exists(select 1 from sessions m join bots b on m.bot_id=b.id join sessions x on x.id=?
where m.id=? and m.cwd like '/%' and x.runner_id='' and x.cwd=''
and not exists(select 1 from sessions a where a.bot_id=b.id and a.runner_id is not '')
and not exists(select 1 from providers where id in (b.model_provider,b.fallback_provider,m.model_provider) and runner_id is not '')
and not exists(select 1 from submissions where session_sender_id=m.id))`, next, old) == 1
}

func (l *Lab321) Rehearse() (string, string) {
	if l == nil || l.source == "" || l.t == nil {
		panic("uninitialized synthetic lab")
	}
	db := l.open(l.source)
	var busy, a, b int
	l.check(db.QueryRow("pragma wal_checkpoint(truncate)").Scan(&busy, &a, &b))
	if busy != 0 {
		l.t.Fatal("writer")
	}
	l.check(db.Close())
	backup := l.clone(l.source)
	restored := l.clone(backup)
	work := l.clone(backup)
	s := l.open(work)
	defer s.Close()
	s.integrity("main")
	s.t.Log("checking current session, active task, pending receipt and outbox")
	if !s.quiet(0) || s.quiet(1) {
		l.t.Fatal("current or unsettled", s.num("select count(*) from tasks where status!='done' or responsible_session_id is not null"))
	}
	s.run("begin")
	s.run(`insert into outbox_messages(id,event_id,bot_id,session_id,kind,peer,created_at) select 'pending','synthetic',bot_id,id,'reply','telegram:synthetic',1 from sessions where bot_id=(select id from bots where name='Dex')`)
	if s.quiet(0) {
		l.t.Fatal("accepted outbox")
	}
	s.run("rollback")
	s.run("begin")
	s.run("update tasks set status='in_progress'")
	if s.quiet(0) {
		l.t.Fatal("accepted active task")
	}
	s.run("rollback")
	s.run("begin")
	s.run("update submissions set status='pending'")
	if s.quiet(0) {
		l.t.Fatal("accepted pending")
	}
	s.run("rollback")
	s.require("exists(select 1 from bots where id='default' and name='Anna')")
	var sourceDex string
	l.check(s.QueryRow("select id from bots where name='Dex' and id!='default'").Scan(&sourceDex))
	var coder string
	l.check(s.QueryRow("select id from bots where name='Coder'").Scan(&coder))
	s.run("begin immediate")
	s.run("pragma defer_foreign_keys=on")
	records := s.num("select count(*) from exec_record_ids")
	for _, name := range []string{"Dex", "Cherry", "Recally"} {
		var b, p string
		var old, next int64
		l.check(s.QueryRow(`select b.id,p.id,m.id,x.id from bots b join sessions m on m.bot_id=b.id and m.channel_key='main' join projects p on p.name=b.name join sessions x on x.id=p.main_session_id and x.bot_id='coordinator' and x.project_id=p.id and x.channel_key='project:'||p.id where b.name=? and p.instructions='' and p.workdir is null`, name).Scan(&b, &p, &old, &next))
		if b == "default" || b == coder || b == "coordinator" {
			l.t.Fatal("protected Bot", b)
		}
		if !s.compatible(old, next) {
			l.t.Fatal("runner, cwd or sender conflict")
		}
		for _, test := range []struct {
			q  string
			id int64
		}{
			{"insert into providers(id,name,api,created_at,runner_id) select model_provider,'synthetic','oar',1,'remote' from bots where id=(select bot_id from sessions where id=?)", old},
			{"update sessions set runner_id='remote' where id=?", old},
			{"update sessions set runner_id='remote' where id=?", next},
			{"update sessions set cwd='/override' where id=?", next},
			{"update submissions set session_sender_id=?", old},
		} {
			s.run("savepoint probe")
			s.run(test.q, test.id)
			if s.compatible(old, next) {
				l.t.Fatal("accepted", test.q)
			}
			s.run("rollback to probe; release probe")
		}
		s.t.Log(name, "rejected sender, provider runner, source runner and target runner/cwd")
		if !s.empty(next) {
			l.t.Fatal("occupied project")
		}
		s.run("savepoint probe")
		s.run("update sessions set execution_id=999 where id=?", next)
		if s.empty(next) {
			l.t.Fatal("accepted collision")
		}
		s.run("rollback to probe; release probe")
		s.require("(select count(*) from sessions where bot_id=?)=1", b)
		var cwd string
		l.check(s.QueryRow("select cwd from sessions where id=?", old).Scan(&cwd))
		execution := s.num("select coalesce(execution_id,0) from sessions where id=?", old)
		s.require("not exists(select 1 from exec_conversations c join conversation_owners o on o.conversation_id=c.id where o.bot_id=? and c.id<>?)", b, execution)
		s.require(`not exists(select 1 from operations o where o.bot_id=? and not exists(select 1 from exec_tasks t where o.key=o.bot_id||'/'||t.id and t.kind='pi.tool' and o.session_id=? and o.source_request_id=json_extract(t.record,'$.memos."dex.sourceRequestId"')))`, b, old)
		s.run("create temp table target as select * from projects where id=?", p)
		s.run("delete from projects where id=?", p)
		s.run("delete from sessions where id=?", next)
		s.run("update sessions set bot_id='coordinator',project_id=?,channel_key='project:'||?,cwd='',runner_id='' where id=?", p, p, old)
		s.run("update target set main_session_id=?,instructions=(select instructions from bots where id=?),workdir=json_object('runnerId','local','path',?)", old, b, cwd)
		s.run("insert into projects select * from target")
		s.run("drop table target")
		s.run("update conversation_owners set bot_id='coordinator' where bot_id=?", b)
		s.run("update operations set key='coordinator/'||substr(key,instr(key,'/')+1),bot_id='coordinator' where bot_id=?", b)
		s.run("update tasks set project_id=? where creator_id=?", p, b)
		s.run("update sessions set project_id=? where parent_id=? or id in(select session_id from task_sessions join tasks on tasks.id=task_id where project_id=?)", p, old, p)
		s.run("delete from bots where id=?", b)
		s.require("exists(select 1 from sessions where id=? and coalesce(execution_id,0)=? and project_id=?)", old, execution, p)
		l.t.Log(name, "retained Session", old, "execution", execution)
		mem := filepath.Join(work, "memory", "agents")
		l.check(os.CopyFS(filepath.Join(mem, "project-"+p), os.DirFS(filepath.Join(mem, b))))
		if name == "Dex" {
			uploads := func(bot string) string { return filepath.Join(work, "agents", bot, "workspace", "uploads") }
			l.check(os.CopyFS(uploads("coordinator"), os.DirFS(uploads(b))))
		}
		quarantine := l.t.TempDir()
		l.check(os.Rename(filepath.Join(mem, b), filepath.Join(quarantine, "memory")))
		l.check(os.Rename(filepath.Join(work, "agents", b), filepath.Join(quarantine, "agent")))
	}
	s.integrity("main")
	s.require("(select count(*) from bots)=3 and (select count(*) from bots where id in ('default','coordinator',?))=3", coder)
	s.require("(select count(distinct execution_id) from sessions where id in (select main_session_id from projects where name in ('Dex','Cherry')) and execution_id is not null)=2")
	s.require("not exists(select 1 from operations o where o.bot_id='coordinator' and not exists(select 1 from exec_tasks t join main.sessions c on c.execution_id=t.conversation_id and c.id=o.session_id where o.key='coordinator/'||t.id and t.kind='pi.tool'))")
	s.require("(select count(*) from sessions where bot_id=? and project_id=(select id from projects where name='Dex'))=2", coder)
	s.require("(select count(*) from task_inputs i join task_sessions x using(task_id) join submissions a on a.id=i.submission_id and a.session_id=x.session_id)>0")
	s.require("(select count(*) from exec_record_ids)=?", records)
	s.rebaseUpload(work, "coordinator", sourceDex)
	s.run("commit")
	l.check(s.Close())
	r := l.open(restored)
	defer r.Close()
	r.rebaseUpload(restored, sourceDex, sourceDex)
	l.check(r.Close())
	// Compare the entire untouched Bot tree, before reopening.
	for _, sub := range []string{"agents/default", "memory/agents/default"} {
		want := l.digest(filepath.Join(backup, sub))
		for _, root := range []string{work, restored} {
			if !maps.Equal(want, l.digest(filepath.Join(root, sub))) {
				l.t.Fatal("Anna tree changed", sub)
			}
		}
		l.t.Log("verified Anna trees", sub, len(want))
	}
	if !maps.Equal(l.digest(backup), l.digest(l.source)) {
		l.t.Fatal("source changed")
	}
	return work, restored
}
