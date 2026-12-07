package app_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"uuid"

	"github.com/MichaelKinsy/PiG/durable/env"
	"github.com/MichaelKinsy/PiG/durable/env/node"
	"github.com/coder/websocket"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/host/sysops"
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
	return map[string]string{"api": "acp", "command": program, "args": "acp", "runnerId": m.envID}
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
	input := map[string]string{"api": "acp", "command": cli.Command, "args": "acp", "runnerId": m.envID}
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

const fixtureACPIdleTimeout = "ACP idle deadline reached: Dex received no output line from the CLI for 2 seconds. Earlier work may have changed the project. Check the project before sending a new message."

func TestUserSeesAcpIdleTimeoutOnAMachineWithoutReplay(t *testing.T) {
	// Given a Machine CLI that accepts a prompt and waits until Dex asks it to cancel.
	logs := sysops.NewLogBuffer(300)
	old := slog.Default()
	slog.SetDefault(slog.New(sysops.TeeHandler(slog.DiscardHandler, logs)))
	t.Cleanup(func() { slog.SetDefault(old) })
	cfg := app.Config{DataDir: t.TempDir(), AcpTimeout: 2 * time.Second}
	d := startDexWith(t, cfg)
	m := enrollMachine(t, d)
	m.connect(d)
	input := machineACPInput(t, m)
	program := filepath.Join(m.state, "private-command")
	fixture := strings.NewReplacer(
		`[ "$*" = acp ]`, `[ "$*" = private-arg ]`,
		`session=fixture-$$`, `session=private-external-$$`,
		`"messageId":"user"`, `"messageId":"private-acceptance"`,
		"        hold-cancel)", `        hold-private-prompt)
          update '{"sessionUpdate":"agent_message_chunk","messageId":"private-reply-id","content":{"type":"text","text":"private-reply"}}'
          update '{"sessionUpdate":"tool_call","toolCallId":"private-tool-id","name":"private-tool-name","status":"private-status","rawInput":"private-input","rawOutput":"private-output"}'
          update '{"sessionUpdate":"private-event","stopReason":"private-reason"}'
          reply '{"jsonrpc":"2.0","id":999,"error":{"code":-32603,"message":"private-error"}}'
          reply 'private-stdout'`,
	).Replace(acpSessionCLI)
	if err := os.WriteFile(program, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	input["command"], input["args"] = program, "private-arg"
	saveMachineACP(t, d, m, input)
	project := t.TempDir()
	sessionID := newMachineACPSession(t, d, m.envID, project)

	// When the CLI acknowledges the idle cancellation, Dex reports a timeout, not a Stop.
	const id = "12345678-1234-7000-8000-123456789abc"
	const text = "hold-private-prompt"
	send := func(d *dex) {
		t.Helper()
		d.must(t, http.MethodPost, sessionPath(sessionID, "messages"), map[string]string{"id": id, "text": text}, nil, http.StatusAccepted)
	}
	send(d)
	waitTaskFile(t, filepath.Join(project, "acp-cancel"))
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "settled Machine ACP input", func() (bool, any) {
		sub, err := q.GetSubmission(t.Context(), id)
		return err == nil && sub.Status == "unanswered", sub
	})
	sub, err := q.GetSubmission(t.Context(), id)
	if err != nil || sub.Reason.String != fixtureACPIdleTimeout {
		t.Fatalf("Machine ACP input reason: %q, %v; want %q", sub.Reason.String, err, fixtureACPIdleTimeout)
	}
	r, err := q.GetAcpAttempt(t.Context(), id)
	if err != nil || !r.Failure.Valid || r.Failure.String != fixtureACPIdleTimeout {
		t.Fatalf("durable ACP failure: %q, %v", r.Failure.String, err)
	}
	w := d.watch(t, sessionID)
	w.until(t, "ACP timeout in the transcript", func(tr *transcript) bool {
		return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "error" && it.Reason == fixtureACPIdleTimeout
		})
	})
	w.cancel()

	// Before any explicit repeat, the trace shows one native attempt and no private data.
	digest := sha256.Sum256([]byte(id))
	correlation := fmt.Sprintf("request_hash=%x", digest[:16])
	var attempts []string
	for _, entry := range logs.Entries(0) {
		if entry.Message != "ACP turn" {
			continue
		}
		if strings.Contains(entry.Attrs, "private-") || strings.Contains(entry.Attrs, project) ||
			strings.Contains(entry.Attrs, id) || strings.Contains(entry.Attrs, acpProviderID) {
			t.Fatal("ACP trace contains private data")
		}
		if strings.Contains(entry.Attrs, correlation) {
			attempts = append(attempts, entry.Attrs)
		}
	}
	if len(attempts) != 1 || strings.Contains(attempts[0], "claim=reused") {
		t.Fatalf("expected one ACP attempt before explicit repeat: %v", attempts)
	}
	for _, field := range []string{"session=", "claim=claimed", "receipt=written", "start_confirmed=true",
		"protocol=2", "write_attempted=true", "write_completed=true", "v2_accepted=true", "terminal=v2_idle",
		"outcome=idle_timeout", "stop_reason=cancelled", "timeout_source=dex_stdout_idle", "idle_limit=2s",
		"exit_confirmed=true", "last_progress=tool_call", "last_progress_at=", "last_stdout_line_at="} {
		if !strings.Contains(attempts[0], field) {
			t.Fatalf("ACP timeout trace missing %q: %s", field, attempts[0])
		}
	}

	// Then the same request is not sent again, even after Dex restarts.
	send(d)
	d.waitSettled(t, sessionID)
	m.disconnect()
	d.stop()
	d = startDexWith(t, cfg)
	m.connect(d)
	eventually(t, "ACP catalog after restart", func() (bool, any) {
		models := d.models(t)
		return slices.Contains(models, acpProviderID+"/model-a"), models
	})
	send(d)

	// A new message can proceed. The wire log contains only the original and new prompts.
	d.send(t, sessionID, "after timeout")
	d.watch(t, sessionID).until(t, "new input after a timeout", answered("loaded: after timeout"))
	wire := awaitAcpInputs(t, project, 2)
	if len(wire) != 2 || wire[0].text != text || wire[1].text != "after timeout" {
		t.Fatalf("Machine ACP prompts: %+v", wire)
	}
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

	// When the Machine disconnects mid-turn, it kills the process and Dex never resends the input.
	interrupted := d.send(t, id, "hold-disconnect")
	pid := filepath.Join(workspace, "hold-disconnect.pid")
	waitTaskFile(t, pid)
	m.disconnect()
	m.waitOnline(d, false)
	waitTaskPIDGone(t, pid)
	waitACPFailure(t, d, interrupted, engine.AcpUnknownOutcome)
	offline := d.send(t, id, "offline input")
	waitACPFailure(t, d, offline, engine.AcpPreviousProcess)
	m.connect(d)
	d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": interrupted, "text": "hold-disconnect"}, nil, http.StatusAccepted)

	// Then the next input resumes the same CLI and adds the input Dex could not send.
	d.send(t, id, "after reconnect")
	w.until(t, "resumed reply", answered("loaded: Context from earlier in this Dex session:\nUser: offline input\n\nUser message:\nafter reconnect"))
	d.send(t, id, "one more")
	w.until(t, "missing input was sent only once", answered("loaded: one more"))
	log := awaitAcpInputs(t, workspace, 4)
	if len(log) != 4 || log[0].session != log[3].session || log[1].text != "hold-disconnect" {
		t.Fatalf("Machine workspace prompts: %+v", log)
	}
}

