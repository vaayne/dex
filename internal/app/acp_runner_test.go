package app_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"uuid"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/runner/outbound"
	"github.com/sourcegraph/jsonrpc2"
)

const acpSettingsPath = "/api/settings/providers/" + acpProviderID

func assertACPRequestError(t *testing.T, d *dex, method, path string, body any, want int, message string) {
	t.Helper()
	status, raw := d.call(t, method, path, body)
	if status != want || !strings.Contains(raw, message) {
		t.Fatalf("%s %s: %d %s; want %d and %q", method, path, status, raw, want, message)
	}
}

func machineACPInput(t *testing.T, m *machine) map[string]string {
	t.Helper()
	program := filepath.Join(m.state, "fixture-cli")
	if err := os.WriteFile(program, []byte(acpSessionCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"api": "acp", "command": program, "runnerId": m.envID}
}

func saveMachineACP(t *testing.T, d *dex, m *machine, input map[string]string) api.Provider {
	t.Helper()
	var saved api.Provider
	d.must(t, http.MethodPut, acpSettingsPath, input, &saved)
	if saved.Error != nil || saved.RunnerId == nil || *saved.RunnerId != m.envID || !slices.Contains(d.models(t), acpProviderID+"/model-a") {
		t.Fatalf("Machine provider: %+v, error: %v", saved, saved.Error)
	}
	return saved
}

func machineACP(t *testing.T) (*dex, *machine) {
	t.Helper()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	saveMachineACP(t, d, m, machineACPInput(t, m))
	return d, m
}

func connectACPAgent(t *testing.T, d *dex, m *machine, hostKey, loginPath string) {
	t.Helper()
	ws, err := m.dial(d, m.token)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	m.ws, m.done = ws, done
	go func() {
		defer close(done)
		local := node.NewNodeExecutionEnv(node.NodeExecutionEnvOptions{Cwd: filepath.Join(m.state, "workspace")})
		_ = outbound.ServeWithInfo(t.Context(), ws, local, outbound.Ready{AcpHostKey: hostKey}, loginPath)
	}()
	m.waitOnline(d, true)
}

func newMachineACPSession(t *testing.T, d *dex, runnerID, project string) int64 {
	t.Helper()
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	if runnerID != "" {
		d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": runnerID}, nil)
	}
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	if project != "" {
		d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	}
	return id
}

func waitACPFailure(t *testing.T, d *dex, id, reason string) {
	t.Helper()
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "ACP failure: "+reason, func() (bool, any) {
		receipt, err := q.GetSubmission(t.Context(), id)
		return err == nil && receipt.Status == "unanswered" && receipt.Reason.String == reason, receipt
	})
}

