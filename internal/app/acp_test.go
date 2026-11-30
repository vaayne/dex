package app_test

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

const acpProviderID = "fixture-acp"

const acpSessionCLI = `#!/bin/sh
set -eu
[ "$*" = acp ]
reply() { printf '%s\n' "$1"; }
options='[{"id":"model","type":"select","currentValue":"default","options":[{"value":"default","name":"CLI default"},{"value":"model-a","name":"Model A"},{"value":"model-b","name":"Model B"}]},{"id":"reasoning","category":"thought_level","type":"select","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]},{"id":"execution","category":"mode","type":"select","currentValue":"default","options":[{"value":"default","name":"Default"},{"value":"auto","name":"Auto"}]}]'
model=default thinking=low mode=default next=3
while IFS= read -r request; do
  case "$request" in
    *'"method":"initialize"'*)
      reply '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}' ;;
    *'"method":"session/new"'*)
      cwd=${request#*'"cwd":"'}
      cd "${cwd%%'"'*}"
      [ ! -f acp-session ]
      session=fixture-$$
      printf '%s\n' "$session" > acp-session
      phase=new
      printf '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"%s","configOptions":%s}}\n' "$session" "$options" ;;
    *'"method":"session/load"'*)
      read -r session < acp-session
      case "$request" in *'"sessionId":"'"$session"'"'*) ;; *) exit 1 ;; esac
      phase=loaded
      printf '{"jsonrpc":"2.0","id":2,"result":{"configOptions":%s}}\n' "$options" ;;
    *'"method":"session/set_config_option"'*'"sessionId":"'"$session"'"'*)
      case "$request" in *'"id":'"$next"','*) ;; *) exit 1 ;; esac
      case "$request" in
        *'"configId":"model"'*'"value":"model-a"'*) model=model-a ;;
        *'"configId":"model"'*'"value":"model-b"'*) model=model-b ;;
        *'"configId":"reasoning"'*'"value":"high"'*) thinking=high ;;
        *'"configId":"execution"'*'"value":"auto"'*) mode=auto ;;
        *) exit 1 ;;
      esac
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$next"
      next=$((next + 1)) ;;
    *'"method":"session/prompt"'*'"sessionId":"'"$session"'"'*)
      case "$request" in *'"id":'"$next"','*) ;; *) exit 1 ;; esac
      text=${request#*'"text":"'}
      text=${text%%'"'*}
      printf '%s\n' "$text" >> acp-prompts
      case "$text" in
        stream)
          update() { printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"%s","update":%s}}\n' "$session" "$1"; }
          update '{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Inspecting the project"}}'
          update '{"sessionUpdate":"tool_call","toolCallId":"inspect","title":"Inspect project","kind":"read","status":"in_progress","rawInput":{"path":"note.txt"}}'
          update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Found "}}'
          read -r release < acp-release
          update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","status":"completed","content":[{"type":"content","content":{"type":"text","text":"Project inspected"}}]}'
          update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"a note."}}'
          read -r release < acp-release
          printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next"
          continue ;;
        hold-*)
          printf '%s\n' "$$" > "$text.pid"
          if [ -p acp-release ]; then read -r release < acp-release; else read -r release; fi ;;
      esac
      if [ "$text" = choices ]; then text="$model $thinking $mode"; fi
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"%s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s: %s"}}}}\n' "$session" "$phase" "$text"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next" ;;
    *) exit 1 ;;
  esac
done
`

