package db_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/engine/enginetest"
)

func TestUserReadsLegacyCLIHistoryAndSelectsOARAfterUpgrade(t *testing.T) {
	t.Parallel()
	// Given a mixed control database and a turn in its original PiG conversation.
	ctx, dir, project := t.Context(), t.TempDir(), t.TempDir()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 20261216100000); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO bots (id,name,model_provider,model_id,fallback_provider,fallback_model_id,created_at)
 VALUES ('default','Default','retired','m','retired','m',1);
 INSERT INTO providers(id,name,api,command,args,models,created_at) VALUES
 ('retired','Old','acp','unused','','m',1),('current','OAR','oar','/bin/sh','demo','m',2),
 ('gateway','API','openai-completions','','','api',3);`)
	id := enginetest.LegacyCLI(t, dir, conn)
	exec(`INSERT INTO sessions(id,bot_id,channel_key,cwd,model_provider,model_id,execution_id,acp_mode,created_at) VALUES(1,'default','main',?,'retired','m',?,'plan',1)`, project, id)
	exec(`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('other','Other','faux','echo',1);
 INSERT INTO sessions(id,bot_id,channel_key,model_provider,model_id,created_at)
 VALUES(2,'other','main','retired','m',1),(3,'default','cleanup','current','m',1);
 INSERT INTO submissions(id,session_id,content,source,origin,status,answer,created_at)
 VALUES('queued',2,'do not forward','user','web','pending',NULL,1),('old',1,'previous question','user','web','done','previous reply',1),('lost',1,'unknown','user','web','unanswered',NULL,2);
 INSERT INTO acp_attempts(submission_id,answer) VALUES ('old','previous reply'),('lost',NULL);
 INSERT INTO acp_bindings(session_id,provider_id,host_key,creation_started,external_id,process_group) VALUES(1,'retired','host',1,'stale',0),(3,'current','old-host',1,'older-oar-session',43821);`)
	for name, script := range map[string]string{
		"installation": `echo '[{"runtimeId":"demo","installation":{"kind":"available"}}]'`,
		"run": `set -eu
while [ "$1" != -- ]; do [ "$1" != --resume ] || exit 1; shift; done
printf '%s' "$3" > prompt
echo '{"kind":"frame","sessionId":"fresh","body":{"events":[{"kind":"text_delta","text":"new reply"}]}}'
echo '{"outcome":{"kind":"completed"}}'`,
	} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// When Dex opens the workspace, upgrades it, and opens it again.
	cfg := app.Config{DataDir: dir, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": "/usr/bin:/bin"}}
	for n := range 2 {
		d, err := app.Start(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		call := func(method, path, body string) string {
			t.Helper()
			req := httptest.NewRequestWithContext(ctx, method, "/api/bots/default/sessions/1/"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			d.Handler().ServeHTTP(w, req)
			if w.Code/100 != 2 {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
			}
			return w.Body.String()
		}
		history := func() string { return call(http.MethodGet, "history?before=9007199254740991&limit=100", "") }
		func() {
			defer func() {
				if err := d.Close(); err != nil {
					t.Error(err)
				}
			}()
			data := history()
			for _, want := range []string{"previous question", "previous reply", "task_list", "old tool result"} {
				if !strings.Contains(data, want) {
					t.Fatalf("missing %q: %s", want, data)
				}
			}
			if n == 0 {
				assertTaskBoardRows(t, conn, `SELECT json_array(model_provider,model_id,fallback_provider,fallback_model_id) FROM bots WHERE id='default'`, `["","","",""]`)
				assertTaskBoardRows(t, conn, `SELECT json_array(model_provider,model_id) FROM sessions WHERE id IN (1,3) ORDER BY id`, `["",""]`, `["current","m"]`)
				return
			}
			// Then the user can select OAR and continue with one copy of the input.
			call(http.MethodPut, "settings", `{"provider":"current","modelId":"m"}`)
			call(http.MethodPost, "messages", `{"id":"018f10c1-8a77-7ce8-942c-4c33ee2e7610","text":"next question"}`)
			for deadline := time.Now().Add(15 * time.Second); ; {
				data = history()
				if strings.Contains(data, "new reply") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("missing continued turn: %s", data)
				}
				<-time.After(25 * time.Millisecond)
			}
			prompt, err := os.ReadFile(filepath.Join(project, "prompt"))
			if err != nil || strings.Count(string(prompt), "next question") != 1 || !strings.Contains(string(prompt), "previous reply") || !strings.Contains(data, "previous question") {
				t.Fatalf("handoff=%q history=%s err=%v", prompt, data, err)
			}
		}()
	}
	assertTaskBoardRows(t, conn, `SELECT json_array(host_key,process_group,external_id) FROM cli_bindings WHERE session_id=3`, `["old-host",43821,null]`)
	assertTaskBoardRows(t, conn, `SELECT status FROM submissions WHERE id='queued' AND reason LIKE '%provider was removed%'`, "unanswered")
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('providers') WHERE name='auto_approve' UNION ALL SELECT name FROM pragma_table_info('sessions') WHERE name='acp_mode'`)
	assertTaskBoardRows(t, conn, `SELECT id FROM providers ORDER BY id`, "current", "gateway")
	assertTaskBoardRows(t, conn, `SELECT json_array(submission_id,answer,failure) FROM cli_attempts WHERE submission_id IN ('old','lost') ORDER BY submission_id`, `["lost",null,null]`, `["old","previous reply",null]`)
	assertTaskBoardRows(t, conn, `SELECT name FROM sqlite_schema WHERE name LIKE 'acp_%'`)
	assertTaskBoardRows(t, conn, `SELECT * FROM pragma_foreign_key_check`)
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT id FROM providers ORDER BY id`, "current", "gateway")
	assertTaskBoardRows(t, conn, `SELECT answer FROM acp_attempts WHERE submission_id='old'`, "previous reply")
}