func TestUserListsAcpModelsOnAMachine(t *testing.T) {
	t.Parallel()
	// Given a CLI on a connected Machine.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	program := filepath.Join(m.state, "opencode")
	if err := os.WriteFile(program, []byte(acpSessionCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	connectACPAgent(t, d, m, "fixture-host", m.state)

	// When the user lists Runners, the Machine reports the CLI on its login PATH.
	var runners api.RunnerList
	d.must(t, http.MethodGet, "/api/settings/runners", nil, &runners)
	idx := slices.IndexFunc(runners.Runners, func(r api.Runner) bool { return r.Id == m.envID })
	if idx < 0 {
		t.Fatalf("Machine missing from Runner list: %+v", runners)
	}
	status := runners.Runners[idx].Runner
	if status == nil || status.AcpClis == nil || len(*status.AcpClis) != 1 {
		t.Fatalf("Machine status: %+v; want one detected CLI", status)
	}
	cli := (*status.AcpClis)[0]
	if cli.Id != "opencode-acp" || cli.Command != "opencode" || !cli.Detected || cli.Path == nil || *cli.Path != program {
		t.Fatalf("Machine CLI: %+v; want detected OpenCode at %s", cli, program)
	}

	// Then the reported command lists models in both preview and save.
	input := map[string]string{"api": "acp", "command": cli.Command, "runnerId": m.envID}
	var listed api.ProviderModelList
	d.must(t, http.MethodPost, "/api/settings/provider-models", input, &listed)
	if !slices.Contains(listed.Models, api.ProviderModel{Id: "model-a", Name: "Model A"}) {
		t.Fatalf("preview models: %+v", listed.Models)
	}
	saved := saveMachineACP(t, d, m, input)
	if saved.AcpModes == nil || !slices.ContainsFunc(*saved.AcpModes, func(mode api.ACPMode) bool { return mode.ID == "auto" }) {
		t.Fatalf("Machine provider modes: %+v", saved.AcpModes)
	}
}

func TestUserListsAcpModelsAfterMachineReconnectsAtStartup(t *testing.T) {
	t.Parallel()
	// Given a saved Machine provider and a stopped agent connection.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	m := enrollMachine(t, d)
	m.connect(d)
	saveMachineACP(t, d, m, machineACPInput(t, m))
	m.disconnect()
	d.stop()

	// When Dex starts before the agent, startup discovery waits for the reconnect.
	d = startDex(t, dir, "")
	m.waitOnline(d, false)
	m.connect(d)

	// Then the saved provider lists its models without a new save.
	eventually(t, "ACP models after reconnect", func() (bool, any) {
		var settings api.Settings
		d.must(t, http.MethodGet, "/api/settings", nil, &settings)
		for _, p := range settings.Providers {
			if p.Id == acpProviderID && p.Error != nil {
				t.Fatalf("startup discovery: %s", *p.Error)
			}
		}
		models := d.models(t)
		return slices.Contains(models, acpProviderID+"/model-a"), models
	})
}

func TestUserStreamsAcpTextFromAMachine(t *testing.T) {
	t.Parallel()
	// Given a CLI that pauses after its first text update.
	d, m := machineACP(t)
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
	id := newMachineACPSession(t, d, m.envID, project)

	// When the user sends a prompt, text arrives before the CLI finishes.
	w := d.watch(t, id)
	d.send(t, id, "stream")
	w.until(t, "live text from the Machine", func(tr *transcript) bool {
		return tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "assistant" && it.Text == "Found "
		})
	})
	if _, err := fmt.Fprint(release, "release\nrelease\n"); err != nil {
		t.Fatal(err)
	}
	w.until(t, "confirmed answer from the Machine", answered("Found a note."))
}

func TestUserResumesAcpSessionOnAMachine(t *testing.T) {
	t.Parallel()
	// Given a Claude adapter on a Machine and a Bot with instructions.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	program := filepath.Join(m.state, "claude-agent-acp")
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$#" = 0 ]`, 1)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	saveMachineACP(t, d, m, map[string]string{"api": "acp", "command": program, "runnerId": m.envID})
	const instructions = "Keep each reply short."
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Instructions = instructions
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	workspace := m.botWorkspace("default")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "acp-capture-mcp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id := newMachineACPSession(t, d, m.envID, "")
	w := d.watch(t, id)
	d.send(t, id, "first")
	w.until(t, "first reply", answered("new: first"))
	for _, method := range []string{"new", "resume"} {
		data, err := os.ReadFile(filepath.Join(workspace, "acp-mcp-"+method))
		wire := string(data)
		if err != nil || !strings.Contains(wire, `"mcpServers":[]`) || !strings.Contains(wire, instructions) ||
			!strings.Contains(wire, `"mode":"append"`) || !strings.Contains(wire, `"CronCreate"`) ||
			strings.Contains(wire, `mcp__dex__`) || strings.Contains(wire, `"Agent"`) ||
			strings.Contains(wire, `"ListAgents"`) || strings.Contains(wire, `"SendMessage"`) || strings.Contains(wire, `"TaskStop"`) {
			t.Fatalf("remote Claude ACP %s setup: %s, %v", method, wire, err)
		}
	}

	// When the agent reconnects, the next turn resumes the same CLI session.
	m.disconnect()
	m.connect(d)
	d.send(t, id, "second")
	w.until(t, "resumed reply", answered("loaded: second"))
	log, err := os.ReadFile(filepath.Join(workspace, "acp-prompts"))
	if err != nil || string(log) != "first\nsecond\n" {
		t.Fatalf("Machine workspace prompts: %q, %v", log, err)
	}
}

