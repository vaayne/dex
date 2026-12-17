package app_test

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner/outbound"
)

const cliSettingsPath = "/api/settings/providers/" + cliProviderID

func machineCLIInput(t *testing.T, m *machine) map[string]string {
	t.Helper()
	program := filepath.Join(m.state, "fixture-cli")
	if err := os.WriteFile(program, []byte(oarFixtureScript), 0o700); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"api": "oar", "command": program, "args": "demo", "runnerId": m.envID}
}

func saveMachineCLI(t *testing.T, d *dex, m *machine, input map[string]string) {
	t.Helper()
	var saved api.Provider
	d.must(t, http.MethodPut, cliSettingsPath, input, &saved)
	if saved.Error != nil || saved.RunnerId == nil || *saved.RunnerId != m.envID || !slices.Contains(d.models(t), cliProviderID+"/model-a") {
		t.Fatalf("Machine provider: %+v, error: %v", saved, saved.Error)
	}
}

func machineCLI(t *testing.T) *dex {
	t.Helper()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	saveMachineCLI(t, d, m, machineCLIInput(t, m))
	return d
}

func newMachineCLISession(t *testing.T, d *dex, runnerID, project string) int64 {
	t.Helper()
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	if runnerID != "" {
		d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": runnerID}, nil)
	}
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	if project != "" {
		d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	}
	return id
}

func waitCLIFailure(t *testing.T, d *dex, id, reason string) {
	t.Helper()
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "CLI failure: "+reason, func() (bool, any) {
		receipt, err := q.GetSubmission(t.Context(), id)
		return err == nil && receipt.Status == "unanswered" && receipt.Reason.String == reason, receipt
	})
}

func TestUserNeedsACLIBridgeForAnotherRunner(t *testing.T) {
	t.Parallel()
	// Given a Machine that supports CLI but has no Dex bridge.
	d := machineCLI(t)
	id := newMachineCLISession(t, d, "local", "")
	// When the user sends a message, the turn fails before the CLI receives a prompt.
	waitCLIFailure(t, d, d.send(t, id, "hello"), "This model needs the Dex MCP bridge to work on Runner local.")
	if _, err := os.Stat(filepath.Join(readCLIBinding(t, d, id).Cwd, "cli-prompts")); !os.IsNotExist(err) {
		t.Fatalf("unexpected CLI prompt file: %v", err)
	}
}

func bridgedCLIMachine(t *testing.T, d *dex) *machine {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	m := enrollMachine(t, d)
	startCLIDexAgent(t, m, d.srv.URL)
	m.waitOnline(d, true)
	return m
}