func TestUserRunsAcpOnItsMachineAndApiInTheSessionProject(t *testing.T) {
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
	// The CLI uses the Machine workspace, while the Session keeps its Local project.
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "local.txt"), "Local project")
	id := newMachineACPSession(t, d, "local", project)
	d.send(t, id, "Machine turn")
	d.watch(t, id).until(t, "Machine reply", answered("new: Machine turn"))
	log, err := os.ReadFile(filepath.Join(m.botWorkspace("default"), "acp-prompts"))
	if err != nil || string(log) != "Machine turn\n" {
		t.Fatalf("Machine prompts: %q, %v", log, err)
	}
	d.waitSettled(t, id)

	// A file goes to the Machine that runs the CLI, not to the Session's Runner.
	file := d.mustUpload(t, "note.txt", []byte("Machine file"))
	d.must(t, http.MethodPost, sessionPath(id, "messages"), api.MessageInput{
		Id: uuid.NewV7().String(), Text: "Read it", Attachments: new([]string{file.ID}),
	}, nil, http.StatusAccepted)
	staged := filepath.Join(m.botWorkspace("default"), file.Path)
	d.watch(t, id).until(t, "reply with the Machine path", answered("loaded: Read it\n\nAttached files:\n- "+staged))
	if data, err := os.ReadFile(staged); err != nil || string(data) != "Machine file" {
		t.Fatalf("file on the Machine: %q, %v", data, err)
	}
	d.waitSettled(t, id)

	// A file over the Machine limit fails and does not block the next message.
	large := d.mustUpload(t, "large.bin", make([]byte, outbound.MaxFileBytes+1))
	assertACPRequestError(t, d, http.MethodPost, sessionPath(id, "messages"), api.MessageInput{
		Id: uuid.NewV7().String(), Text: "Read it", Attachments: new([]string{large.ID}),
	}, http.StatusBadRequest, "large.bin is too large for a Machine (limit 16 MiB)")
	d.send(t, id, "Next turn")
	d.watch(t, id).until(t, "reply after the large file", answered("loaded: Next turn"))

	d.waitSettled(t, id)
	d.must(t, http.MethodPut, sessionPath(id, "runner"), map[string]string{"runnerId": m.envID}, nil, http.StatusConflict)
	var saved api.Session
	d.must(t, http.MethodPatch, sessionPath(id, "settings"), map[string]string{"provider": "faux", "modelId": "bash"}, &saved)
	if saved.RunnerId == nil || *saved.RunnerId != "local" || saved.Cwd != project {
		t.Fatalf("Session did not keep its Local project: %+v", saved)
	}
	if out := taskTurn(t, d, id, "cat local.txt"); out != "bash: Local project" {
		t.Fatalf("API tool output: %q", out)
	}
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