func TestUserSelectsTheAcpProvidersMachine(t *testing.T) {
	t.Parallel()
	// Given a provider that loads its models on Laptop with explicit arguments.
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	input := machineACPInput(t, m)
	input["args"] = "--stdio  --fixture"
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$#" = 2 ] && [ "$1" = --stdio ] && [ "$2" = --fixture ]`, 1)
	writeFile(t, input["command"], fixture)
	var listed api.ProviderModelList
	d.must(t, http.MethodPost, "/api/settings/provider-models", input, &listed)
	if !slices.Contains(listed.Models, api.ProviderModel{Id: "model-a", Name: "Model A"}) {
		t.Fatalf("preview models: %+v", listed.Models)
	}
	saveMachineACP(t, d, m, input)
	// Selecting the model also selects its Machine. The CLI runs there with the saved arguments.
	id := newMachineACPSession(t, d, "", "")
	var conv api.Session
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodGet, path, nil, &conv)
	if conv.RunnerId == nil || *conv.RunnerId != m.envID {
		t.Fatalf("Session Runner = %v; want %s", conv.RunnerId, m.envID)
	}
	d.send(t, id, "Machine turn")
	d.watch(t, id).until(t, "Machine reply", answered("new: Machine turn"))
	log, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "acp-prompts"))
	if err != nil || string(log) != "Machine turn\n" {
		t.Fatalf("Machine prompts: %q, %v", log, err)
	}

	// A reusable Automation on Local cannot save a model that needs the Machine.
	d.setModel(t, "echo")
	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Local Routine", "prompt": "Local turn", "session": "reuse", "enabled": true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
	}, &routine, http.StatusCreated)
	first := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, first.ID)
	settings := sessionPath(first.SessionID, "settings")
	d.must(t, http.MethodPatch, settings, map[string]string{"thinkingLevel": "off"}, nil)
	assertACPRequestError(t, d, http.MethodPatch, settings, map[string]string{"provider": acpProviderID, "modelId": "model-a"},
		http.StatusConflict, "change the Automation's Runner first")
	second := d.runNow(t, routine.ID)
	if second.SessionID != first.SessionID {
		t.Fatalf("Routine replaced Session %d with %d", first.SessionID, second.SessionID)
	}
	d.watch(t, second.SessionID).until(t, "Routine keeps its Local model", func(tr *transcript) bool {
		return countKind(tr, "assistant") == 2 && answered("echo: Local turn")(tr)
	})
}

func TestUserMovesMainToTheCliMachineAndBack(t *testing.T) {
	t.Parallel()
	d, m := machineACP(t)
	d.setModel(t, "echo")
	id := d.mainSession(t)
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	project := t.TempDir()
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	d.send(t, id, "Earlier input")
	w := d.watch(t, id)
	w.until(t, "local reply", answered("echo: Earlier input"))
	d.waitSettled(t, id)
	q := sqlc.New(sessionDB(t, d))
	before, err := q.GetSession(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}

	// Fixing the selection to the current Runner keeps the project.
	d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": "local"}, nil)
	assertProject(t, d, id, project)
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "model-a"}, nil)
	assertProject(t, d, id, "")
	d.send(t, id, "Machine input")
	w.until(t, "ACP context handoff", answeredWith("Assistant: echo: Earlier input"))
	d.waitSettled(t, id)
	remote, err := q.GetSession(t.Context(), id)
	if err != nil || remote.ExecutionID != before.ExecutionID || remote.RunnerID != m.envID {
		t.Fatalf("moved Session = %+v, %v; original execution = %v", remote, err, before.ExecutionID)
	}
	log, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "acp-prompts"))
	if err != nil || !strings.Contains(string(log), "Earlier input") || !strings.Contains(string(log), "Machine input") {
		t.Fatalf("Machine prompt: %q, %v", log, err)
	}
	var entryID int64
	for _, entry := range w.tr.items {
		if entry.Boundary == "runner" {
			t.Fatal("an in-place move wrote a fork boundary")
		}
		if entry.Kind == "assistant" {
			entryID = entry.EntryID
		}
	}
	assertACPRequestError(t, d, http.MethodPost, path+"/fork", map[string]any{
		"id": uuid.NewV7().String(), "entryId": entryID, "runnerId": "local",
	}, http.StatusForbidden, "Selected Runner: local")

	var saved api.Session
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"provider": "faux", "modelId": "echo"}, &saved)
	if saved.RunnerId == nil || *saved.RunnerId != m.envID {
		t.Fatalf("API model did not keep the Machine: %+v", saved)
	}
	d.must(t, http.MethodPut, path+"/runner", map[string]string{"runnerId": ""}, nil)
	d.send(t, id, "Back to Local")
	w.until(t, "reply after following the Bot", answered("echo: Back to Local"))
}

