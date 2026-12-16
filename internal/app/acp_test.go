package app_test

import (
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/acpproc/acptest"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner/runnertest"
)

const acpProviderID = "fixture-acp"

//go:embed testdata/acp-session.sh
var acpScript string

var acpSessionCLI = acptest.Shell(acpScript)

func registerAcpProvider(t *testing.T, d *dex) {
	t.Helper()
	registerAcpFixtureCLI(t, d, "fixture-cli", acpSessionCLI)
}

func newAcpSession(t *testing.T, d *dex, project string) string {
	t.Helper()
	path := fmt.Sprintf("/api/bots/default/sessions/%d", d.newSession(t).ID)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	return path
}

func TestUserRefreshesAcpModelsWithNewArgumentsAndKeepsSettingsAfterRestart(t *testing.T) {
	t.Parallel()
	dir, home := t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	program := filepath.Join(t.TempDir(), "fixture-cli")
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$#" = 2 ] && [ "$1" = --model ]`, 1)
	fixture = strings.Replace(fixture, "model=default thinking=low", `options='[{"configId":"model","type":"select","currentValue":"'"$2"'","options":[{"value":"'"$2"'"}]}]'
model=default thinking=low`, 1)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	input := api.ProviderInput{Api: "acp", Command: &program, Args: new("--model first"), AutoApprove: new(true)}
	d.must(t, http.MethodPut, acpSettingsPath, input, nil)
	if !slices.Contains(d.models(t), acpProviderID+"/first") {
		t.Fatal("initial CLI model is missing")
	}

	// Changing only arguments replaces the catalog and preserves the permission setting.
	input.Args = new("--model second")
	d.must(t, http.MethodPut, acpSettingsPath, input, nil)
	if models := d.models(t); slices.Contains(models, acpProviderID+"/first") || !slices.Contains(models, acpProviderID+"/second") {
		t.Fatalf("changed arguments did not replace the catalog: %v", models)
	}
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	eventually(t, "second model after restart", func() (bool, any) {
		models := d.models(t)
		return slices.Contains(models, acpProviderID+"/second"), models
	})
	var settings api.Settings
	d.must(t, http.MethodGet, "/api/settings", nil, &settings)
	idx := slices.IndexFunc(settings.Providers, func(p api.Provider) bool { return p.Id == acpProviderID })
	if idx < 0 || settings.Providers[idx].Args == nil || *settings.Providers[idx].Args != *input.Args ||
		settings.Providers[idx].AutoApprove == nil || !*settings.Providers[idx].AutoApprove {
		t.Fatalf("expected the saved arguments and permission setting after restart: %+v", settings.Providers)
	}
}

func TestUserCannotAutoApproveAcpModelDiscoveryPermissions(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	program := filepath.Join(t.TempDir(), "fixture-cli")
	fixture := strings.Replace(acpSessionCLI, `*'"method":"session/new"'*)`, `*'"method":"session/new"'*)
      reply '{"jsonrpc":"2.0","id":8,"method":"session/request_permission","params":{"options":[{"kind":"allow_once","optionId":"probe"}]}}'
      IFS= read -r decision
      case "$decision" in *'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac`, 1)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	var saved api.Provider
	d.must(t, http.MethodPut, acpSettingsPath, api.ProviderInput{Api: "acp", Command: &program, Args: new("acp"), AutoApprove: new(true)}, &saved)
	if saved.Error == nil || !strings.Contains(*saved.Error, "Dex denied") || saved.AutoApprove == nil || !*saved.AutoApprove {
		t.Fatalf("expected discovery to deny permission while the provider setting stays on: %+v", saved)
	}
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
			return it.Kind == "tool" && it.Status == "running" && it.Output == "Inspecting. Still working"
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
		return it.Kind == "tool" && it.Status == "done" && it.Output == "Project inspected" && it.Args["path"] == "note.txt" && it.Name == "Inspect project"
	}) || !slices.ContainsFunc(page.Items, func(it engine.Item) bool {
		return it.Kind == "tool" && it.Status == "done" && it.Output == "" && it.Name == "Temporary output"
	}) || !slices.ContainsFunc(page.Items, func(it engine.Item) bool {
		return it.Kind == "assistant" && it.Text == "Found a note."
	}) {
		t.Fatalf("ACP history: %+v", page.Items)
	}
}

