package db_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/engine/enginetest"
	"github.com/vaayne/dex/internal/testutil/fakecodex"
)

var dbFakeCodexBin string

func TestMain(m *testing.M) {
	if os.Getenv("DEX_FAKE_CODEX") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Exit(fakecodex.Run(os.Args[i+1:]))
			}
		}
		os.Exit(fakecodex.Run(nil))
	}
	dir, err := os.MkdirTemp("", "dex-db-fake-codex-")
	if err != nil {
		panic(err)
	}
	if _, err := fakecodex.WriteWrapper(dir, ""); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	dbFakeCodexBin = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestUserReadsLegacyCLIHistoryAndSelectsOARAfterUpgrade(t *testing.T) {
	t.Parallel()
	// Given a mixed provider setup, one completed turn and two unsettled CLI turns.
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
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected model request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer gateway.Close()
	exec(`INSERT INTO bots (id,name,model_provider,model_id,fallback_provider,fallback_model_id,created_at)
 VALUES ('default','Default','retired','m','gateway','api',1),
 ('valid','Valid','current','m','gateway','api',1),
 ('fallback','Fallback','gateway','api','retired','m',1);
 INSERT INTO providers(id,name,api,command,args,models,created_at) VALUES
 ('retired','Old','acp','unused','','m',1),('current','OAR','oar','oar','codex','m',2),
 ('gateway','API','openai-completions','','','api',3);`)
	exec(`UPDATE providers SET base_url=?,api_key='test-key' WHERE id='gateway'`, gateway.URL+"/v1")
	id, lost := enginetest.LegacyCLI(t, dir, project, conn)
	exec(`INSERT INTO sessions(id,bot_id,channel_key,cwd,model_provider,model_id,execution_id,acp_mode,created_at) VALUES(1,'default','main',?,'retired','m',?,'plan',1)`, project, id)
	exec(`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES('other','Other','faux','echo',1);
 INSERT INTO sessions(id,bot_id,channel_key,model_provider,model_id,created_at)
 VALUES(2,'other','main','retired','m',1),(3,'default','cleanup','current','m',1);`)
	exec(`INSERT INTO sessions(id,bot_id,channel_key,cwd,model_provider,model_id,execution_id,created_at) VALUES(4,'default','unknown',?,'current','m',?,1)`, project, lost)
	exec(`INSERT INTO submissions(id,session_id,content,source,origin,status,answer,created_at)
 VALUES('queued',2,'do not forward','user','web','pending',NULL,1),('old',1,'previous question','user','web','done','previous reply',1);
 INSERT INTO submissions(id,session_id,content,source,origin,status,admitted_at,created_at)
 VALUES ('saved',1,'saved question','user','web','pending',2,2),('lost',4,'lost question','user','web','pending',2,2);
 INSERT INTO acp_attempts(submission_id,answer) VALUES ('old','previous reply'),('saved','confirmed answer'),('lost',NULL);
 INSERT INTO acp_bindings(session_id,provider_id,host_key,creation_started,external_id,process_group) VALUES(1,'retired','host',1,'stale',0),(3,'current','old-host',1,'older-oar-session',43821);`)
	// When Dex opens the workspace, upgrades it, and opens it again.
	cfg := app.Config{DataDir: dir, Home: t.TempDir(), FakeModel: true, ToolEnv: map[string]string{"PATH": dbFakeCodexBin + ":/usr/bin:/bin"}}
	for n := range 2 {
		d, err := app.Start(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		call := func(session, method, path, body string) string {
			t.Helper()
			req := httptest.NewRequestWithContext(ctx, method, "/api/bots/default/sessions/"+session+"/"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			d.Handler().ServeHTTP(w, req)
			if w.Code/100 != 2 {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
			}
			return w.Body.String()
		}
		history := func(session string) string {
			return call(session, http.MethodGet, "history?before=9007199254740991&limit=100", "")
		}
		func() {
			defer func() {
				if err := d.Close(); err != nil {
					t.Error(err)
				}
			}()
			// Both inputs were placed before shutdown. Recovery must use their
			// original receipts even if the current selection points elsewhere.
			for deadline := time.Now().Add(15 * time.Second); ; {
				var pending int
				if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM submissions WHERE id IN ('saved','lost') AND status='pending'").Scan(&pending); err != nil {
					t.Fatal(err)
				}
				if pending == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d CLI inputs still pending", pending)
				}
				<-time.After(25 * time.Millisecond)
			}
			assertTaskBoardRows(t, conn, "SELECT json_array(status,answer,reason) FROM submissions WHERE id IN ('saved','lost') ORDER BY id", `["unanswered",null,"`+engine.CLIUnknownOutcome+`"]`, `["done","confirmed answer",null]`)
			if _, err := os.Stat(filepath.Join(project, "calls")); !os.IsNotExist(err) {
				t.Fatalf("CLI launched during recovery: %v", err)
			}
			if data := history("4"); !strings.Contains(data, "lost question") || !strings.Contains(data, engine.CLIUnknownOutcome) {
				t.Fatalf("missing unknown outcome: %s", data)
			}
			data := history("1")
			for _, want := range []string{"previous question", "previous reply", "task_list", "old tool result", "saved question", "confirmed answer"} {
				if !strings.Contains(data, want) {
					t.Fatalf("missing %q: %s", want, data)
				}
			}
			if n == 0 {
				assertTaskBoardRows(t, conn, `SELECT json_array(model_provider,model_id,fallback_provider,fallback_model_id) FROM bots WHERE id IN ('default','fallback','valid') ORDER BY id`,
					`["","","",""]`, `["gateway","api","",""]`, `["current","m","gateway","api"]`)
				assertTaskBoardRows(t, conn, `SELECT json_array(model_provider,model_id) FROM sessions WHERE id IN (1,3) ORDER BY id`, `["",""]`, `["current","m"]`)
				return
			}
			// Then the user can select OAR and continue with one copy of the input.
			call("1", http.MethodPut, "settings", `{"provider":"current","modelId":"m"}`)
			call("1", http.MethodPost, "messages", `{"id":"018f10c1-8a77-7ce8-942c-4c33ee2e7610","text":"next question"}`)
			for deadline := time.Now().Add(15 * time.Second); ; {
				data = history("1")
				if strings.Contains(data, "new: ") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("missing continued turn: %s", data)
				}
				<-time.After(25 * time.Millisecond)
			}
			prompt, err := os.ReadFile(filepath.Join(project, "cli-prompts"))
			if err != nil || strings.Count(string(prompt), "next question") != 1 || !strings.Contains(string(prompt), "previous reply") || strings.Count(string(prompt), "confirmed answer") != 1 || !strings.Contains(data, "previous question") {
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
	assertTaskBoardRows(t, conn, `SELECT name FROM pragma_table_info('cli_bindings') WHERE name='creation_started'`)
	var externalID string
	if err := conn.QueryRowContext(ctx, "SELECT external_id FROM cli_bindings WHERE session_id=1").Scan(&externalID); err != nil || externalID == "" {
		t.Fatalf("external id=%q err=%v", externalID, err)
	}
	if _, err := p.DownTo(ctx, 20261216110000); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT json_array(session_id,creation_started,external_id) FROM cli_bindings ORDER BY session_id`, `[1,1,`+strconv.Quote(externalID)+`]`, `[3,0,null]`)
	exec("UPDATE cli_bindings SET creation_started=1 WHERE session_id=3")
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT json_array(session_id,external_id,process_group) FROM cli_bindings ORDER BY session_id`, `[1,`+strconv.Quote(externalID)+`,0]`, `[3,null,43821]`)
	assertTaskBoardRows(t, conn, `SELECT * FROM pragma_foreign_key_check`)
	if _, err := p.DownTo(ctx, 20261216100000); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, `SELECT id FROM providers ORDER BY id`, "current", "gateway")
	assertTaskBoardRows(t, conn, `SELECT answer FROM acp_attempts WHERE submission_id='old'`, "previous reply")
}