func TestUserAlignsBotAndChildWithTheCliMachine(t *testing.T) {
	t.Parallel()
	d, m := machineACP(t)
	d.setModel(t, "echo")
	main := d.mainSession(t)
	mainPath := fmt.Sprintf("/api/bots/default/sessions/%d", main)
	d.must(t, http.MethodPut, mainPath+"/project", map[string]string{"cwd": t.TempDir()}, nil)
	parent := newParent(t, d)
	pinned := d.newSession(t).ID
	pinnedPath := fmt.Sprintf("/api/bots/default/sessions/%d", pinned)
	d.must(t, http.MethodPut, pinnedPath+"/runner", map[string]string{"runnerId": "local"}, nil)

	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{
		"title": "Machine child", "message": "Child turn", "provider": acpProviderID, "modelId": "model-a",
	}), &child)
	d.watch(t, child.conversation(t)).until(t, "Machine child reply", answered("new: Child turn"))
	waitResults(t, sessionDB(t, d), parent, 1)

	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
	bot.Provider, bot.ModelID = acpProviderID, "model-a"
	d.must(t, http.MethodPut, "/api/bots/default", bot, &bot)
	if bot.RunnerID != m.envID || bot.Provider != acpProviderID {
		t.Fatalf("Bot model and Runner: %s/%s on %s", bot.Provider, bot.ModelID, bot.RunnerID)
	}
	assertProject(t, d, main, "")
	assertACPRequestError(t, d, http.MethodPost, pinnedPath+"/messages", map[string]string{
		"id": uuid.NewV7().String(), "text": "Blocked Web input",
	}, http.StatusForbidden, "Selected Runner: local")

	var routine automationInfo
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "Wrong Runner", "prompt": "Blocked Routine input", "runnerId": "local", "session": "new", "enabled": true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
	}, &routine, http.StatusCreated)
	run := d.runNow(t, routine.ID)
	waitACPFailure(t, d, run.ID, "CLI provider fixture-acp requires Runner Laptop. Selected Runner: local.")
	log, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "acp-prompts"))
	if err != nil || string(log) != "Child turn\n" {
		t.Fatalf("Machine prompts: %q, %v", log, err)
	}

	// An unrelated settings change does not move this pinned Session.
	var saved api.Session
	d.must(t, http.MethodPatch, pinnedPath+"/settings", map[string]string{"thinkingLevel": "low"}, &saved)
	if saved.RunnerId == nil || *saved.RunnerId != "local" {
		t.Fatalf("thinking level moved the pinned Session: %+v", saved)
	}

	// Clearing an explicit Local CLI model makes the Session follow the Bot's Machine model.
	program := filepath.Join(t.TempDir(), "fixture-cli")
	if err := os.WriteFile(program, []byte(acpSessionCLI), 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, "/api/settings/providers/local-cli", map[string]string{"api": "acp", "command": program}, nil)
	d.must(t, http.MethodPatch, pinnedPath+"/settings", map[string]string{"provider": "local-cli", "modelId": "default"}, nil)
	d.must(t, http.MethodPut, pinnedPath+"/project", map[string]string{"cwd": t.TempDir()}, nil)
	d.send(t, pinned, "Local CLI turn")
	w := d.watch(t, pinned)
	w.until(t, "explicit Local CLI reply", answered("new: Local CLI turn"))
	d.waitSettled(t, pinned)
	saved = api.Session{}
	d.must(t, http.MethodPatch, pinnedPath+"/settings", map[string]string{"provider": "", "modelId": ""}, &saved)
	if saved.RunnerId != nil || saved.Cwd != "" || saved.Settings.ModelID != "" {
		t.Fatalf("Session did not follow the Bot: %+v", saved)
	}
	d.send(t, pinned, "Follow the Machine model")
	w.until(t, "inherited ACP model reply", answeredWith("Follow the Machine model"))
}

