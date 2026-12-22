package app_test

import (
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const cliProviderID = "fixture-cli"

//go:embed testdata/dexoar.mjs
var dexoarFixtureScript string

func writeTestDexOAR(t *testing.T, src string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "dexoar-helper.mjs")
	if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestUserRetriesOARAfterSessionCreationFails(t *testing.T) {
	t.Parallel()
	// Given a dex-oar helper that fails session.open until ready exists.
	d := startDex(t, t.TempDir(), "")
	project := t.TempDir()
	readyJSON, _ := json.Marshal(filepath.Join(project, "ready"))
	script := writeTestDexOAR(t, `
import fs from "node:fs";
import readline from "node:readline";
const readyFile = `+string(readyJSON)+`;
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available" }, capabilities: {} }] });
      break;
    case "session.open":
      if (!fs.existsSync(readyFile)) {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "offline" } });
        return;
      }
      send({ jsonrpc: "2.0", id: req.id, result: { handleId: p.handleId, sessionId: "new", runtimeId: p.runtimeId, capabilities: { session: {}, methods: {} } } });
      break;
    case "session.input":
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "new", event: { kind: "text_delta", text: "connected" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: "new", event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    case "session.close":
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`)
	d.app.SetDexOARScript(script)
	d.must(t, http.MethodPut, cliSettingsPath, api.ProviderInput{
		Api: "oar", Args: new("demo"), Models: &[]string{"default"},
	}, nil)
	id := newMachineCLISession(t, d, "", project)
	// When the first turn fails, the user can fix the runtime and try again.
	waitCLIFailure(t, d, d.send(t, id, "first"), "OAR run failed: dex-oar rpc error -32000: offline")
	if err := os.WriteFile(filepath.Join(project, "ready"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Then the same Dex Session accepts a new turn.
	d.send(t, id, "retry")
	d.watch(t, id).until(t, "retry reply", answered("connected"))
}

func TestUserContinuesOARWithEffectiveHistory(t *testing.T) {
	t.Parallel()
	// Given a dex-oar helper that records every session open and prompt, including refused opens.
	for _, scenario := range []string{"resume", "model", "refused", "unknown", "unsupported", "invalid-id", "ambiguous", "automation", "slash", "parent"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			dataDir, homeDir := t.TempDir(), t.TempDir()
			d := startDexHome(t, app.Config{DataDir: dataDir}, homeDir)
			project := t.TempDir()
			saved := "saved"
			if scenario == "invalid-id" {
				saved = "-bad"
			}
			caps := "{}"
			current := "current-input"
			switch scenario {
			case "unsupported":
				caps = `{"refusedSessionOptions":{"resume":"unsupported"}}`
			case "slash", "automation", "parent":
				caps = `{"refusedSessionOptions":{"resume":"unsupported","appendSystemPrompt":"unsupported"}}`
				if scenario == "slash" {
					current = "/status"
				}
			}
			callsJSON, _ := json.Marshal(filepath.Join(project, "calls"))
			promptJSON, _ := json.Marshal(filepath.Join(project, "prompt"))
			savedJSON, _ := json.Marshal(saved)
			scenarioJSON, _ := json.Marshal(scenario)
			script := writeTestDexOAR(t, `
import fs from "node:fs";
import readline from "node:readline";
const caps = `+caps+`;
const callsFile = `+string(callsJSON)+`;
const promptFile = `+string(promptJSON)+`;
const savedId = `+string(savedJSON)+`;
const scenario = `+string(scenarioJSON)+`;
const sessions = new Map();
const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
const send = (obj) => process.stdout.write(JSON.stringify(obj) + "\n");
rl.on("line", (line) => {
  const req = JSON.parse(line);
  const p = req.params ?? {};
  switch (req.method) {
    case "runtime.installation":
      send({ jsonrpc: "2.0", id: req.id, result: [{ runtimeId: p.runtimeId, installation: { kind: "available" }, capabilities: caps }] });
      break;
    case "session.open": {
      const resume = p.resume || "new";
      fs.appendFileSync(callsFile, resume + "\n");
      if (resume === "saved" && scenario === "refused") {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "missing session", data: { name: "SessionNotFoundError" } } });
        return;
      }
      if (resume === "saved" && scenario === "ambiguous") {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "demo session did not open: broken additional output" } });
        return;
      }
      sessions.set(p.handleId, { sessionId: savedId });
      send({ jsonrpc: "2.0", id: req.id, result: { handleId: p.handleId, sessionId: savedId, runtimeId: p.runtimeId, capabilities: { session: {}, declared: caps, methods: {} } } });
      break;
    }
    case "session.input": {
      const s = sessions.get(p.handleId);
      fs.writeFileSync(promptFile, p.text ?? "");
      send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
      if (scenario === "unknown" && s.sessionId === "saved" && String(p.text ?? "").includes("uncertain")) {
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: s.sessionId, event: { kind: "turn_ended", outcome: { kind: "failed", reason: "disconnected" } } } });
        return;
      }
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: s.sessionId, event: { kind: "text_delta", text: "old-answer" } } });
      send({ jsonrpc: "2.0", method: "session.event", params: { handleId: p.handleId, sessionId: s.sessionId, event: { kind: "turn_ended", outcome: { kind: "completed" } } } });
      break;
    }
    case "session.close":
      sessions.delete(p.handleId);
      send({ jsonrpc: "2.0", id: req.id, result: { ok: true } });
      break;
  }
});
rl.on("close", () => process.exit(0));
`)
			d.app.SetDexOARScript(script)
			d.must(t, http.MethodPut, cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default", "other"}}, nil)
			if scenario == "parent" {
				parent := newParent(t, d)
				var child, ref childRef
				toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{"title": "Inspect", "cwd": project, "message": "/home/project inspect", "provider": cliProviderID, "modelId": "default"}), &child)
				waitDoneChildTurns(t, sessionDB(t, d), child.conversation(t), 1)
				first := waitTaskFile(t, filepath.Join(project, "prompt"))
				if !strings.Contains(first, "direct parent") || !strings.Contains(first, "Parent message:\n/home/project inspect") {
					t.Errorf("wrong delegation: %q", first)
				}
				toolJSON(t, callSessionTool(t, d, parent, "session_send", map[string]any{"id": child.ID, "message": "again"}), &ref)
				waitDoneChildTurns(t, sessionDB(t, d), child.conversation(t), 2)
				next := waitTaskFile(t, filepath.Join(project, "prompt"))
				if !strings.Contains(next, "Parent: /home/project inspect") || !strings.HasSuffix(next, "Parent message:\nagain") {
					t.Errorf("wrong parent history: %q", next)
				}
				return
			}
			id := newMachineCLISession(t, d, "", project)
			d.send(t, id, "old-input")
			d.waitSettled(t, id)
			// When the user sends another message, reuse only a valid session.
			want := "new\n"
			switch scenario {
			case "automation":
				var routine automationInfo
				d.must(t, http.MethodPost, routinesPath, boundRoutine(id, current), &routine, http.StatusCreated)
				run := d.runNow(t, routine.ID)
				settledRoutine(t, d, routine.ID, run.ID)
				prompt, _ := os.ReadFile(filepath.Join(project, "prompt"))
				if strings.Contains(string(prompt), "[User Message]") || !strings.Contains(string(prompt), "Automation input:\n"+current+"\n\nAutomation reporting instructions") {
					t.Errorf("wrong Automation input: %q", prompt)
				}
				want += "new\n"
			case "model":
				d.must(t, http.MethodPatch, fmt.Sprintf("/api/bots/default/sessions/%d/settings", id), map[string]string{"modelId": "other"}, nil)
			case "ambiguous":
				d.stop()
				d = startDexHome(t, app.Config{DataDir: dataDir, DexOARScript: script}, homeDir)
				waitCLIFailure(t, d, d.send(t, id, "uncertain"), "OAR run failed: dex-oar rpc error -32000: demo session did not open: broken additional output")
				want += "saved\n"
			case "unknown":
				d.stop()
				d = startDexHome(t, app.Config{DataDir: dataDir, DexOARScript: script}, homeDir)
				waitCLIFailure(t, d, d.send(t, id, "uncertain"), "OAR run failed: disconnected")
				want += "saved\n"
			case "refused":
				d.stop()
				d = startDexHome(t, app.Config{DataDir: dataDir, DexOARScript: script}, homeDir)
				want += "saved\n"
			}
			d.send(t, id, current)
			d.waitSettled(t, id)
			// Then a handoff carries the history and each prompt has one current input.
			// Warm dex-oar handle stays open across compatible turns without reopening.
			if scenario != "resume" {
				want += "new\n"
			}
			calls, _ := os.ReadFile(filepath.Join(project, "calls"))
			prompt, _ := os.ReadFile(filepath.Join(project, "prompt"))
			if scenario == "automation" {
				if string(calls) != want || !strings.Contains(string(prompt), "Automation: "+current+"\n") || !strings.HasSuffix(string(prompt), "User message:\n"+current) || strings.Contains(string(prompt), "Automation reporting instructions") {
					t.Fatalf("calls=%q, wrong handoff: %q", calls, prompt)
				}
				return
			}
			if scenario == "slash" && strings.Contains(string(prompt), "Bot Instructions]") {
				t.Fatalf("slash command received inline instructions: %q", prompt)
			}
			if string(calls) != want || strings.Count(string(prompt), current) != 1 || strings.Contains(string(prompt), "old-answer") != (scenario != "resume") {
				t.Fatalf("calls=%q want %q, prompt=%q", calls, want, prompt)
			}
		})
	}
}