func registerAcpProvider(t *testing.T, d *dex) api.Provider {
	t.Helper()
	program := filepath.Join(t.TempDir(), "fixture-cli")
	if err := os.WriteFile(program, []byte(acpSessionCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	var provider api.Provider
	d.must(t, http.MethodPut, "/api/settings/providers/"+acpProviderID, map[string]string{"api": "acp", "command": program}, &provider)
	return provider
}

func newAcpSession(t *testing.T, d *dex, project string) string {
	t.Helper()
	path := fmt.Sprintf("/api/bots/default/sessions/%d", d.newSession(t).ID)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	return path
}

func TestUserStreamsAcpTranscriptBeforeTurnEnds(t *testing.T) {
	t.Parallel()
	// Given an ACP CLI that waits for the subscriber at two points in the turn.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	gate := filepath.Join(project, "acp-release")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release.Close()
	advance := func() {
		if _, err := fmt.Fprintln(release, "release"); err != nil {
			t.Fatal(err)
		}
	}
	path := newAcpSession(t, d, project)
	var session api.Session
	d.must(t, http.MethodGet, path, nil, &session)
	w := d.watch(t, session.Id)

	// When the user sends a prompt, SSE shows the CLI's partial reply and running tool.
	d.send(t, session.Id, "stream")
	w.until(t, "live ACP reply and running tool", func(tr *transcript) bool {
		return tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "assistant" && it.Text == "Found "
		}) && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "tool" && it.Status == "running"
		})
	})
	advance()
	w.until(t, "live ACP reply and completed tool", func(tr *transcript) bool {
		return tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "assistant" && it.Text == "Found a note."
		}) && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "tool" && it.Status == "done" && it.Output == "Project inspected"
		})
	})
	advance()

	// Then the history page keeps the same answer, thought, and tool result.
	w.until(t, "confirmed ACP answer", answered("Found a note."))
	var page engine.History
	d.must(t, http.MethodGet, path+"/history?before=9007199254740991", nil, &page)
	if !slices.ContainsFunc(page.Items, func(it engine.Item) bool {
		return it.Kind == "thinking" && it.Text == "Inspecting the project"
	}) || !slices.ContainsFunc(page.Items, func(it engine.Item) bool {
		return it.Kind == "tool" && it.Status == "done" && it.Output == "Project inspected" && it.Args["path"] == "note.txt"
	}) || !slices.ContainsFunc(page.Items, func(it engine.Item) bool {
		return it.Kind == "assistant" && it.Text == "Found a note."
	}) {
		t.Fatalf("ACP history: %+v", page.Items)
	}
}