func TestUserReceivesTelegramRepliesFromAnotherCLIRunner(t *testing.T) {
	t.Parallel()
	// Given a Telegram Session on Local and a CLI on a Machine.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	m := bridgedCLIMachine(t, d)
	saveMachineCLI(t, d, m, machineCLIInput(t, m))
	d.must(t, http.MethodPut, sessionPath(d.mainSession(t), "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	// When the user sends two messages, the same CLI session answers both.
	f.message(1, 42, 7, "first")
	if got := f.next(t).Text; !strings.HasPrefix(got, "new: first") {
		t.Fatalf("first reply: %q", got)
	}
	f.message(2, 42, 7, "second")
	if got := f.next(t).Text; !strings.HasPrefix(got, "loaded: second") {
		t.Fatalf("second reply: %q", got)
	}
}

func TestUserClearsASessionWhoseCLIModelIsOnAnotherRunner(t *testing.T) {
	t.Parallel()
	// Given a Session with an answered message that now selects a CLI model on a Machine.
	d := machineCLI(t)
	d.setModel(t, "echo")
	id := d.newSession(t).ID
	d.send(t, id, "old context")
	w := d.watch(t, id)
	w.until(t, "old answer", answered("echo: old context"))
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)

	// When the user clears the Session.
	d.clearMain(t, id, uuid.NewV7().String())

	// Then the reset runs and the context divider appears.
	w.until(t, "context divider", func(tr *transcript) bool {
		return slices.ContainsFunc(tr.items, func(it item) bool { return it.Kind == "boundary" })
	})
}

func TestUserCreatesAndMessagesAChildSessionOnAnotherCLIRunner(t *testing.T) {
	t.Parallel()
	// Given an API Session on Local and a CLI provider on a Machine.
	d := startDex(t, t.TempDir(), "")
	m := bridgedCLIMachine(t, d)
	saveMachineCLI(t, d, m, machineCLIInput(t, m))
	d.setModel(t, "echo")
	parent := newParent(t, d)
	// When the parent creates a CLI child and sends a follow-up.
	var child, ref childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{"title": "Remote child", "message": "hi", "provider": cliProviderID, "modelId": "default"}), &child)
	id := child.conversation(t)
	w := d.watch(t, id)
	w.until(t, "first child answer", answeredWith("new: "))
	toolJSON(t, callSessionTool(t, d, parent, "session_send", map[string]any{"id": child.ID, "message": "again"}), &ref)
	// Then the same child resumes its CLI session.
	if ref.ID != child.ID {
		t.Fatalf("session_send returned %+v for %+v", ref, child)
	}
	w.until(t, "second child answer", answeredWith("loaded: "))
}

func TestUserNeedsAnOnlineWorkdirForLocalCLI(t *testing.T) {
	t.Parallel()
	// Given a local CLI that works in the Bot workspace on a Machine.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	registerCLIProvider(t, d)
	m := enrollMachine(t, d)
	m.connect(d)
	id := newMachineCLISession(t, d, m.envID, "")
	d.send(t, id, "first")
	d.watch(t, id).until(t, "reply from local CLI", answered("new: first"))
	d.waitSettled(t, id)
	cwd := readCLIBinding(t, d, id).Cwd
	if filepath.Dir(cwd) != filepath.Join(dir, "agents", "default", "cli-sessions", fmt.Sprint(id)) {
		t.Fatalf("local CLI directory: %q", cwd)
	}
	// A tool called from the local CLI must reach the selected workdir Runner.
	release := holdCLIMCP(t, cwd)
	turn := d.send(t, id, "use the tool")
	grant := awaitCLIMCP(t, cwd)
	client := connectCLIMCP(t, grant)
	requireCLIDirectText(t, client, "runner_write", map[string]any{"runnerId": m.envID, "path": "routed.txt", "content": "remote"})
	if data, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "routed.txt")); err != nil || string(data) != "remote" {
		t.Fatalf("workdir Runner got %q, %v", data, err)
	}
	finishCLIMCP(t, release, d, turn)
	grant.requireUnauthorized(t, grant.URL, http.MethodPost)
	d.waitSettled(t, id)
	// When the Machine disconnects, the next turn fails before the prompt.
	m.disconnect()
	m.waitOnline(d, false)
	waitCLIFailure(t, d, d.send(t, id, "offline"), "Runner is offline")
}

