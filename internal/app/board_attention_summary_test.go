package app_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
)

func TestUserSeesAutomationSetupAcrossBotsOnBoard(t *testing.T) {
	t.Parallel()
	// Given two bots, each with an active automation.
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: time.Hour})
	d.setModel(t, "echo")
	var bot struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other bot", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}, &bot, http.StatusCreated)
	for _, id := range []string{"default", bot.ID} {
		var created automationInfo
		d.must(t, http.MethodPost, "/api/bots/"+id+"/automations", map[string]any{
			"name": "Daily check", "prompt": "Check", "schedule": map[string]string{"kind": "daily", "time": "09:00"},
			"timeZone": "UTC", "session": "new", "enabled": true,
		}, &created, http.StatusCreated)
	}

	// When the Owner requests Board attention.
	var result api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &result)

	// Then both bots' automations are visible.
	seen := map[string]bool{}
	for _, a := range result.Automations {
		if a.Name != "Daily check" {
			t.Fatalf("automation unexpected: %+v", a)
		}
		seen[a.BotId] = true
	}
	if len(result.Automations) != 2 || !seen["default"] || !seen[bot.ID] {
		t.Fatalf("automations across bots: %+v", result.Automations)
	}

	// When one bot loses its model, its active automation needs setup.
	d.must(t, http.MethodPut, "/api/bots/"+bot.ID, map[string]string{"name": "Other bot", "provider": "", "modelId": "", "thinkingLevel": "off"}, nil)
	result.Automations = nil
	d.must(t, http.MethodGet, "/api/board/attention", nil, &result)
	for _, a := range result.Automations {
		if a.Setup != (a.BotId == bot.ID) {
			t.Fatalf("unexpected setup state: %+v", a)
		}
	}

	// A saved model can become unavailable after its provider is removed.
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), "UPDATE bots SET model_provider = 'missing', model_id = 'missing' WHERE id = ?", bot.ID); err != nil {
		t.Fatal(err)
	}
	result.Automations = nil
	d.must(t, http.MethodGet, "/api/board/attention", nil, &result)
	for _, a := range result.Automations {
		if a.Setup != (a.BotId == bot.ID) {
			t.Fatalf("unavailable model setup state: %+v", a)
		}
	}
	d.must(t, http.MethodPut, "/api/bots/"+bot.ID, map[string]string{"name": "Other bot", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}, nil)
	result.Automations = nil
	d.must(t, http.MethodGet, "/api/board/attention", nil, &result)
	for _, a := range result.Automations {
		if a.Setup {
			t.Fatalf("setup remained after fixing the model: %+v", a)
		}
	}
}

func TestUserSeesSetupBasedOnBoundSessionModel(t *testing.T) {
	t.Parallel()
	// Given an enabled Automation bound to a session with its own model.
	dir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dir, AutomationCheck: time.Hour})
	d.setModel(t, "echo")
	session := d.newSession(t)
	d.must(t, http.MethodPut, fmt.Sprintf("/api/bots/default/sessions/%d/settings", session.ID),
		map[string]string{"provider": "faux", "modelId": "shout"}, nil)
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Bound check", "prompt": "Check", "schedule": map[string]string{"kind": "daily", "time": "09:00"},
		"timeZone": "UTC", "session": "session", "targetSessionId": session.ID, "enabled": true,
	}, nil, http.StatusCreated)

	assertSetup := func(want bool) {
		t.Helper()
		var board api.BoardAttention
		d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
		if len(board.Automations) != 1 || board.Automations[0].Setup != want {
			t.Errorf("bound Automation setup: got %+v, want setup=%t", board.Automations, want)
		}
	}

	// When the Bot default is cleared, the valid session override needs no setup.
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "", "modelId": "", "thinkingLevel": "off"}, nil)
	assertSetup(false)

	// A missing provider for the Bot default also leaves the session override usable.
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), "UPDATE bots SET model_provider = 'missing', model_id = 'missing' WHERE id = 'default'"); err != nil {
		t.Fatal(err)
	}
	assertSetup(false)

	// When a session override becomes unavailable, a valid Bot default does not replace it.
	d.setModel(t, "echo")
	if _, err := conn.ExecContext(t.Context(), "UPDATE sessions SET model_provider = 'missing', model_id = 'missing' WHERE id = ?", session.ID); err != nil {
		t.Fatal(err)
	}
	assertSetup(true)

	// The Bot fallback remains available to the bound session.
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "faux", "modelId": "echo", "thinkingLevel": "off", "fallbackProvider": "faux", "fallbackModelId": "shout"}, nil)
	assertSetup(false)
}

