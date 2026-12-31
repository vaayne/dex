//go:build rehearsal

package app_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine/enginetest"
	"github.com/vaayne/dex/internal/task"
)

func TestUserProjectMainTransfer(t *testing.T) {
	t.Parallel()
	lab := enginetest.New321(t)
	dir := lab.Source()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := taskResultDB(t, dir)
	s := &bots{t: t, d: d, dir: dir, conn: conn}
	makeBot := func(name string) apiBot {
		var b apiBot
		d.must(t, "POST", "/api/bots", map[string]string{"name": name, "provider": "faux", "modelId": "echo", "thinkingLevel": "off", "instructions": "scope-" + name}, &b, 201)
		return b
	}
	var anna apiBot
	d.must(t, "GET", "/api/bots/default", nil, &anna)
	anna.Name = "Anna"
	anna.Instructions = "scope-Anna"
	d.must(t, "PUT", "/api/bots/default", anna, nil)
	d.must(t, "GET", "/api/bots/default", nil, &anna)
	if anna.ID != "default" || anna.Name != "Anna" {
		t.Fatal("default identity")
	}
	coder := makeBot("Coder")
	s.b = coder
	dexBot := makeBot("Dex")
	if dexBot.ID == anna.ID || dexBot.ID == "" {
		t.Fatal("Dex identity")
	}
	model := func(c botSession, m string) {
		d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/settings", c.bot, c.id), map[string]string{"provider": "faux", "modelId": m, "thinkingLevel": "off"}, nil)
	}
	type pair struct {
		old, new botSession
		wd       string
		p        bot.Project
		history  []item
	}
	var all []pair
	var upload string
	url := func(c botSession, before int64, limit int) string {
		return fmt.Sprintf("/api/bots/%s/sessions/%d/history?before=%d&limit=%d", c.bot, c.id, before, limit)
	}
	const newest = 9007199254740991
	pages := func(c botSession, limit int) []item {
		var out []item
		n := 0
		for before := int64(newest); before > 0; {
			var page struct {
				Items []item `json:"items"`
				Next  int64  `json:"nextBefore"`
			}
			d.must(t, "GET", url(c, before, limit), nil, &page)
			if page.Next < 0 || page.Next >= before {
				t.Fatal("cursor", before, page.Next)
			}
			out = append(page.Items, out...)
			before = page.Next
			n++
		}
		if limit == 2 {
			t.Log("history session", c.id, "pages", n, "items", len(out))
			if len(out) > 2 && n == 1 {
				t.Fatal("no pagination")
			}
		}
		return out
	}
	history := func(c botSession) []item {
		small := pages(c, 2)
		if !reflect.DeepEqual(small, pages(c, 5)) {
			t.Fatal("page order", c.id)
		}
		return small
	}
	ac := botSession{s, anna.ID, d.mainSession(t)}
	annaWD := t.TempDir()
	d.must(t, "PUT", workdirURL(ac.id), map[string]string{"cwd": annaWD}, nil)
	const memory = "memory/agents/default/MEMORY.md"
	const workspaceFile = "agents/default/workspace/anna.txt"
	writeFile(t, filepath.Join(dir, memory), "private-Anna")
	writeFile(t, filepath.Join(dir, workspaceFile), "Anna workspace")
	writeFile(t, filepath.Join(annaWD, "work.txt"), "Anna workdir")
	model(ac, "context")
	if got := taskTurnForBot(t, d, ac.bot, ac.id, "first-Anna"); got != `context: ["first-Anna"]` {
		t.Fatal(got)
	}
	waitQuiet(t, conn)
	annaHistory := history(ac)
	annaExec := count(t, conn, "select execution_id from sessions where id=?", ac.id)
	if annaExec <= 0 || len(annaHistory) != 2 {
		t.Fatal("Anna seed")
	}
	checkAnna := func(stage string, resume bool) {
		var current apiBot
		d.must(t, "GET", "/api/bots/default", nil, &current)
		if current != anna || d.mainSession(t) != ac.id || count(t, conn, "select count(*) from sessions where bot_id='default' and channel_key='main' and id=? and execution_id=? and cwd=? and project_id is null", ac.id, annaExec, annaWD) != 1 {
			t.Fatal(stage, "Anna identity or workdir")
		}
		assertWorkdir(t, d, ac.id, annaWD)
		if !reflect.DeepEqual(history(ac), annaHistory) {
			t.Fatal(stage, "Anna history")
		}
		for path, want := range map[string]string{filepath.Join(s.dir, memory): "private-Anna", filepath.Join(s.dir, workspaceFile): "Anna workspace", filepath.Join(annaWD, "work.txt"): "Anna workdir"} {
			if b, e := os.ReadFile(path); e != nil || string(b) != want {
				t.Fatal(stage, path, e)
			}
		}
		if resume {
			if got := taskTurnForBot(t, d, ac.bot, ac.id, "resume-Anna"); got != `context: ["first-Anna","resume-Anna"]` {
				t.Fatal(stage, got)
			}
			model(ac, "section")
			if v := taskTurnForBot(t, d, ac.bot, ac.id, "agent-memory"); !strings.Contains(v, "private-Anna") || strings.Contains(v, "private-Dex") {
				t.Fatal(stage, "Anna memory")
			}
			model(ac, "bash")
			if v := taskTurnForBot(t, d, ac.bot, ac.id, "cat work.txt"); v != "bash: Anna workdir" {
				t.Fatal(stage, v)
			}
			waitQuiet(t, conn)
			if count(t, conn, "select execution_id from sessions where id=?", ac.id) != annaExec {
				t.Fatal(stage, "Anna execution changed")
			}
			continued := history(ac)
			if len(continued) <= len(annaHistory) || !reflect.DeepEqual(continued[:len(annaHistory)], annaHistory) {
				t.Fatal(stage, "Anna lost original history on continuation")
			}
		}
		t.Log(stage, "Anna", current.ID, "Main", ac.id, "execution", annaExec, "history, memory, directories and files intact; resumed", resume)
	}
	var literal string
	for _, b := range []apiBot{dexBot, makeBot("Cherry"), makeBot("Recally")} {
		var m sessionListItem
		d.must(t, "GET", "/api/bots/"+b.ID+"/sessions/main", nil, &m)
		c := botSession{s, b.ID, m.ID}
		wd := t.TempDir()
		d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/workdir", b.ID, m.ID), map[string]string{"cwd": wd}, nil)
		mem := filepath.Join(dir, "memory", "agents", b.ID)
		if err := os.MkdirAll(mem, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mem, "MEMORY.md"), []byte("private-"+b.Name), 0600); err != nil {
			t.Fatal(err)
		}
		var p bot.Project
		d.must(t, "POST", "/api/projects", map[string]string{"name": b.Name}, &p, 201)
		all = append(all, pair{c, botSession{s, "coordinator", p.MainSessionID}, wd, p, nil})
		if b.Name == "Recally" {
			continue
		}
		if b.Name == "Dex" {
			status, raw := d.uploadForBot(t, b.ID, "file", "notes.txt", []byte("note321"))
			var pic attachment
			if status != 201 || json.Unmarshal([]byte(raw), &pic) != nil || pic.ID == "" {
				t.Fatal("Dex upload", status)
			}
			if code, _, _ := d.getUploadForBot(t, anna.ID, pic.ID); code != 404 {
				t.Fatal("Dex upload visible to Anna", code)
			}
			upload = pic.ID
			literal = "first-Dex literal " + filepath.Join(dir, "agents", b.ID, "workspace/uploads", upload, "notes.txt")
			id := uuid.NewV7().String()
			d.must(t, "POST", fmt.Sprintf("/api/bots/%s/sessions/%d/messages", b.ID, m.ID), map[string]any{"id": id, "text": literal, "attachments": []string{pic.ID}}, nil, 202)
			waitSettled(t, conn, id)
			model(c, "spawn")
			c.newChild(map[string]any{"bot": "Coder", "title": "child321", "message": "child321"})
			waitResults(t, conn, c.id, 1)
			model(c, "tool")
			t.Log(waitSettled(t, conn, c.send("task_new "+taskJSON(t, map[string]string{"title": "job321", "assigneeBotId": coder.ID, "status": "in_progress"}))))
		} else {
			waitSettled(t, conn, c.send("first-Cherry"))
			model(c, "tool")
			waitSettled(t, conn, c.send("task_list {}"))
		}
		waitQuiet(t, conn)
	}
	var cm sessionListItem
	d.must(t, "GET", "/api/bots/"+coder.ID+"/sessions/main", nil, &cm)
	model(botSession{s, coder.ID, cm.ID}, "tool")
	t.Log(taskTurnForBot(t, d, coder.ID, cm.ID, `task_update {"id":"T-1","status":"done","result":"finished"}`))
	s.echoSession("coordinator", "seed")
	fullTool := func(c botSession, v item) item {
		var f item
		d.must(t, "GET", fmt.Sprintf("/api/bots/%s/sessions/%d/items/%s?entry=%d", c.bot, c.id, v.ID, v.EntryID), nil, &f)
		return f
	}
	tools := map[int64]map[int64]item{}
	for i := range all {
		all[i].history = history(all[i].old)
		a := all[i]
		tools[a.old.id] = map[int64]item{}
		for _, v := range a.history {
			if v.Kind == "tool" {
				tools[a.old.id][v.EntryID] = fullTool(a.old, v)
			}
		}
	}
	before := count(t, conn, "select count(*) from submissions")
	waitQuiet(t, conn)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	d.stop()
	work, restore := lab.Rehearse()
	for i := range all {
		all[i].new.id = all[i].old.id
	}
	start := func(path string) {
		d = startDex(t, path, "")
		conn = taskResultDB(t, path)
		s.d = d
		s.conn = conn
		s.dir = path
	}
	stop := func() {
		waitQuiet(t, conn)
		if e := conn.Close(); e != nil {
			t.Fatal(e)
		}
		d.stop()
	}
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "offline")); err != nil {
		t.Fatal(err)
	}
	checkPath := func(ctx, root string, c botSession) {
		bot := c.bot
		var users []string
		if e := json.Unmarshal([]byte(strings.TrimPrefix(ctx, "context: ")), &users); e != nil || len(users) == 0 {
			t.Fatal(e, ctx)
		}
		path, ok := strings.CutPrefix(users[0], literal+"\n\nAttached files:\n- ")
		expected := filepath.Join(root, "agents", bot, "workspace/uploads", upload, "notes.txt")
		if !ok || path != expected {
			t.Fatal("model attachment", users[0], "expected", expected)
		}
		model(c, "bash")
		cmd := "cat -- '" + strings.ReplaceAll(path, "'", "'\\''") + "'"
		if reply := taskTurnForBot(t, d, c.bot, c.id, cmd); reply != "bash: note321" {
			t.Fatal("model tool read", reply)
		}
		t.Log(bot, "model path tool read note321, original user literal unchanged")
	}
	start(restore)
	if count(t, conn, "select count(*) from bots") != 6 {
		t.Fatal("incomplete Bot restore")
	}
	for _, a := range all {
		if count(t, conn, "select count(*) from bots where id=? and name=?", a.old.bot, a.p.Name) != 1 {
			t.Fatal("restored Bot identity", a.p.Name)
		}
		if !reflect.DeepEqual(history(a.old), a.history) {
			t.Fatal("restore", a.p.Name)
		}
	}
	if count(t, conn, "select count(*) from submissions") != before {
		t.Fatal("restore replay")
	}
	checkAnna("restore", true)
	model(all[0].old, "context")
	checkPath(taskTurnForBot(t, d, dexBot.ID, all[0].old.id, "restore path"), restore, all[0].old)
	for _, a := range all {
		model(a.old, "section")
		v := taskTurnForBot(t, d, a.old.bot, a.old.id, "agent-memory")
		if !strings.Contains(v, "private-"+a.p.Name) {
			t.Fatal("old memory", a.p.Name, v)
		}
	}
	t.Log("restored original histories, receipts and Bot memory", before)
	stop()
	start(work)
	for _, a := range all {
		q := sqlc.New(conn)
		row, e := q.GetSession(t.Context(), a.new.id)
		if e != nil {
			t.Fatal(e)
		}
		actor, e := task.BotForInput(t.Context(), q, row, sqlc.Submission{ID: "input"})
		if e != nil {
			t.Fatal(e)
		}
		role, e := task.CanAct(t.Context(), q, actor, db.SourceUser, sqlc.Task{AssigneeBotID: "coordinator"})
		if e != nil || role != task.RoleNone {
			t.Fatal("Manager", role, e)
		}
		status, _ := d.call(t, "GET", url(a.old, newest, 2), nil)
		got := history(a.new)
		t.Log(a.p.Name, "old", status, "new", len(got))
		if status != 404 || len(got) != len(a.history) {
			t.Fatal("link or length", status, len(got), len(a.history))
		}
		plainUsers := 0
		for i, v := range got {
			w := a.history[i]
			if w.Kind == "user" {
				if w.ID == "" || v.ID != w.ID {
					t.Fatal("user request identity changed", a.p.Name, i, w.ID, v.ID)
				}
				if len(w.Attachments) == 0 {
					plainUsers++
				}
			}
			if v.Kind == "tool" {
				full := fullTool(a.new, v)
				prev := tools[a.old.id][w.EntryID]
				if full.Output != prev.Output || full.Status != prev.Status || v.EntryID != w.EntryID {
					t.Fatal("tool", v.Name)
				}
				t.Log(v.Name, w.EntryID, "->", v.EntryID)
			}
			if v.Kind != w.Kind || v.Text != w.Text || v.Name != w.Name || v.Output != w.Output || !reflect.DeepEqual(v.Args, w.Args) || !reflect.DeepEqual(v.Attachments, w.Attachments) {
				t.Fatalf("history %d %s %s %q %q", i, v.Kind, w.Kind, v.Text, w.Text)
			}
		}
		if a.p.Name != "Recally" && plainUsers == 0 {
			t.Fatal("missing plain user history", a.p.Name)
		}
		t.Log(a.p.Name, "unchanged plain user IDs", plainUsers)
	}
	if count(t, conn, `select count(*) from sessions c join submissions a on c.id=a.session_id where c.parent_id=? and c.bot_id=? and c.project_id=? and a.answer='echo: child321'`, all[0].new.id, coder.ID, all[0].p.ID) != 1 || count(t, conn, `select count(*) from tasks t join task_sessions h on h.task_id=t.id join sessions c on c.id=h.session_id where c.bot_id=? and c.project_id=t.project_id and t.project_id=? and t.status='done' and c.id<>?`, coder.ID, all[0].p.ID, all[0].new.id) != 1 {
		t.Fatal("Coder linkage")
	}
	d.must(t, "GET", "/api/tasks/T-1", nil, nil)
	if n := count(t, conn, "select count(*) from submissions"); n != before {
		t.Fatal("replay", before, n)
	}
	if len(all[0].history) == 0 || len(all[0].history[0].Attachments) != 1 || all[0].history[0].Attachments[0].ID != upload {
		t.Fatal("attachment link")
	}
	if code, _, data := d.getUploadForBot(t, "coordinator", upload); code != 200 || string(data) != "note321" {
		t.Fatal("upload", code)
	}
	inventory := func() {
		if count(t, conn, "select count(*) from bots") != 3 || count(t, conn, "select count(*) from bots where id in ('default','coordinator',?)", coder.ID) != 3 || count(t, conn, "select count(*) from bots where name in ('Dex','Cherry','Recally')") != 0 || count(t, conn, "select count(*) from projects") != 3 {
			t.Fatal("inventory")
		}
	}
	inventory()
	checkAnna("migrated", false)
	turn := func(c botSession, m, text string) string { model(c, m); return taskTurnForBot(t, d, c.bot, c.id, text) }
	for _, a := range all {
		name := a.p.Name
		ctx := turn(a.new, "context", "resume-"+name)
		if name == "Dex" {
			checkPath(ctx, work, a.new)
		}
		for _, other := range all {
			if name != other.p.Name && strings.Contains(ctx, "first-"+other.p.Name) {
				t.Fatal("context leak", name)
			}
		}
		if !strings.Contains(ctx, "resume-"+name) || (name != "Recally" && !strings.Contains(ctx, "first-"+name)) {
			t.Fatal(ctx)
		}
		for _, q := range []string{"instructions", "agent-memory"} {
			v := turn(a.new, "section", q)
			prefix := map[string]string{"instructions": "scope-", "agent-memory": "private-"}[q]
			for _, b := range all {
				if strings.Contains(v, prefix+"Anna") || strings.Contains(v, prefix+b.p.Name) != (name == b.p.Name) {
					t.Fatal(q, name, v)
				}
			}
		}
		if got := turn(a.new, "bash", "pwd"); got != "bash: "+a.wd {
			t.Fatal("workdir", got)
		}
		t.Log(name, "context, memory, instructions and pwd OK")
	}
	waitQuiet(t, conn)
	n := count(t, conn, "select count(*) from submissions")
	snapshot := history(all[0].new)
	stop()
	start(work)
	inventory()
	t.Log("reopened 3 Projects and no namesakes, receipts", n)
	if !reflect.DeepEqual(snapshot, history(all[0].new)) || count(t, conn, "select count(*) from submissions") != n || count(t, conn, "select count(*) from tasks") != 1 {
		t.Fatal("replay")
	}
	checkAnna("migration restart", true)
	stop()
}