func TestUserSwitchesAcpProviderInMain(t *testing.T) {
	t.Parallel()
	// Given Main has a completed turn on provider A.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	registerAcpProvider(t, d)
	id := d.mainSession(t)
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.send(t, id, "first question")
	w := d.watch(t, id)
	w.until(t, "answer from A", answered("new: first question"))

	// When the user switches the provider without clearing Main.
	program := filepath.Join(t.TempDir(), "other-cli")
	if err := os.WriteFile(program, []byte(acpSessionCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, "/api/settings/providers/fixture-acp-b", map[string]string{"api": "acp", "command": program, "args": "acp"}, nil)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": "fixture-acp-b", "modelId": "default"}, nil)
	d.send(t, id, "second question")

	// Then B starts a new CLI session and receives A's answer and the new question.
	w.until(t, "B sees A's answer", answered("new: Context from earlier in this Dex session:\nUser: first question\nAssistant: new: first question\n\nUser message:\nsecond question"))
}

func TestUserKeepsAnAcpSessionAcrossRestart(t *testing.T) {
	t.Parallel()
	// Given a separate Web session with a local ACP model and project.
	dir, home := t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	d.setModel(t, "echo")
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, t.TempDir())
	var session api.Session
	d.must(t, http.MethodGet, path, nil, &session)

	// When the user sends a file, the CLI gets its path on the Dex host.
	file := d.mustUpload(t, "note.txt", []byte("plain text file"))
	d.must(t, http.MethodPost, path+"/messages", api.MessageInput{
		Id: uuid.NewV7().String(), Text: "first", Attachments: new([]string{file.ID}),
	}, nil, http.StatusAccepted)
	w := d.watch(t, session.Id)
	w.until(t, "ACP first reply", answered("new: first\n\nAttached files:\n- "+filepath.Join(dir, "agents", "default", "workspace", file.Path)))

	// When the user sends a second turn after a restart, the CLI process loads the first session.
	d.waitSettled(t, session.Id)
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	eventually(t, "ACP model ready after restart", func() (bool, any) {
		models := d.models(t)
		return slices.Contains(models, acpProviderID+"/default"), models
	})
	d.send(t, session.Id, "second")
	d.watch(t, session.Id).until(t, "ACP continuity reply after restart", answered("loaded: second"))
	// Continue cannot start an ACP turn without a message. Compact is a message, so the CLI itself
	// compacts its context.
	d.must(t, http.MethodPost, path+"/continue", map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusForbidden)
	d.must(t, http.MethodPost, path+"/compact", nil, nil, http.StatusAccepted)
	d.watch(t, session.Id).until(t, "ACP compact reply", answered("loaded: /compact"))

}