func TestUserChatsWithAcpProviderAndSessionLocks(t *testing.T) {
	t.Parallel()
	// Given a separate Web session with a local ACP model and project.
	dir, home := t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	d.setModel(t, "echo")
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, t.TempDir())
	var session api.Session
	d.must(t, http.MethodGet, path, nil, &session)

	// When the user sends an attachment, Dex rejects it before the CLI runs.
	file := d.mustUpload(t, "note.txt", []byte("plain text file"))
	d.must(t, http.MethodPost, path+"/messages", api.MessageInput{
		Id: uuid.NewV7().String(), Text: "with attachment", Attachments: new([]string{file.ID}),
	}, nil, http.StatusBadRequest)

	// When the user sends two text turns, the second CLI process loads the first session.
	d.send(t, session.Id, "first")
	w := d.watch(t, session.Id)
	w.until(t, "ACP first reply", answered("new: first"))
	d.must(t, http.MethodGet, path, nil, &session)
	if session.LockedProvider == nil || *session.LockedProvider != acpProviderID {
		t.Fatalf("session lock: %+v", session.LockedProvider)
	}
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	eventually(t, "ACP model ready after restart", func() (bool, any) {
		models := d.models(t)
		return slices.Contains(models, acpProviderID+"/default"), models
	})
	d.send(t, session.Id, "second")
	d.watch(t, session.Id).until(t, "ACP continuity reply after restart", answered("loaded: second"))
	var list struct {
		Sessions []api.Session `json:"sessions"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
	if !slices.ContainsFunc(list.Sessions, func(c api.Session) bool {
		return c.Id == session.Id && c.LockedProvider != nil && *c.LockedProvider == acpProviderID
	}) {
		t.Fatal("session list does not show the ACP lock")
	}

	// Then the user cannot change the binding or rewrite its history.
	for _, change := range []struct {
		method, route string
		body          any
	}{
		{http.MethodPut, "/settings", map[string]string{"provider": "faux", "modelId": "echo"}},
		{http.MethodPut, "/settings", map[string]string{}},
		{http.MethodPut, "/runner", map[string]string{"runnerId": "local"}},
		{http.MethodPut, "/project", map[string]string{"cwd": t.TempDir()}},
		{http.MethodPost, "/fork", map[string]int{"entryId": 1}},
		{http.MethodPost, "/clear", map[string]string{"id": uuid.NewV7().String()}},
		{http.MethodPost, "/continue", map[string]string{"id": uuid.NewV7().String()}},
		{http.MethodPost, "/compact", nil},
	} {
		d.must(t, change.method, path+change.route, change.body, nil, http.StatusForbidden)
	}

	// A new session can select another Runner, but ACP input requires the local Runner.
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Remote", "kind": "ssh", "config": map[string]string{"host": "remote.invalid", "user": "dev"},
	}, &remote, http.StatusCreated)
	remotePath := newAcpSession(t, d, t.TempDir())
	d.must(t, http.MethodPut, remotePath+"/runner", map[string]string{"runnerId": remote.ID}, nil)
	d.must(t, http.MethodPost, remotePath+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "remote"}, nil, http.StatusForbidden)
}

func TestUserSwitchesModelAndModeWithinLockedAcpSession(t *testing.T) {
	t.Parallel()
	// Given a session that ran its first turn with Model A and the default mode.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	provider := registerAcpProvider(t, d)
	if provider.AcpModes == nil || !slices.ContainsFunc(*provider.AcpModes, func(m api.ACPMode) bool { return m.ID == "auto" }) {
		t.Fatalf("provider modes: %v", provider.AcpModes)
	}
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "model-a", "acpMode": "default"}, nil)
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": t.TempDir()}, nil)
	d.send(t, id, "choices")
	w := d.watch(t, id)
	w.until(t, "first ACP choices", answered("new: model-a low default"))

	// When the user changes the model, thinking level, and mode without changing providers.
	var got api.Session
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"modelId": "model-b", "thinkingLevel": "high", "acpMode": "auto"}, &got)
	if got.LockedProvider == nil || *got.LockedProvider != acpProviderID {
		t.Fatalf("session lock: %v", got.LockedProvider)
	}
	d.must(t, http.MethodGet, path, nil, &got)
	if got.Settings.Provider != acpProviderID || got.Settings.ModelID != "model-b" || got.Settings.ThinkingLevel != "high" || got.Settings.AcpMode != "auto" {
		t.Fatalf("saved settings: %+v", got.Settings)
	}

	// Then the next turn uses all three changes in the original CLI session.
	d.send(t, id, "choices")
	w.until(t, "updated ACP choices", answered("loaded: model-b high auto"))
	var list api.SessionList
	d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
	if !slices.ContainsFunc(list.Sessions, func(c api.Session) bool { return c.Id == id && c.Settings.AcpMode == "auto" }) {
		t.Fatal("session list does not show the saved ACP mode")
	}
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"provider": "faux", "modelId": "echo"}, nil, http.StatusForbidden)
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"provider": "", "modelId": ""}, nil, http.StatusForbidden)
}

func TestUserUsesAcpProviderInMainAndChildSession(t *testing.T) {
	t.Parallel()
	// Given a bot with an ACP default and no project override in Main.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	registerAcpProvider(t, d)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = acpProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	main := d.mainSession(t)

	// When the user writes in Main, the CLI runs in the local bot workspace.
	d.send(t, main, "main")
	d.watch(t, main).until(t, "ACP reply in Main", answered("new: main"))
	workspace := filepath.Join(dir, "agents", "default", "workspace")
	if got := waitTaskFile(t, filepath.Join(workspace, "acp-prompts")); strings.TrimSpace(got) != "main" {
		t.Fatalf("workspace prompt: %q", got)
	}

	// Then Main keeps its original binding even after the bot default changes.
	parent := newParent(t, d)
	d.send(t, main, "main again")
	d.watch(t, main).until(t, "ACP reply after default model change", answered("loaded: main again"))

	// When a native parent creates an ACP child, the result returns to the parent.
	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{
		"title": "ACP child", "message": "child", "provider": acpProviderID, "modelId": "default", "cwd": t.TempDir(),
	}), &child)
	rows := waitResults(t, taskResultDB(t, dir), parent, 1)
	if body := resultBody(t, rows[0].content); body["session"] != child.ID || body["answer"] != "new: child" {
		t.Fatalf("ACP child result: %v", body)
	}
}

func TestUserAcpRoutineKeepsItsSessionUntilTheProjectChanges(t *testing.T) {
	t.Parallel()
	// Given a reusable Routine with an ACP model and a local project.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = acpProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	body := map[string]any{
		"name": "ACP routine", "prompt": "inspect project", "cwd": t.TempDir(),
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "Asia/Shanghai", "session": "reuse", "enabled": true,
	}
	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	first := d.runNow(t, routine.ID)
	d.watch(t, first.SessionID).until(t, "first routine reply", answered("new: inspect project"))
	settledRoutine(t, d, routine.ID, first.ID)

	// When the Routine runs again, it loads the original session in the same directory.
	second := d.runNow(t, routine.ID)
	if second.SessionID != first.SessionID {
		t.Fatal("routine did not reuse its ACP session")
	}
	d.watch(t, second.SessionID).until(t, "second routine reply", answered("loaded: inspect project"))
	settledRoutine(t, d, routine.ID, second.ID)

	// Then a different project gets a new session instead of moving the original one.
	body["cwd"] = t.TempDir()
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+routine.ID, body, nil)
	moved := d.runNow(t, routine.ID)
	if moved.SessionID == first.SessionID {
		t.Fatal("routine moved the bound ACP session")
	}
	d.watch(t, moved.SessionID).until(t, "routine reply in new project", answered("new: inspect project"))
}

func TestUserRestartsWithoutReplayingAcpPrompt(t *testing.T) {
	t.Parallel()
	// Given an ACP turn whose prompt reached the CLI but did not finish.
	dir, home, project := t.TempDir(), t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, project)
	var session api.Session
	d.must(t, http.MethodGet, path, nil, &session)
	id := d.send(t, session.Id, "hold-interrupted")
	waitTaskFile(t, filepath.Join(project, "hold-interrupted.pid"))

	// When Dex stops and opens the same workspace again.
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "interrupted ACP receipt", func() (bool, any) {
		receipt, err := q.GetSubmission(t.Context(), id)
		return err == nil && receipt.Status == "unanswered" && receipt.Reason.String == engine.AcpUnknownOutcome, receipt
	})

	// Then the interrupted prompt ran once, and new input loads the original CLI session.
	d.send(t, session.Id, "after restart")
	d.watch(t, session.Id).until(t, "ACP reply after an interrupted turn", answered("loaded: after restart"))
	log, err := os.ReadFile(filepath.Join(project, "acp-prompts"))
	if err != nil || strings.TrimSpace(string(log)) != "hold-interrupted\nafter restart" {
		t.Fatalf("fixture prompts: %q, %v", log, err)
	}
}

func TestUserQueuesAndStopsAcpSession(t *testing.T) {
	t.Parallel()
	// Given a running ACP turn whose fixture waits for a signal.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	gate := filepath.Join(project, "acp-release")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release.Close()
	path := newAcpSession(t, d, project)
	var session api.Session
	d.must(t, http.MethodGet, path, nil, &session)
	w := d.watch(t, session.Id)
	q := sqlc.New(sessionDB(t, d))
	send := func(text, mode string) string {
		id := uuid.NewV7().String()
		d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": id, "text": text, "mode": mode}, nil, http.StatusAccepted)
		return id
	}
	d.send(t, session.Id, "hold-first")
	waitTaskFile(t, filepath.Join(project, "hold-first.pid"))

	// When the user sends three more inputs, the native Inbox holds just one follow-up.
	second := send("second", "steer")
	third, fourth := send("third", "followUp"), send("fourth", "followUp")
	w.until(t, "ACP steer waits as a follow-up", func(tr *transcript) bool {
		return slices.ContainsFunc(tr.items, func(it item) bool { return it.ID == second && it.Queued && !it.Steer })
	})
	for _, id := range []string{third, fourth} {
		if receipt, err := q.GetSubmission(t.Context(), id); err != nil || receipt.AdmittedAt.Valid || receipt.Status != "pending" {
			t.Fatalf("input %s should wait in control storage: %+v, %v", id, receipt, err)
		}
	}
	if _, err := fmt.Fprintln(release, "release"); err != nil {
		t.Fatal(err)
	}
	w.until(t, "last queued ACP reply", answered("loaded: fourth"))

	// Then the CLI sees those prompts in order. A later Stop ends the process group
	// and withdraws inputs from both queues without sending them to the CLI.
	active := d.send(t, session.Id, "hold-stop")
	pidText := waitTaskFile(t, filepath.Join(project, "hold-stop.pid"))
	pid, err := strconv.Atoi(strings.TrimSpace(pidText))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid fixture PID: %q", pidText)
	}
	native, pending := send("withdraw-native", "followUp"), send("withdraw-pending", "followUp")
	w.until(t, "native follow-up before Stop", queuedItem(native))
	d.must(t, http.MethodPost, path+"/abort", nil, nil)
	eventually(t, "ACP process group exits", func() (bool, any) {
		err := syscall.Kill(-pid, 0)
		return errors.Is(err, syscall.ESRCH), err
	})
	for _, id := range []string{active, native, pending} {
		if receipt, err := q.GetSubmission(t.Context(), id); err != nil || receipt.Status != "unanswered" || receipt.Answer.Valid {
			t.Fatalf("stopped input %q: %+v, %v", id, receipt, err)
		}
	}
	log, err := os.ReadFile(filepath.Join(project, "acp-prompts"))
	if err != nil || strings.TrimSpace(string(log)) != "hold-first\nsecond\nthird\nfourth\nhold-stop" {
		t.Fatalf("fixture prompts: %q, %v", log, err)
	}
}
