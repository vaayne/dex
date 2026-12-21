package app_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const cliProviderID = "fixture-cli"

func TestUserRetriesOARAfterSessionCreationFails(t *testing.T) {
	t.Parallel()
	// Given a Codex app-server that fails to open its thread until the project is ready.
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "fake-codex-behavior.json"), `{"failThreadStartIfMissing":"ready"}`)
	id := newMachineCLISession(t, d, "", project)
	// When the first turn fails, the user can fix the CLI and try again.
	waitCLIFailure(t, d, d.send(t, id, "first"), "OAR run failed: offline")
	writeFile(t, filepath.Join(project, "ready"), "")
	// Then the same Dex Session accepts a new turn.
	d.send(t, id, "retry")
	d.watch(t, id).until(t, "retry reply", answeredWith("new: Context from earlier"))
}

func TestUserContinuesOARWithEffectiveHistory(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*dex, string) {
		t.Helper()
		d := startDex(t, t.TempDir(), "")
		registerCLIProvider(t, d)
		return d, t.TempDir()
	}
	t.Run("resume", func(t *testing.T) {
		t.Parallel()
		d, project := setup(t)
		id := newMachineCLISession(t, d, "", project)
		d.send(t, id, "old-input")
		d.waitSettled(t, id)
		before := readCLIBinding(t, d, id)
		d.send(t, id, "current-input")
		d.waitSettled(t, id)

		after := readCLIBinding(t, d, id)
		if after.ExternalID != before.ExternalID {
			t.Fatalf("session changed on resume: %q -> %q", before.ExternalID.String, after.ExternalID.String)
		}
		prompt := waitTaskFile(t, filepath.Join(project, "cli-prompts"))
		if strings.Count(prompt, "current-input") != 1 || strings.Contains(prompt, "new: old-input") {
			t.Fatalf("resume received a handoff for its own history: %q", prompt)
		}
	})
	t.Run("model", func(t *testing.T) {
		t.Parallel()
		d, project := setup(t)
		id := newMachineCLISession(t, d, "", project)
		d.send(t, id, "old-input")
		d.waitSettled(t, id)
		d.must(t, http.MethodPatch, sessionPath(id, "settings"), map[string]string{"modelId": "model-a"}, nil)
		d.send(t, id, "current-input")
		d.waitSettled(t, id)
		prompt, _ := os.ReadFile(filepath.Join(project, "cli-prompts"))
		if strings.Count(string(prompt), "current-input") != 1 || !strings.Contains(string(prompt), "new: old-input") {
			t.Fatalf("model change did not hand off history: %q", prompt)
		}
	})
	t.Run("resume refused", func(t *testing.T) {
		t.Parallel()
		d, project := setup(t)
		id := newMachineCLISession(t, d, "", project)
		d.send(t, id, "old-input")
		d.waitSettled(t, id)
		before := readCLIBinding(t, d, id)
		writeFile(t, filepath.Join(project, "fake-codex-behavior.json"), `{"resumeFailure":"missing session"}`)
		request := d.send(t, id, "current-input")
		d.watch(t, id).until(t, "fresh session reply", answeredWith("new: Context from earlier"))
		d.waitSettled(t, id)
		r, err := sqlc.New(sessionDB(t, d)).GetSubmission(t.Context(), request)
		after := readCLIBinding(t, d, id)
		if err != nil || r.Status != "done" || !strings.HasPrefix(r.Answer.String, "new: ") || after.ExternalID == before.ExternalID {
			t.Fatalf("resume refusal did not open a fresh session: %+v, %+v, %v", r, after, err)
		}
		prompt, _ := os.ReadFile(filepath.Join(project, "cli-prompts"))
		if strings.Count(string(prompt), "current-input") != 1 || !strings.Contains(string(prompt), "new: old-input") {
			t.Fatalf("fresh retry did not carry history: %q", prompt)
		}
	})
}