func TestUserSwitchesModelAndThinkingWithinAnAcpSession(t *testing.T) {
	t.Parallel()
	// Given a session that ran its first turn with Model A and low thinking.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "echo")
	registerAcpProvider(t, d)
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "model-a"}, nil)
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": t.TempDir()}, nil)
	d.send(t, id, "choices")
	w := d.watch(t, id)
	w.until(t, "first ACP choices", answered("new: model-a low"))

	// When the user changes the model and thinking level without changing providers.
	var got api.Session
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"modelId": "model-b", "thinkingLevel": "high"}, &got)
	d.must(t, http.MethodGet, path, nil, &got)
	if got.Settings.Provider != acpProviderID || got.Settings.ModelID != "model-b" || got.Settings.ThinkingLevel != "high" {
		t.Fatalf("saved settings: %+v", got.Settings)
	}

	// Then the next turn uses both changes in the original CLI session.
	d.send(t, id, "choices")
	w.until(t, "updated ACP choices", answered("loaded: model-b high"))
	var list api.SessionList
	d.must(t, http.MethodGet, "/api/bots/default/sessions", nil, &list)
	if !slices.ContainsFunc(list.Sessions, func(c api.Session) bool {
		return c.Id == id && c.Settings.ModelID == "model-b" && c.Settings.ThinkingLevel == "high"
	}) {
		t.Fatal("session list does not show the saved ACP settings")
	}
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

	// Then Main follows the bot defaults when it has no override.
	parent := newParent(t, d)
	d.setModel(t, "echo")
	d.send(t, main, "main again")
	d.watch(t, main).until(t, "API reply after default model change", answered("echo: main again"))

	// When a native parent creates an ACP child, the result returns to the parent.
	project := t.TempDir()
	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{
		"title": "ACP child", "message": "child", "provider": acpProviderID, "modelId": "default", "cwd": project,
	}), &child)
	rows := waitResults(t, taskResultDB(t, dir), parent, 1)
	if body := resultBody(t, rows[0].content); body["session"] != child.ID || body["answer"] != "new: child" {
		t.Fatalf("ACP child result: %v", body)
	}
}

func TestUserAcpRoutineKeepsItsSessionWhenTheProjectChanges(t *testing.T) {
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
	d.watch(t, first.SessionID).until(t, "first routine reply", answeredWith("new: inspect project"))
	settledRoutine(t, d, routine.ID, first.ID)

	// When the Routine runs again, it loads the original session in the same directory.
	second := d.runNow(t, routine.ID)
	if second.SessionID != first.SessionID {
		t.Fatal("routine did not reuse its ACP session")
	}
	d.watch(t, second.SessionID).until(t, "second routine reply", answeredWith("loaded: inspect project"))
	settledRoutine(t, d, routine.ID, second.ID)

	// Then a different session project replaces only the CLI session.
	d.must(t, http.MethodPut, projectURL(first.SessionID), map[string]string{"cwd": t.TempDir()}, nil)
	moved := d.runNow(t, routine.ID)
	if moved.SessionID != first.SessionID {
		t.Fatal("routine did not reuse the Dex session")
	}
	d.watch(t, moved.SessionID).until(t, "routine handoff in new project", answeredWith("Assistant: loaded: inspect project"))
}

func TestUserKeepsUpgradedAcpRoutineOnTheSameRunner(t *testing.T) {
	t.Parallel()
	// Given a Routine that follows the Bot and has a Runner pinned by the old ACP code.
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), SSHProgram: ssh.SSHProgram})
	registerAcpProvider(t, d)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = acpProviderID, "default"
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	body := map[string]any{
		"name": "Upgraded ACP routine", "prompt": "inspect project", "session": "reuse", "enabled": true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
	}
	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	first := d.runNow(t, routine.ID)
	d.watch(t, first.SessionID).until(t, "first Routine reply", answeredWith("new: inspect project"))
	settledRoutine(t, d, routine.ID, first.ID)
	if _, err := sessionDB(t, d).ExecContext(t.Context(), "UPDATE sessions SET runner_id = ? WHERE id = ?", "local", first.SessionID); err != nil {
		t.Fatal(err)
	}

	// When the Routine runs again on Local, it keeps its session and CLI context.
	second := d.runNow(t, routine.ID)
	if second.SessionID != first.SessionID {
		t.Fatalf("same effective Runner retired session %d for %d", first.SessionID, second.SessionID)
	}
	d.watch(t, second.SessionID).until(t, "reused CLI session", answeredWith("loaded: inspect project"))
	settledRoutine(t, d, routine.ID, second.ID)

	// Then an actual Runner change starts a separate session.
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Remote", "kind": "ssh", "config": map[string]string{"host": "routine.internal", "user": "dev"},
	}, &remote, http.StatusCreated)
	d.setModel(t, "echo")
	body["runnerId"] = remote.ID
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+routine.ID, body, nil)
	third := d.runNow(t, routine.ID)
	if third.SessionID == first.SessionID {
		t.Fatal("different Runner reused the old session")
	}
	d.watch(t, third.SessionID).until(t, "reply on the new Runner", answered("echo: inspect project"))
}