func TestUserResumesInterruptedCLIOnReconnect(t *testing.T) {
	for _, scenario := range []string{"resume", "stop", "refused", "drop again", "exit", "restart", "queue", "anchor", "ordinary failure", "running stop", "root ended", "replaced", "revoked", "confirmed receipt"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			// Given a remote CLI that saves a session and blocks mid-record.
			dir, home := t.TempDir(), t.TempDir()
			d := startDexHome(t, app.Config{DataDir: dir}, home)
			m := enrollMachine(t, d)
			m.connect(d)
			input := machineCLIInput(t, m)
			holdCLIMCP(t, m.state)
			calls := filepath.Join(m.state, "calls")
			script := strings.Replace(oarFixtureScript, "text=$3", fmt.Sprintf(`text=$3
state='%s'
scenario='%s'
echo "$phase $session" >> "$state/calls"
printf '%%s\n' "$text" >> "$state/prompts"
if [ "$scenario" = 'ordinary failure' ]; then exit 1; fi
if [ "$scenario" = refused ] && [ "$phase" = loaded ]; then echo 'demo session did not open: missing' >&2; exit 1; fi`, m.state, scenario), 1)
			script = strings.Replace(script, "if [ -f cli-capture-mcp ]; then", `
if [ -f "$state/first" ]; then
 rm "$state/first"
elif [ "$phase" = loaded ] && [ "$text" != "unique original prompt" ]; then
 printf '{"kind":"frame","sessionId":"%s","body":{"events":[{"kind":"usage","usage":{"context":{"tokens":9,"contextWindow":100}}}]}}\n' "$session"
 if [ ! -f "$state/resumed" ]; then printf '%s' "$text" > "$state/resumed"; fi
 case "$scenario" in
 exit) exit 1;;
 'drop again'|'running stop') if [ $(wc -l < "$state/calls") -lt 3 ]; then read -r release < "$state/cli-release"; fi;;
 esac
else
 printf '{"kind":"frame","sessionId":"%s","body":{"events":[{"kind":"text_delta","text":"before-drop|"},{"kind":"usage","usage":{"context":{"tokens":3,"contextWindow":100}}}]}}\n' "$session"
 if [ "$scenario" = 'root ended' ]; then
  printf '{"kind":"frame","sessionId":"%s","body":{"events":[{"kind":"turn_ended","outcome":{"kind":"completed"}},{"kind":"usage","usage":{"context":{"tokens":4,"contextWindow":100}}}]}}\n' "$session"
 else
  echo '{"kind":"frame","sessionId":"child","agentPath":["child"],"body":{"events":[{"kind":"turn_ended","outcome":{"kind":"completed"}}]}}'
 fi
 printf '{"kind":'
 read -r release < "$state/cli-release"
fi
if [ -f cli-capture-mcp ]; then`, 1)
			if err := os.WriteFile(input["command"], []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			saveMachineCLI(t, d, m, input)
			id := newMachineCLISession(t, d, m.envID, "")
			q := sqlc.New(sessionDB(t, d))
			var prior int64
			if scenario == "anchor" {
				if err := os.WriteFile(filepath.Join(m.state, "first"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				d.send(t, id, "earlier turn")
				d.waitSettled(t, id)
				prior = readCLIBinding(t, d, id).SeenInput
			}
			var orig string
			if scenario == "drop again" {
				file := d.mustUpload(t, "proof.txt", []byte("attachment evidence"))
				orig = uuid.NewV7().String()
				d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]any{"id": orig, "text": "unique original prompt", "attachments": []string{file.ID}}, nil, http.StatusAccepted)
			} else {
				orig = d.send(t, id, "unique original prompt")
			}

			if scenario == "ordinary failure" {
				d.waitSettled(t, id)
				s, err := q.GetSubmission(t.Context(), orig)
				if err != nil || s.Status != "unanswered" || !strings.Contains(s.Reason.String, "OAR run failed") {
					t.Fatalf("ordinary failure %+v %v", s, err)
				}
				if _, err := q.GetSubmission(t.Context(), "cli-resume:"+orig); err == nil {
					t.Fatal("retried ordinary failure")
				}
				return
			}
			var b sqlc.CliBinding
			eventually(t, "saved CLI session", func() (bool, any) {
				var err error
				b, err = q.GetCliBinding(t.Context(), id)
				return err == nil && b.ExternalID.Valid && b.ProcessGroup != 0 && b.SeenInput == 0 && b.UsageJson != "" && (scenario != "root ended" || strings.Contains(b.UsageJson, "4")), b
			})
			if scenario == "confirmed receipt" {
				// Reopen the crash window after the CLI result commits but before PiG finishes its stream.
				d.stop()
				const answer = "only the confirmed answer"
				if n, err := q.FinishCliAttempt(t.Context(), sqlc.FinishCliAttemptParams{SubmissionID: orig, Answer: sql.NullString{String: answer, Valid: true}}); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				d = startDexHome(t, app.Config{DataDir: dir}, home)
				m.connect(d)
				waitSettled(t, sessionDB(t, d), orig)
				d.watch(t, id).until(t, "receipt replay", answered(answer))
				sub, err := q.GetSubmission(t.Context(), orig)
				if err != nil || sub.Answer.String != answer || waitTaskFile(t, calls) != "new "+b.ExternalID.String+"\n" {
					t.Fatal(sub, err)
				}
				return
			}
			m.disconnect()
			if scenario == "root ended" {
				waitCLIFailure(t, d, orig, engine.CLIUnknownOutcome)
				return
			}
			waitCLIResume(t, q, orig)
			if scenario == "stop" {
				d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
				waitCLIFailure(t, d, orig, "stopped")
				r, err := q.GetCliAttempt(t.Context(), orig)
				if err != nil || r.Resume != "" {
					t.Fatal(r, err)
				}
				d.stop()
				d = startDexHome(t, app.Config{DataDir: dir}, home)
				m.connect(d)
				waitCLIFailure(t, d, orig, "stopped")
				if got := waitTaskFile(t, calls); got != "new "+b.ExternalID.String+"\n" {
					t.Fatal(got)
				}
				return
			}
			if scenario == "revoked" {
				d.must(t, http.MethodDelete, "/api/settings/runners/"+m.envID+"/pairing", nil, nil)
				waitCLIFailure(t, d, orig, engine.CLIResumeUnavailable)
				r, err := q.GetCliAttempt(t.Context(), orig)
				if err != nil || r.Resume != "" {
					t.Fatal(r, err)
				}
				return
			}
			if scenario == "replaced" {
				if _, err := sessionDB(t, d).ExecContext(t.Context(), "UPDATE cli_bindings SET external_id=? WHERE session_id=?", "replacement", id); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "restart" {
				d.stop()
				d = startDexHome(t, app.Config{DataDir: dir}, home)
			}
			if scenario == "queue" {
				d.send(t, id, "later message")
			}
			if scenario == "anchor" {
				if _, err := q.SetCliSeenInput(t.Context(), sqlc.SetCliSeenInputParams{SessionID: id, SeenInput: prior}); err != nil {
					t.Fatal(err)
				}
			}
			m.connect(d)
			if scenario == "running stop" {
				waitTaskFile(t, filepath.Join(m.state, "resumed"))
				d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
				waitCLIFailure(t, d, orig, "stopped")
				return
			}
			if scenario == "drop again" {
				eventually(t, "native continuation active", func() (bool, any) {
					b, err := q.GetCliBinding(t.Context(), id)
					return err == nil && strings.Contains(b.UsageJson, "9"), b
				})
				m.disconnect()
				waitCLIResume(t, q, orig)
				m.connect(d)
			}
			eventually(t, "final receipt", func() (bool, any) {
				sub, e := q.GetSubmission(t.Context(), orig)
				return e == nil && sub.Status != "pending", sub
			})
			sub, err := q.GetSubmission(t.Context(), orig)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "refused" || scenario == "anchor" || scenario == "replaced" || scenario == "exit" {
				if sub.Status != "unanswered" {
					t.Fatal(sub)
				}
				return
			}
			if sub.Status != "done" {
				t.Fatal(sub)
			}
			r, err := q.GetCliAttempt(t.Context(), orig)
			if err != nil || sub.Answer != r.Answer || r.Resume != "" || strings.Contains(sub.Answer.String, "before-drop|") {
				t.Fatal(sub, r, err)
			}
			if scenario == "drop again" {
				d.watch(t, id).until(t, "final native answer", answered(r.Answer.String))
				prompts := waitTaskFile(t, filepath.Join(m.state, "prompts"))
				if strings.Count(prompts, "unique original prompt") != 1 || strings.Count(prompts, "proof.txt") != 1 || strings.Count(prompts, "The Runner disconnected.") != 2 {
					t.Fatal(prompts)
				}
				want := "new " + b.ExternalID.String + "\n" + strings.Repeat("loaded "+b.ExternalID.String+"\n", 2)
				if got := waitTaskFile(t, calls); got != want {
					t.Fatal(got)
				}
			}

		})
	}
}