func (d *dex) openQuestions(t *testing.T) map[int64]string {
	t.Helper()
	var attention api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &attention)
	open := map[int64]string{}
	for _, s := range attention.Sessions {
		if q := s.Question; q != nil {
			open[s.Id] = s.BotId + ":" + q.Id
		}
	}
	return open
}

func TestUserSeesOpenQuestionOnBoardUntilAnswered(t *testing.T) {
	t.Parallel()
	// Given a Main session and a session of one bot, each with an open question.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	d.send(t, main.ID, askJSON)
	sessionID := d.newSessionWithMessage(t, askJSON)
	mainQ := d.awaitQuestion(t, main.ID, "open")
	sessionQ := d.awaitQuestion(t, sessionID, "open")
	d.awaitIdle(t, main.ID)
	d.awaitIdle(t, sessionID)

	// Then Board lists both sessions with their open question.
	got := d.openQuestions(t)
	if len(got) != 2 || got[main.ID] != "default:"+mainQ.ID || got[sessionID] != "default:"+sessionQ.ID {
		t.Fatalf("open questions in Board: %+v", got)
	}

	// When the user answers the Main question, then Board no longer lists it and still lists the session.
	d.setModel(t, "echo")
	d.answer(t, main.ID, mainQ.ID, "Investigate only", http.StatusAccepted)
	eventually(t, "Main question leaves Board", func() (bool, any) {
		got := d.openQuestions(t)
		return len(got) == 1 && got[sessionID] == "default:"+sessionQ.ID, got
	})

	// When the user answers the session question, then Board lists no question.
	d.answer(t, sessionID, sessionQ.ID, "Investigate only", http.StatusAccepted)
	eventually(t, "session question leaves Board", func() (bool, any) {
		got := d.openQuestions(t)
		return len(got) == 0, got
	})
}