func TestUserPinsARoutineBeforeChangingTheBotRunner(t *testing.T) {
	t.Parallel()
	// Given a reusable Routine that has run on the Bot's default Local Runner.
	ssh := runnertest.NewFakeSSH(t)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), SSHProgram: ssh.SSHProgram})
	d.setModel(t, "echo")
	body := map[string]any{
		"name": "Pinned Routine", "prompt": "check project", "session": "reuse", "enabled": true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
	}
	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	first := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, first.ID)

	// When the owner pins the Routine to Local and moves the Bot to an SSH Runner.
	body["runnerId"] = "local"
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+routine.ID, body, nil)
	pinned := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, pinned.ID)
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Remote", "kind": "ssh", "config": map[string]any{"host": "routine.internal", "user": "dev"},
	}, &remote, http.StatusCreated)
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.RunnerID = remote.ID
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)

	// Then the Routine keeps the Local Session it started when pinned.
	next := d.runNow(t, routine.ID)
	if next.SessionID != pinned.SessionID || pinned.SessionID == first.SessionID {
		t.Fatalf("expected a new pinned session that survives the Bot move; inherited=%d pinned=%d next=%d", first.SessionID, pinned.SessionID, next.SessionID)
	}
	d.watch(t, next.SessionID).until(t, "pinned Routine reply", answered("echo: check project"))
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
	d.send(t, session.Id, "known answer")
	d.watch(t, session.Id).until(t, "first answer before interruption", answered("new: known answer"))
	d.waitSettled(t, session.Id)
	id := d.send(t, session.Id, "hold-interrupted")
	waitTaskFile(t, filepath.Join(project, "hold-interrupted.pid"))

	// When Dex stops and opens the same workspace again.
	d.stop()
	d = startDexHome(t, app.Config{DataDir: dir}, home)
	q := sqlc.New(sessionDB(t, d))
	if attempt, err := q.GetAcpAttempt(t.Context(), id); err != nil || attempt.Answer.Valid || attempt.Failure.Valid {
		t.Fatalf("expected a claim without a finish after restart: %+v, %v", attempt, err)
	}
	eventually(t, "interrupted ACP receipt", func() (bool, any) {
		receipt, err := q.GetSubmission(t.Context(), id)
		return err == nil && receipt.Status == "unanswered" && receipt.Reason.String == engine.AcpUnknownOutcome, receipt
	})

	// Then the same input is never re-sent and a new input uses the same CLI session.
	d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": id, "text": "hold-interrupted"}, nil, http.StatusAccepted)
	next := d.send(t, session.Id, "after restart")
	d.waitSettled(t, session.Id)
	r, err := q.GetSubmission(t.Context(), next)
	if err != nil || r.Status != "done" {
		t.Fatalf("new message did not finish: %+v, %v", r, err)
	}
	log := waitTaskFile(t, filepath.Join(project, "acp-prompt-sessions"))
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected three prompts: %q", log)
	}
	firstCLI, _, _ := strings.Cut(lines[0], " ")
	blockedCLI, blocked, _ := strings.Cut(lines[1], " ")
	resumedCLI, nextPrompt, _ := strings.Cut(lines[2], " ")
	if firstCLI != blockedCLI || firstCLI != resumedCLI || blocked != "hold-interrupted" || nextPrompt != "after restart" {
		t.Fatalf("expected no replay and the same CLI session: %q", log)
	}
}