func TestUserTelegramReactionWaitsForCLIContinuation(t *testing.T) {
	for _, scenario := range []string{"success", "failure", "stop", "unpair"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			// Given a paired Telegram user and a remote CLI.
			gate := &reactionGate{calls: make(chan reactionCall, 10)}
			f := newFakeTelegram(t)
			f.reactGate = gate
			d := startTelegram(t, f, t.TempDir(), 42)
			m := enrollMachine(t, d)
			m.connect(d)
			useMachine(t, d, m, "echo")
			input := machineCLIInput(t, m)
			holdCLIMCP(t, m.state)
			script := strings.Replace(oarFixtureScript, "if [ -f cli-capture-mcp ]; then", fmt.Sprintf(`
if [ "$phase" = new ]; then
 printf '{"kind":"frame","sessionId":"%%s","body":{"events":[{"kind":"usage","usage":{"context":{"tokens":3,"contextWindow":100}}}]}}\n' "$session"
 read -r release < '%s/cli-release'
fi
if [ '%s' = failure ]; then exit 1; fi
if [ -f cli-capture-mcp ]; then`, m.state, scenario), 1)
			if err := os.WriteFile(input["command"], []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			saveMachineCLI(t, d, m, input)
			id := d.mainSession(t)
			d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
			f.message(1, 42, 42, "check the work")
			gate.expect(t, "1", "👀")
			gate.expect(t, "1", "🔥")
			q := sqlc.New(sessionDB(t, d))
			orig, err := q.GetSubmissionBySource(t.Context(), sql.NullString{String: "telegram:123:1", Valid: true})
			if err != nil {
				t.Fatal(err)
			}
			eventually(t, "remote session", func() (bool, any) {
				b, err := q.GetCliBinding(t.Context(), id)
				return err == nil && b.ExternalID.Valid && b.UsageJson != "", b
			})
			// When the Runner disconnects, the terminal reaction still depends on the continuation.
			m.disconnect()
			waitCLIResume(t, q, orig)
			if scenario == "stop" {
				f.message(2, 42, 42, "/stop")
				gate.expect(t, "1", "💔")
				return
			}
			if scenario == "unpair" {
				d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{}}, nil)
			}
			m.connect(d)
			// Then only a confirmed reply earns a success reaction.
			switch scenario {
			case "failure":
				gate.expect(t, "1", "👎")
			case "success":
				if reply := f.next(t); !strings.HasPrefix(reply.Text, "loaded:") {
					t.Fatal(reply.Text)
				}
				gate.expect(t, "1", "👍")
			case "unpair":
				eventually(t, "revoked reply", func() (bool, any) {
					msg, err := q.GetOutboxMessage(t.Context(), orig)
					return err == nil && msg.Status == "failed", msg.Status
				})
			}
		})
	}
}