func TestUserSeesCurrentBoardAcrossConcurrentRefreshes(t *testing.T) {
	t.Parallel()
	// Given a long cross-Bot chat with two pending inputs and an older settlement.
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	exec := func(stmt string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('other','Other','','',1);
 INSERT INTO sessions(id,bot_id,channel_key,title,created_at,parent_id) VALUES
 (472,'default','main','Owner',1,NULL),(473,'other','chat:child','Long chat',1,472);
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1592)
 INSERT INTO submissions(id,session_id,content,status,created_at,settled_at,admitted_at,origin,source)
 SELECT 's'||i,473,'input',CASE WHEN i>1590 THEN 'pending' ELSE 'done' END,i,
 CASE WHEN i<=1590 THEN i+1 END,CASE WHEN i=1591 THEN 1591 END,'web','user' FROM n;`)
	// When several clients refresh, the child appears once under its own Bot.
	refresh := func(t *testing.T) {
		for range 6 {
			t.Run("client", func(t *testing.T) {
				t.Parallel()
				var board api.BoardAttention
				d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
				if len(board.Sessions) != 1 || len(board.Recent) != 1 || board.Recent[0].UpdatedAt != 1592 {
					t.Fatalf("board = %+v", board)
				}
				c := board.Sessions[0]
				if c.Id != 473 || c.BotId != "other" || c.ParentTitle == nil || *c.ParentTitle != "Main" || c.State != "running" || c.Since == nil || *c.Since != 1591 {
					t.Fatalf("child = %+v", c)
				}
			})
		}
	}
	t.Run("running", refresh)
	// Then a refresh after settlement must see the change immediately.
	exec(`UPDATE submissions SET status='done', settled_at=1593 WHERE session_id=473 AND status='pending'`)
	if c := d.boardSession(t, 473); c != nil {
		t.Fatalf("settled child still active: %+v", c)
	}
}

func TestUserSeesMonitorOnlySessionUntilCancellation(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	db := sessionDB(t, d)
	_, err := db.ExecContext(t.Context(), `INSERT INTO sessions(id,bot_id,channel_key,created_at) VALUES (473,'default','chat:mon',1);
 INSERT INTO submissions(id,session_id,content,status,created_at,settled_at,source) VALUES ('s',473,'hello','done',1,2,'user');
 UPDATE sessions SET seen_at=3 WHERE id=473;
 INSERT INTO monitors(id, operation_key, bot_id, session_id, root_request_id, source_submission_id,chain_depth, due_at, time_zone, prompt, state, created_at, updated_at,max_runs,kind)
 VALUES('m','op','default',473,'s','s',1,2900000000000,'UTC','check','scheduled',1,1,1,'timer')`)
	if err != nil {
		t.Fatal(err)
	}
	s := d.boardSession(t, 473)
	if s == nil || s.ActiveMonitors == nil || *s.ActiveMonitors != 1 || s.State != "running" || s.Busy {
		t.Fatalf("monitor-only = %+v", s)
	}
	if _, err = db.ExecContext(t.Context(), "UPDATE monitors SET state='cancelled' WHERE id='m'"); err != nil {
		t.Fatal(err)
	}
	if s = d.boardSession(t, 473); s != nil {
		t.Fatalf("stale monitor = %+v", s)
	}
}

func TestOwnerRequestsOnlyMainPreviews(t *testing.T) {
	t.Parallel()
	d := startDexWith(t, app.Config{DataDir: t.TempDir()})
	d.setModel(t, "echo")
	main := d.mainSession(t)
	d.send(t, main, "hello")
	d.watch(t, main).until(t, "main reply", answered("echo: hello"))
	d.awaitIdle(t, main)
	d.newSessionWithMessage(t, "other")
	var result api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention", nil, &result)
	if result.MainPreviews != nil {
		t.Fatal("ordinary Board request included chat text")
	}
	if p := mainPreview(t, d); p.BotId != "default" || p.Text != "echo: hello" || p.At <= 0 || !p.Unread {
		t.Fatalf("unexpected preview %+v", p)
	}

	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/seen", main), nil, nil, http.StatusNoContent)
	if p := mainPreview(t, d); p.Unread {
		t.Fatalf("read reply = %+v", p)
	}
	d.send(t, main, "again")
	d.watch(t, main).until(t, "new reply", answered("echo: again"))
	d.awaitIdle(t, main)
	if p := mainPreview(t, d); !p.Unread || p.Text != "echo: again" {
		t.Fatalf("new reply = %+v", p)
	}
}

func mainPreview(t *testing.T, d *dex) api.MainPreview {
	t.Helper()
	var result api.BoardAttention
	d.must(t, http.MethodGet, "/api/board/attention?mainPreviews=true", nil, &result)
	if result.MainPreviews == nil || len(*result.MainPreviews) != 1 {
		t.Fatalf("expected one Main preview: %+v", result.MainPreviews)
	}
	return (*result.MainPreviews)[0]
}

func TestMainPreviewDropsWithdrawnSearchText(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "bash")
	main := d.mainSession(t)
	first := newGatedRun(t, "preview")
	defer first.open()
	d.send(t, main, first.command)
	first.waitStarted(t)
	before := mainPreview(t, d)
	const text = "withdraw-search-marker"
	id := d.send(t, main, text)
	d.watch(t, main).until(t, "second message queued", queuedItem(id))
	if p := mainPreview(t, d); p.Text != text {
		t.Fatalf("queued input = %+v", p)
	}
	var back withdrawn
	d.must(t, http.MethodPost, withdrawPath(main, id), nil, &back)
	if p := mainPreview(t, d); p != before {
		t.Fatalf("after withdrawal = %+v, want %+v", p, before)
	}
	first.open()
	d.awaitIdle(t, main)
}