func TestUserReplacesAnAcpSessionInTheSameTurn(t *testing.T) {
	t.Parallel()
	// Given a confirmed reply and a CLI that has lost the session.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	id := newMachineACPSession(t, d, "", project)
	d.send(t, id, "first")
	d.watch(t, id).until(t, "first reply", answered("new: first"))
	if err := os.WriteFile(filepath.Join(project, "acp-forgot-session"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// When the user sends another input, Dex replaces the session before prompting.
	d.send(t, id, "second")
	d.watch(t, id).until(t, "replacement reply", answered("new: Context from earlier in this Dex session:\nUser: first\nAssistant: new: first\n\nUser message:\nsecond"))

	// Then the new CLI gets the full context and only one prompt.
	assertAcpReplaced(t, project, "first", "second")
	creation, err := os.ReadFile(filepath.Join(project, "acp-creation"))
	if err != nil || string(creation) != "new\nnew\n" {
		t.Fatalf("fixture creation requests: %q, %v", creation, err)
	}
}

func TestUserGetsALoginMessageBeforeTheFirstAcpPrompt(t *testing.T) {
	t.Parallel()
	// Given a CLI that requires login before it can create a session.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	id := newMachineACPSession(t, d, "", project)
	if err := os.WriteFile(filepath.Join(project, "acp-login-required"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// When the user sends a message, Dex reports how to log in and sends no prompt.
	waitACPFailure(t, d, d.send(t, id, "first"), "Log in to the CLI on the Dex host. Then send a new message.")
	if log := readAcpInputs(t, project); len(log) != 0 {
		t.Fatalf("unexpected ACP prompts: %+v", log)
	}
}

func TestUserCanContinueAfterAcpResumeFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		marker, failure string
		replace         bool
	}{
		{"acp-resume-login", "Log in to the CLI on the Dex host. Then send a new message.", false},
		{"acp-resume-busy", "The CLI session is not idle yet.", true},
		{"acp-resume-exit", "The CLI could not resume the original ACP session. No prompt was sent.", true},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			t.Parallel()
			// Given a saved CLI session that cannot resume right now.
			d := startDex(t, t.TempDir(), "")
			registerAcpProvider(t, d)
			project := t.TempDir()
			id := newMachineACPSession(t, d, "", project)
			d.send(t, id, "first")
			d.watch(t, id).until(t, "first reply", answered("new: first"))
			marker := filepath.Join(project, tc.marker)
			if err := os.WriteFile(marker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			// When resume fails, Dex sends no prompt and creates no session yet.
			waitACPFailure(t, d, d.send(t, id, "not sent"), tc.failure)
			creation, err := os.ReadFile(filepath.Join(project, "acp-creation"))
			if err != nil || string(creation) != "new\n" {
				t.Fatalf("fixture creation requests: %q, %v", creation, err)
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			// Then a new message continues with the missing input as context.
			d.send(t, id, "after failure")
			d.watch(t, id).until(t, "reply with missed input", answeredWith("User: not sent"))
			log := awaitAcpInputs(t, project, 2)
			if len(log) != 2 || (log[0].session != log[1].session) != tc.replace ||
				strings.Contains(log[1].text, "Assistant: new: first") != tc.replace {
				t.Fatalf("unexpected continuation: %+v", log)
			}
		})
	}
}

func TestUserResumesQueuedAcpInputAfterMainStop(t *testing.T) {
	t.Parallel()
	// Given the first Main turn is active without a partial answer.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	id, project := d.mainSession(t), t.TempDir()
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	gate := filepath.Join(project, "acp-release")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release.Close()
	d.send(t, id, "hold-cancel")
	pid := filepath.Join(project, "hold-cancel.pid")
	waitTaskFile(t, pid)
	w := d.watch(t, id)
	next := d.send(t, id, "queued next")
	w.until(t, "queued input", queuedItem(next))

	// When the user stops Main, the CLI gets a cancel while it is still live.
	target := w.activeRunTarget(t)
	d.must(t, http.MethodPost, path+"/abort?runTarget="+url.QueryEscape(target), nil, nil)
	cancel := waitTaskFile(t, filepath.Join(project, "acp-cancel"))
	if strings.Contains(cancel, `"id":`) || taskPIDGone(t, pid) {
		t.Fatalf("expected a cancel notification before exit: %s", cancel)
	}
	if _, err := fmt.Fprintln(release, "finish cancelling"); err != nil {
		t.Fatal(err)
	}

	// Then the queued input waits for cleanup and resumes the same session.
	w.until(t, "queued input resumes in the original CLI", answered("loaded: queued next"))
	log := awaitAcpInputs(t, project, 2)
	if len(log) != 2 || log[0].session != log[1].session || log[1].text != "queued next" {
		t.Fatalf("unexpected prompts after Stop: %+v", log)
	}
}

func TestUserKeepsMissedContextWhenAcpV2CancelsBeforeInsertion(t *testing.T) {
	t.Parallel()
	// Given a live CLI session and a prompt that has not been inserted.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	id := newMachineACPSession(t, d, "", project)
	d.send(t, id, "first")
	w := d.watch(t, id)
	w.until(t, "first reply", answered("new: first"))
	d.send(t, id, "hold-reject")
	waitTaskFile(t, filepath.Join(project, "hold-reject.pid"))

	// When the user stops, the CLI rejects the prompt without an idle update.
	d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
	d.send(t, id, "after rejection")

	// Then the next message resumes with the unseen input only as context.
	w.until(t, "original CLI gets the missed input", answered("loaded: Context from earlier in this Dex session:\nUser: hold-reject\n\nUser message:\nafter rejection"))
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
	second := send("second", "followUp")
	third, fourth := send("third", "followUp"), send("fourth", "followUp")
	w.until(t, "ACP follow-up waits in the native inbox", func(tr *transcript) bool {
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
	// A queued compaction is input too, and it would run right after the Stop.
	if _, err := q.CreateSessionAction(t.Context(), sqlc.CreateSessionActionParams{
		Key: "bot/compact-1", SessionID: session.Id, Action: "compact", Args: `{"instructions":"keep"}`, CreatedAt: 2,
	}); err != nil {
		t.Fatal(err)
	}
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
	if rows, err := q.ListSessionActions(t.Context(), session.Id); err != nil || len(rows) != 0 {
		t.Fatalf("the stopped session kept its queued actions: %+v, %v", rows, err)
	}
	log, err := os.ReadFile(filepath.Join(project, "acp-prompts"))
	if err != nil || strings.TrimSpace(string(log)) != "hold-first\nsecond\nthird\nfourth\nhold-stop" {
		t.Fatalf("fixture prompts: %q, %v", log, err)
	}
}

func TestUserRetriesOARAfterSessionCreationFails(t *testing.T) {
	t.Parallel()
	// Given a CLI that fails before it reports a session ID.
	d := startDex(t, t.TempDir(), "")
	project := t.TempDir()
	for name, script := range map[string]string{
		"installation": `echo '[{"runtimeId":"demo","installation":{"kind":"available"}}]'`,
		"run": `if [ ! -f ready ]; then echo offline >&2; exit 1; fi
echo '{"kind":"frame","sessionId":"new","body":{"events":[{"kind":"text_delta","text":"connected"}]}}'
echo '{"outcome":{"kind":"completed"}}'`,
	} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.must(t, http.MethodPut, acpSettingsPath, api.ProviderInput{
		Api: "oar", Command: new("/bin/sh"), Args: new("demo"), Models: &[]string{"default"},
	}, nil)
	id := newMachineACPSession(t, d, "", project)
	// When the first turn fails, the user can fix the CLI and try again.
	waitACPFailure(t, d, d.send(t, id, "first"), "OAR run failed: offline")
	if err := os.WriteFile(filepath.Join(project, "ready"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Then the same Dex Session accepts a new turn.
	d.send(t, id, "retry")
	d.watch(t, id).until(t, "retry reply", answered("connected"))
}