func TestUserRecoversContinuedChildAnswerAfterModelChange(t *testing.T) {
	t.Parallel()
	// Given a CLI child interrupted during its first turn.
	ctx := t.Context()
	dir, home := t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	m := enrollMachine(t, d)
	m.connect(d)
	useMachine(t, d, m, "echo")
	input := machineCLIInput(t, m)
	holdCLIMCP(t, m.state)
	script := strings.Replace(oarFixtureScript, "if [ -f cli-capture-mcp ]; then", fmt.Sprintf(`
if [ "$phase" = new ]; then
 printf '{"kind":"frame","sessionId":"%%s","body":{"events":[{"kind":"text_delta","text":"before-drop|"},{"kind":"usage","usage":{"context":{"tokens":4,"contextWindow":100}}}]}}\n' "$session"
 read -r release < '%s/cli-release'
fi
text="saved child answer"
if [ -f cli-capture-mcp ]; then`, m.state), 1)
	if err := os.WriteFile(input["command"], []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	saveMachineCLI(t, d, m, input)
	parent := newParent(t, d)
	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{"title": "Recovered child", "message": "check", "provider": cliProviderID, "modelId": "default"}), &child)
	id := child.conversation(t)
	conn := sessionDB(t, d)
	q := sqlc.New(conn)
	eventually(t, "remote session", func() (bool, any) {
		b, err := q.GetCliBinding(ctx, id)
		return err == nil && b.ExternalID.Valid && b.UsageJson != "", b
	})
	orig, err := q.LatestTurn(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	m.disconnect()
	waitCLIResume(t, q, orig.ID)
	// When the native continuation finishes but the business settlement fails, change models before recovery.
	if _, err := conn.ExecContext(ctx, `CREATE TRIGGER block_receipt BEFORE UPDATE OF status ON submissions
 WHEN OLD.status = 'pending' BEGIN SELECT RAISE(FAIL,'receipt unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	m.connect(d)
	d.watch(t, id).until(t, "native answer", answeredWith("loaded: saved child answer"))
	m.disconnect()
	d.stop()
	wake := orig.ID
	if w, err := q.GetSubmission(ctx, wake); err != nil || w.Status != "pending" || !w.AdmittedAt.Valid {
		t.Fatalf("receipt %+v %v", w, err)
	}
	if err := q.SetSessionSettings(ctx, sqlc.SetSessionSettingsParams{BotID: "default", ID: id, ModelProvider: "faux", ModelID: "echo", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "DROP TRIGGER block_receipt"); err != nil {
		t.Fatal(err)
	}
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	m.connect(d)
	// Then both the original turn and the parent result retain the native answer.
	waitSettled(t, conn, wake)
	got, err := q.GetSubmission(ctx, orig.ID)
	if err != nil || got.Status != "done" || got.Answer.String != "loaded: saved child answer" {
		t.Fatalf("recovered answer %q reason %q: %v", got.Answer.String, got.Reason.String, err)
	}
	result, err := q.GetSubmission(ctx, "result:"+orig.ID)
	if err != nil || result.SessionID != parent || !strings.Contains(result.Content, got.Answer.String) || !strings.Contains(result.Content, `"outcome":"done"`) {
		t.Fatalf("parent result %+v %v", result, err)
	}
}

func TestUserGetsOneFinalCLINoticeAfterRootTurnDisconnect(t *testing.T) {
	for _, name := range []string{"session_report", "notify_user", "notify_user/before_summary"} {
		tool, _, beforeSummary := strings.Cut(name, "/")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a remote CLI with a real MCP grant and a paired channel.
			ctx := t.Context()
			dir := t.TempDir()
			f := newFakeTelegram(t)
			d := startTelegram(t, f, dir, 42)
			m := enrollMachine(t, d)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			m.connectWithInfo(d, outbound.Ready{CLIHostKey: "fixture", CLIMCPCommand: exe, CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
			useMachine(t, d, m, "echo")
			input := machineCLIInput(t, m)
			release := holdCLIMCP(t, m.state)
			header, _, _ := strings.Cut(oarFixtureScript, "# Prompt dispatched")
			script := header + fmt.Sprintf(`
cd '%s'
if [ "$phase" = new ] || [ '%t' = false ]; then
printf '{"kind":"frame","sessionId":"%%s","body":{"type":"pi/preflight_result","responseTo":"prompt","native":{"disposition":"started"},"events":[{"kind":"turn_active","inputId":"input"}]}}\n' "$session"
fi
printf '{"kind":"response","sessionId":"%%s","requestId":"prompt","body":{"kind":"accepted"}}\n' "$session"
printf '{"kind":"frame","sessionId":"%%s","body":{"events":[{"kind":"usage","usage":{"context":{"tokens":3,"contextWindow":100}}}]}}\n' "$session"
printf '%%s' "$session" > cli-session-id
cp "$config" cli-mcp
read -r release < cli-release
printf '{"kind":"frame","sessionId":"%%s","body":{"events":[{"kind":"turn_ended","outcome":{"kind":"completed"}},{"kind":"usage","usage":{"context":{"tokens":4,"contextWindow":100}}}]}}\n' "$session"
if [ '%t' = false ]; then echo '{"outcome":{"kind":"completed"}}'; fi
echo written > records-written
read -r release < cli-release
exit 1
`, m.state, beforeSummary, beforeSummary)
			if err := os.WriteFile(input["command"], []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			saveMachineCLI(t, d, m, input)
			var parent, id int64
			var project *machine
			if tool == "session_report" {
				project = addMachine(t, d, "Project")
				status, token := project.pair(d, project.issue(d))
				if status != http.StatusOK {
					t.Fatal(status)
				}
				project.token = token
				project.connect(d)
				useMachine(t, d, project, "echo")
				parent = newParent(t, d)
				var child childRef
				toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{"title": "CLI child", "message": "report", "provider": cliProviderID, "modelId": "default"}), &child)
				id = child.conversation(t)
			} else {
				id = d.mainSession(t)
				d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
				f.message(1, 42, 42, "notify")
			}
			old := awaitCLIMCP(t, m.state)
			conn := sessionDB(t, d)
			q := sqlc.New(conn)
			eventually(t, "native CLI active", func() (bool, any) {
				b, err := q.GetCliBinding(ctx, id)
				return err == nil && strings.Contains(b.UsageJson, "3"), b
			})
			orig, err := q.LatestTurn(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			m.disconnect()
			waitCLIResume(t, q, orig.ID)
			old.requireUnauthorized(t, old.URL, http.MethodPost)
			if project != nil {
				project.disconnect()
				project.waitOnline(d, false)
			}
			if err := os.Remove(filepath.Join(m.state, "cli-mcp")); err != nil {
				t.Fatal(err)
			}
			m.connectWithInfo(d, outbound.Ready{CLIHostKey: "fixture", CLIMCPCommand: exe, CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
			if project != nil {
				waitCLIResume(t, q, orig.ID)
				project.connect(d)
			}
			client := connectCLIMCP(t, awaitCLIMCP(t, m.state))
			requireCLIToolText(t, client, "genui_catalog", nil)
			if tool == "notify_user" {
				requireCLIToolText(t, client, "artifact_list", map[string]any{"limit": 1})
				d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{}}, nil)
				requireCLIToolError(t, client, "artifact_list", map[string]any{"limit": 1}, "channel input is not authorized")
				requireCLIToolError(t, client, "notify_user", map[string]any{"content": "attachment", "artifactId": uuid.NewV7().String(), "version": 1}, "channel input is not authorized")
				d.must(t, http.MethodPut, "/api/bots/default/channels/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
				requireCLIToolError(t, client, "bot_create", map[string]any{"name": "Denied"}, "user input")
			}
			requireCLIToolText(t, client, tool, map[string]any{"content": "final notice", "final": true})
			// When the Runner disconnects after turn_ended, hold settlement until Dex restarts.
			if _, err := conn.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER block_receipt BEFORE UPDATE OF status ON submissions
 WHEN OLD.session_id=%d BEGIN SELECT RAISE(FAIL,'receipt unavailable'); END`, id)); err != nil {
				t.Fatal(err)
			}
			if _, err := release.WriteString("release\n"); err != nil {
				t.Fatal(err)
			}
			waitTaskFile(t, filepath.Join(m.state, "records-written"))
			eventually(t, "root turn ended", func() (bool, any) {
				b, err := q.GetCliBinding(ctx, id)
				return err == nil && strings.Contains(b.UsageJson, "4"), err
			})
			m.disconnect()
			eventually(t, "saved CLI failure", func() (bool, any) { a, err := q.GetCliAttempt(ctx, orig.ID); return err == nil && a.Failure.Valid, err })
			d.stop()
			if _, err := conn.ExecContext(ctx, "DROP TRIGGER block_receipt"); err != nil {
				t.Fatal(err)
			}
			d = startDex(t, dir, f.srv.URL)
			m.connect(d)
			waitCLIFailure(t, d, orig.ID, engine.CLIUnknownOutcome)
			// Then the final tool remains the only result, even after receipt recovery.
			if _, err := q.GetSubmission(ctx, "cli-resume:"+orig.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("unexpected continuation: %v", err)
			}
			if tool == "session_report" {
				rows := resultRows(t, conn, parent)
				if len(rows) != 1 || !strings.HasPrefix(rows[0].id, "report:") || !strings.Contains(rows[0].content, "final notice") {
					t.Fatalf("parent received %d results", len(rows))
				}
			} else {
				var n int
				var kind string
				if err := conn.QueryRowContext(ctx, "SELECT count(*), coalesce(min(kind),'') FROM outbox_messages WHERE source_submission_id=?", orig.ID).Scan(&n, &kind); err != nil || n != 1 || kind != "proactive" {
					t.Fatalf("channel received %d outbox messages, kind %q: %v", n, kind, err)
				}
			}
		})
	}
}