func TestUserCannotSendAcpInputOnSSH(t *testing.T) {
	t.Parallel()
	d, _ := machineACP(t)
	// Given a Session that uses SSH instead of Local or an Outbound Machine.
	var ssh apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "SSH", "kind": "ssh", "config": map[string]string{"host": "remote.invalid", "user": "dev"},
	}, &ssh, http.StatusCreated)
	id := newMachineACPSession(t, d, "", "")
	path := fmt.Sprintf("/api/bots/default/sessions/%d/runner", id)
	assertACPRequestError(t, d, http.MethodPut, path, map[string]string{"runnerId": ssh.ID},
		http.StatusForbidden, "Selected Runner: SSH")
	assertACPRequestError(t, d, http.MethodPut, acpSettingsPath, map[string]string{
		"api": "acp", "command": "fixture-cli", "runnerId": ssh.ID,
	}, http.StatusBadRequest, "ACP is not supported on this Runner")
}

func TestUserKeepsAnAcpProviderOnItsMachine(t *testing.T) {
	t.Parallel()
	d, m := machineACP(t)
	input := machineACPInput(t, m)
	input["runnerId"] = "local"
	assertACPRequestError(t, d, http.MethodPut, acpSettingsPath, input,
		http.StatusConflict, "add a new CLI provider")
	assertACPRequestError(t, d, http.MethodDelete, "/api/settings/runners/"+m.envID, nil,
		http.StatusConflict, "remove the CLI providers")
}

func TestUserCannotSendAcpModeMissingOnTheSessionRunner(t *testing.T) {
	t.Parallel()
	// Given a Machine CLI that has no mode option in this project.
	d, m := machineACP(t)
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "acp-default-only"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id := newMachineACPSession(t, d, m.envID, project)
	path := fmt.Sprintf("/api/bots/default/sessions/%d/settings", id)
	d.must(t, http.MethodPatch, path, map[string]string{"acpMode": "auto"}, nil)
	// The selected mode must be available before Dex sends the prompt.
	waitACPFailure(t, d, d.send(t, id, "blocked"), `ACP option is not available: mode "auto"`)
	if _, err := os.Stat(filepath.Join(project, "acp-prompts")); !os.IsNotExist(err) {
		t.Fatalf("unexpected Machine prompt: %v", err)
	}
}

func TestUserSeesOfflineAcpRunnerOnFirstTurn(t *testing.T) {
	t.Parallel()
	d, m := machineACP(t)
	id := newMachineACPSession(t, d, m.envID, "")
	m.disconnect()
	m.waitOnline(d, false)
	waitACPFailure(t, d, d.send(t, id, "offline"), "Runner is offline")
}

func TestUserMustUpdateAnOldAgentToUseAcp(t *testing.T) {
	t.Parallel()
	d, m := machineACP(t)
	id := newMachineACPSession(t, d, m.envID, "")
	m.disconnect()
	m.waitOnline(d, false)
	ws, err := m.dial(d, m.token)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()
	// An old agent sends Ready without the spawn capability.
	if err := ws.Write(t.Context(), websocket.MessageText, []byte(`{"jsonrpc":"2.0","method":"ready","params":{}}`)); err != nil {
		t.Fatal(err)
	}
	m.waitOnline(d, true)
	waitACPFailure(t, d, d.send(t, id, "old agent"), "Update dex-agent on Laptop to use ACP")
}