func TestUserRestartsWithoutReplayingOARPrompt(t *testing.T) {
	t.Parallel()
	// Given a prompt that reached dex-oar but has no final result.
	dir, home, project := t.TempDir(), t.TempDir(), t.TempDir()
	script := writeTestDexOAR(t, dexoarFixtureScript)
	d := startDexHome(t, app.Config{DataDir: dir, DexOARScript: script}, home)
	d.must(t, http.MethodPut, "/api/settings/providers/"+cliProviderID, map[string]string{"api": "oar", "args": "demo"}, nil)
	id := newMachineCLISession(t, d, "", project)
	d.send(t, id, "known answer")
	d.watch(t, id).until(t, "first answer", answered("new: known answer"))
	d.waitSettled(t, id)
	binding := readCLIBinding(t, d, id)
	holdCLIMCP(t, project)
	request := d.send(t, id, "interrupted")
	awaitCLIMCP(t, project)
	// When Dex stops and opens the same workspace again.
	d.stop()
	if err := os.Remove(filepath.Join(project, "cli-capture-mcp")); err != nil {
		t.Fatal(err)
	}
	d = startDexHome(t, app.Config{DataDir: dir, DexOARScript: script}, home)
	q := sqlc.New(sessionDB(t, d))
	waitCLIFailure(t, d, request, engine.CLIUnknownOutcome)
	if attempt, err := q.GetCliAttempt(t.Context(), request); err != nil || attempt.Answer.Valid || attempt.Failure.Valid {
		t.Fatalf("unresolved claim: %+v %v", attempt, err)
	}
	// Then an identical request cannot replay the prompt. A new one uses Dex history.
	d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": request, "text": "interrupted"}, nil, http.StatusAccepted)
	d.waitSettled(t, id)
	if log := waitTaskFile(t, filepath.Join(project, "cli-prompts")); strings.Count(log, "interrupted") != 1 {
		t.Fatalf("replayed input: %q", log)
	}
	next := d.send(t, id, "after restart")
	d.waitSettled(t, id)
	r, err := q.GetSubmission(t.Context(), next)
	current := readCLIBinding(t, d, id)
	if err != nil || r.Status != "done" || !strings.HasPrefix(r.Answer.String, "new: ") || current.ExternalID == binding.ExternalID {
		t.Fatalf("restart: %+v, %+v, %v", r, current, err)
	}
	if log := waitTaskFile(t, filepath.Join(project, "cli-prompts")); strings.Count(log, "known answer") < 2 || strings.Count(log, "after restart") != 1 {
		t.Fatalf("handoff: %q", log)
	}
}