func waitCLIResume(t *testing.T, q *sqlc.Queries, id string) {
	t.Helper()
	eventually(t, "waiting for original Runner", func() (bool, any) { r, e := q.GetCliAttempt(t.Context(), id); return e == nil && r.Resume != "", r })
}

func TestUserDisconnectsBeforeCLIAcceptsNextInput(t *testing.T) {
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	input := machineCLIInput(t, m)
	holdCLIMCP(t, m.state)
	script := strings.Replace(oarFixtureScript, "# Prompt dispatched", fmt.Sprintf(`
state='%s'
echo "$phase|$session|$text" >> "$state/trace"
if [ "$text" = "brand new task" ]; then
 printf '{"kind":"response","sessionId":"%%s","requestId":"prompt","body":{"kind":"accepted","queued":"adapter"}}\n' "$session"
 printf '{"kind":"frame","sessionId":"%%s","body":{"events":[{"kind":"turn_active"},{"kind":"usage","usage":{"context":{"tokens":17,"contextWindow":100}}}]}}\n' "$session"
 read -r line < "$state/cli-release"
fi`, m.state), 1)
	if err := os.WriteFile(input["command"], []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	saveMachineCLI(t, d, m, input)
	id := newMachineCLISession(t, d, m.envID, "")
	first := d.send(t, id, "earlier completed task")
	conn := sessionDB(t, d)
	waitSettled(t, conn, first)
	orig := d.send(t, id, "brand new task")
	eventually(t, "second process started", func() (bool, any) {
		b := readCLIBinding(t, d, id)
		return strings.Contains(b.UsageJson, "17") && b.ProcessGroup != 0, b
	})
	m.disconnect()
	m.connect(d)
	waitSettled(t, conn, orig)
	sub, err := sqlc.New(conn).GetSubmission(t.Context(), orig)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("status=%s answer=%q reason=%q trace=%q", sub.Status, sub.Answer.String, sub.Reason.String, waitTaskFile(t, filepath.Join(m.state, "trace")))
	if sub.Status != "unanswered" || sub.Reason.String != engine.CLIUnknownOutcome || strings.Count(waitTaskFile(t, filepath.Join(m.state, "trace")), "loaded|") != 1 {
		t.Fatal("current request never reached native CLI session")
	}
}