func TestUserRestartsWithoutReplayingOARPrompt(t *testing.T) {
	t.Parallel()
	// Given a prompt that reached the CLI but has no final result.
	dir, home, project := t.TempDir(), t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	registerCLIProvider(t, d)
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
	d = startDexHome(t, app.Config{DataDir: dir}, home)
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
	if err != nil || r.Status != "done" || !strings.HasPrefix(r.Answer.String, "new: ") || current.ExternalID == binding.ExternalID || current.ProcessGroup != 0 {
		t.Fatalf("restart: %+v, %+v, %v", r, current, err)
	}
	if log := waitTaskFile(t, filepath.Join(project, "cli-prompts")); strings.Count(log, "known answer") < 2 || strings.Count(log, "after restart") != 1 {
		t.Fatalf("handoff: %q", log)
	}
}

func TestUserStopsOARAndRevokesTheGrant(t *testing.T) {
	t.Parallel()
	// Given a running process with a live Dex tool grant.
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	holdCLIMCP(t, project)
	id := newMachineCLISession(t, d, "", project)
	d.send(t, id, "in progress")
	grant := awaitCLIMCP(t, project)
	if b := readCLIBinding(t, d, id); b.ProcessGroup == 0 {
		t.Fatal("missing process group")
	}
	// When the Owner stops the turn, the group and grant must expire.
	d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
	q := sqlc.New(sessionDB(t, d))
	eventually(t, "OAR cleanup", func() (bool, any) {
		b, err := q.GetCliBinding(t.Context(), id)
		return err == nil && b.ProcessGroup == 0 && !b.ExternalID.Valid && b.SeenInput == 0, b
	})
	grant.requireUnauthorized(t, grant.URL, http.MethodPost)
}

func TestUserKeepsMainInstructionsAcrossAutomation(t *testing.T) {
	t.Parallel()
	// Given a Main that can resume without changing its tool catalog.
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	project := t.TempDir()
	bot := apiBot{Name: "Dex", Provider: cliProviderID, ModelID: "default", Instructions: "shared-marker", MainInstructions: "main-marker", WorkInstructions: "work-marker"}
	d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
	id := d.mainSession(t)
	d.must(t, http.MethodPut, sessionPath(id, "project"), map[string]string{"cwd": project}, nil)
	read := func() (string, string) {
		t.Helper()
		prompt := waitTaskFile(t, filepath.Join(project, "cli-prompts"))
		system := waitTaskFile(t, filepath.Join(project, "cli-system"))
		if err := os.Remove(filepath.Join(project, "cli-prompts")); err != nil {
			t.Fatal(err)
		}
		return prompt, system
	}
	send := func(text string) (string, string) {
		t.Helper()
		d.send(t, id, text)
		d.waitSettled(t, id)
		return read()
	}
	// When an Automation runs between two Owner inputs.
	first, system := send("first")
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, boundRoutine(id, "scheduled"), &routine, http.StatusCreated)
	run := d.runNow(t, routine.ID)
	result := settledRoutine(t, d, routine.ID, run.ID)
	middle, _ := read()
	last, _ := send("last")
	// Then the same Main role applies and only the scheduled input has report guidance.
	if !strings.Contains(system, "shared-marker\n\nmain-marker") || strings.Contains(system, "work-marker") || !strings.Contains(system, "front desk") || !strings.Contains(system, engine.SystemTurnTrustBoundary) ||
		strings.Contains(first, "Automation reporting instructions") || !strings.Contains(middle, "Automation reporting instructions") || strings.TrimSpace(last) != "last" || result.Outcome != "failed" {
		t.Fatalf("first %q middle %q last %q system %q result %+v", first, middle, last, system, result)
	}
	if !strings.Contains(middle, "automation_report") || !strings.Contains(middle, "Do not ask questions") {
		t.Fatalf("missing automation limits: %s", middle)
	}
}