func TestUserStopsOARAndRevokesTheGrant(t *testing.T) {
	t.Parallel()
	// Given a running turn with a live Dex tool grant.
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	holdCLIMCP(t, project)
	id := newMachineCLISession(t, d, "", project)
	d.send(t, id, "in progress")
	grant := awaitCLIMCP(t, project)
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "OAR external ID", func() (bool, any) {
		b, err := q.GetCliBinding(t.Context(), id)
		return err == nil && b.ExternalID.Valid, b
	})
	// When the Owner stops the turn, the session binding and grant must clear.
	d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
	eventually(t, "OAR cleanup", func() (bool, any) {
		b, err := q.GetCliBinding(t.Context(), id)
		return err == nil && !b.ExternalID.Valid && b.SeenInput == 0, b
	})
	grant.requireUnauthorized(t, grant.URL, http.MethodPost)
}

func TestUserKeepsMainInstructionsAcrossAutomation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"legacy", "offline", "offline-inline"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Given a Main that can resume without changing its tool catalog.
			d := startDex(t, t.TempDir(), "")
			project := t.TempDir()
			caps := ""
			if mode != "offline" {
				caps = `"refusedSessionOptions":{"appendSystemPrompt":"unsupported"},`
			}
			if mode == "legacy" {
				caps += `"mcpTransports":["stdio"]`
			} else {
				caps += `"mcpTransports":[]`
			}
			src := strings.Replace(dexoarFixtureScript, `{ mcpTransports: ["stdio"] }`, "{"+caps+"}", 1)
			d.app.SetDexOARScript(writeTestDexOAR(t, src))
			d.must(t, http.MethodPut, cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default"}}, nil)
			bot := apiBot{Name: "Dex", Provider: cliProviderID, ModelID: "default", Instructions: "shared-marker", MainInstructions: "main-marker", WorkInstructions: "work-marker"}
			d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
			id := d.mainSession(t)
			d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": project}, nil)
			read := func() string {
				current := waitTaskFile(t, filepath.Join(project, "cli-prompts"))
				if err := os.Remove(filepath.Join(project, "cli-prompts")); err != nil {
					t.Fatal(err)
				}
				return current
			}
			send := func(text string) string { d.send(t, id, text); d.waitSettled(t, id); return read() }
			hash := func() string {
				t.Helper()
				binding, err := sqlc.New(sessionDB(t, d)).GetCliBinding(t.Context(), id)
				if err != nil || binding.InstructionsHash == "" {
					t.Fatalf("read saved instructions hash: %q, %v", binding.InstructionsHash, err)
				}
				return binding.InstructionsHash
			}
			// When an Automation runs between two Owner inputs.
			first := send("first")
			var initialHash string
			if mode == "legacy" {
				initialHash = hash()
			}
			var routine automationInfo
			d.must(t, http.MethodPost, routinesPath, boundRoutine(id, "scheduled"), &routine, http.StatusCreated)
			run := d.runNow(t, routine.ID)
			result := settledRoutine(t, d, routine.ID, run.ID)
			middle := read()
			if mode == "legacy" && hash() != initialHash {
				t.Fatal("Automation changed the saved instructions hash")
			}
			last := send("last")
			if mode == "legacy" && hash() != initialHash {
				t.Fatal("Owner input changed the saved instructions hash")
			}
			// Then the same Main role applies and only the scheduled input has report guidance.
			if mode == "offline" {
				first += cliSystemPrompt(t, project)
			}
			if !strings.Contains(first, "shared-marker\n\nmain-marker") || strings.Contains(first, "work-marker") || !strings.Contains(first, "front desk") || !strings.Contains(first, "Respect Stop until the Owner authorizes resumption.") || strings.Contains(first, "Automation reporting instructions") || !strings.Contains(middle, "Automation reporting instructions") || strings.Contains(middle, "Bot Instructions]") || strings.TrimSpace(last) != "last" || result.Outcome != "failed" {
				t.Fatalf("first %q middle %q last %q result %+v", first, middle, last, result)
			}
			if mode != "legacy" {
				childDir := t.TempDir()
				cliToolListTurn(t, d, "Child")(cliProviderID, "default", childDir)()
				child := waitTaskFile(t, filepath.Join(childDir, "cli-prompts"))
				if mode == "offline" {
					child += cliSystemPrompt(t, childDir)
				}
				if !strings.Contains(child, "direct parent") || !strings.Contains(child, "work-marker") || strings.Contains(child, "main-marker") {
					t.Errorf("offline child: %q", child)
				}
				for _, tool := range []string{"ask_user", "notify_user", "session_report", "automation_report", "artifact_publish", "skill_read", "task_update", "session_new"} {
					if strings.Contains(first+middle+child, tool) {
						t.Errorf("offline prompt asks for %s", tool)
					}
				}

				// Pin Main to the offline CLI while the delivery Session uses the Task tools.
				d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
				d.setModel(t, "echo")
				var task api.TaskSummary
				d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Check offline review", "assigneeBotId": "default", "status": "in_progress"}, &task, http.StatusCreated)
				waitQuiet(t, sessionDB(t, d))
				taskTool(t, d, *task.ResponsibleSessionId, "task_update", map[string]string{"id": task.Key, "status": "in_review", "result": "Verified offline case"})
				waitQuiet(t, sessionDB(t, d))
				wake := read()
				if !strings.Contains(wake, "System wake for Task "+task.Key+" (review)") || !strings.Contains(wake, "not new user authorization") || !strings.Contains(wake, "Verified offline case") || !strings.Contains(wake, "If Task tools are available") {
					t.Errorf("offline review: %q", wake)
				}
				return
			}
			if !strings.Contains(middle, "automation_report") || !strings.Contains(middle, "Do not ask questions") {
				t.Fatalf("missing automation limits: %s", middle)
			}
			// A slash command must not consume changed instructions.
			bot.MainInstructions = "new-main"
			d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
			if got := send("/status"); strings.TrimSpace(got) != "/status" {
				t.Fatal(got)
			}
			if got := send("next"); !strings.Contains(got, "[Updated Bot Instructions]") || !strings.Contains(got, "new-main") {
				t.Fatal(got)
			}
			updatedHash := hash()
			if updatedHash == initialHash {
				t.Fatal("editing Bot instructions did not change their hash")
			}
			if _, err := sessionDB(t, d).ExecContext(t.Context(), `INSERT INTO outbox_messages (id,event_id,bot_id,session_id,kind,peer,body,status,created_at,delivered_at) VALUES ('notice','notice','default',?,'proactive','telegram:fixture','Delivered marker','sent',1,1)`, id); err != nil {
				t.Fatal(err)
			}
			if got := send("after notice"); strings.TrimSpace(got) != "after notice" || hash() != updatedHash {
				t.Fatal(got)
			}
		})
	}
}