func TestUserUpdatesAnAgentThatCannotPassAcpArguments(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	m := enrollMachine(t, d)
	m.connect(d)
	input := machineACPInput(t, m)
	copilot := filepath.Join(m.state, "copilot")
	input["command"] = copilot
	fixture := strings.Replace(acpSessionCLI, `[ "$*" = acp ]`, `[ "$*" = --acp ]`, 1)
	if err := os.WriteFile(copilot, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	saveMachineACP(t, d, m, input)
	project := t.TempDir()
	id := newMachineACPSession(t, d, m.envID, project)
	m.disconnect()
	m.waitOnline(d, false)
	probe, err := os.MkdirTemp(t.TempDir(), "dex-acp-probe-")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := m.dial(d, m.token)
	if err != nil {
		t.Fatal(err)
	}
	// Given an agent that supports spawn but cannot set its arguments.
	spawned := make(chan struct{}, 2)
	handler := jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, r *jsonrpc2.Request) (any, error) {
		switch r.Method {
		case outbound.MethodTempDir:
			return outbound.PathResult{Path: probe}, nil
		case outbound.MethodCanonical:
			if strings.Contains(string(*r.Params), probe) {
				return outbound.PathResult{Path: probe}, nil
			}
			return outbound.PathResult{Path: project}, nil
		case outbound.MethodStat:
			return env.FileInfo{Kind: env.FileKindDirectory}, nil
		case outbound.MethodMakeDir, outbound.MethodRemove:
			return struct{}{}, nil
		case outbound.MethodSpawn:
			spawned <- struct{}{}
		}
		return nil, errors.New("unexpected legacy agent request")
	})
	conn := jsonrpc2.NewConn(t.Context(), outbound.NewStream(t.Context(), ws), handler)
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Notify(t.Context(), outbound.MethodReady, outbound.Ready{
		AcpHostKey: "legacy-agent", Workspace: project, Capabilities: []string{outbound.MethodSpawn},
	}); err != nil {
		t.Fatal(err)
	}
	m.waitOnline(d, true)
	const upgrade = "Update dex-agent on Laptop to use ACP"
	// The new preset needs --acp even though the user entered no arguments.
	assertACPRequestError(t, d, http.MethodPost, "/api/settings/provider-models", map[string]string{
		"api": "acp", "command": copilot, "runnerId": m.envID,
	}, http.StatusBadRequest, upgrade)
	// The same check applies when the saved Session uses this Machine for its turn.
	waitACPFailure(t, d, d.send(t, id, "old agent"), upgrade)
	// Explicit arguments also require the capability for an otherwise compatible CLI.
	assertACPRequestError(t, d, http.MethodPost, "/api/settings/provider-models", map[string]string{
		"api": "acp", "command": "fixture-cli", "args": "--stdio", "runnerId": m.envID,
	}, http.StatusBadRequest, upgrade)
	select {
	case <-spawned:
		t.Fatal("Dex sent spawn to the old agent")
	default:
	}
}

func TestUserRebuildsAcpOnAChangedHost(t *testing.T) {
	t.Parallel()
	d, m := machineACP(t)
	id := newMachineACPSession(t, d, m.envID, "")
	d.send(t, id, "first")
	d.watch(t, id).until(t, "first answer", answered("new: first"))
	m.disconnect()
	m.waitOnline(d, false)

	connectACPAgent(t, d, m, "changed-host", "")
	d.send(t, id, "changed host")
	d.watch(t, id).until(t, "new CLI session on the changed host", answered("new: Context from earlier in this Dex session:\nUser: first\nAssistant: new: first\n\nUser message:\nchanged host"))
	assertAcpReplaced(t, m.botWorkspace("default"), "first", "changed host")
}

func TestUserCannotStartAcpWhileThePreviousProcessGroupRuns(t *testing.T) {
	t.Parallel()
	// Given a Session with a saved group that outlived its agent.
	d, m := machineACP(t)
	id := newMachineACPSession(t, d, m.envID, "")
	d.send(t, id, "first")
	d.watch(t, id).until(t, "first answer", answered("new: first"))
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "read -r release && test \"$release\" = release")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	defer func() {
		if cmd.ProcessState == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}()
	q := sqlc.New(sessionDB(t, d))
	rows, err := q.SetAcpProcessGroup(t.Context(), sqlc.SetAcpProcessGroupParams{SessionID: id, NextGroup: int64(pgid)})
	if err != nil || rows != 1 {
		t.Fatalf("save leftover process group: %d rows, %v", rows, err)
	}

	// A project change needs a replacement, but the old host still has a live group.
	d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": t.TempDir()}, nil)
	waitACPFailure(t, d, d.send(t, id, "blocked"), "The previous ACP process has not exited. Check the project and the original process before sending a new message.")
	if _, err := fmt.Fprintln(stdin, "release"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("leftover group did not exit on its own: %v", err)
	}
	binding, err := q.GetAcpBinding(t.Context(), id)
	if err != nil || binding.ProcessGroup != int64(pgid) {
		t.Fatalf("saved group after blocked turn: %d, %v", binding.ProcessGroup, err)
	}
	log, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "acp-prompts"))
	if err != nil || string(log) != "first\n" {
		t.Fatalf("Machine workspace prompts: %q, %v", log, err)
	}
	d.send(t, id, "after exit")
	d.watch(t, id).until(t, "replaced after group exit", answeredWith("Assistant: new: first"))
}