func TestQueuedAcpInputDoesNotUseAProviderFromAnotherRunner(t *testing.T) {
	t.Parallel()
	// Given a Local CLI turn is running and a follow-up is in the native inbox.
	d, m := machineACP(t)
	remote := machineACPInput(t, m)
	d.must(t, http.MethodDelete, acpSettingsPath, nil, nil)
	registerAcpProvider(t, d)
	project := t.TempDir()
	path := newAcpSession(t, d, project)
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	gate := filepath.Join(project, "acp-release")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release.Close()
	w := d.watch(t, c.Id)
	d.send(t, c.Id, "hold-first")
	waitTaskFile(t, filepath.Join(project, "hold-first.pid"))
	queued := d.send(t, c.Id, "choices")
	w.until(t, "native follow-up", queuedItem(queued))

	// When the owner adds the same provider ID again on a Machine.
	d.must(t, http.MethodDelete, acpSettingsPath, nil, nil)
	d.must(t, http.MethodPut, acpSettingsPath, remote, nil)
	if _, err := fmt.Fprintln(release, "release"); err != nil {
		t.Fatal(err)
	}

	// Then the follow-up does not run with the new provider's settings.
	waitACPFailure(t, d, queued, "Local ACP did not run this input.")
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
	d, m := machineACP(t)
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
	// Even a probe with no arguments needs the new spawn capability.
	assertACPRequestError(t, d, http.MethodPost, "/api/settings/provider-models", map[string]string{
		"api": "acp", "command": "fixture-cli", "runnerId": m.envID,
	}, http.StatusBadRequest, upgrade)
	waitACPFailure(t, d, d.send(t, id, "old agent"), upgrade)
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
