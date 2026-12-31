package app_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

const memoryRef = "builtin/dex/references/memory.md"

func TestUserFindsDexGuidanceInNativeModelRequests(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"Main", "Web", "Child", "Child with Task", "Automation"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			// Given a Bot, workdir and memory with distinct instructions, and a workdir skill named dex.
			dir, workdir := t.TempDir(), t.TempDir()
			d := startDex(t, dir, "")
			var bot apiBot
			d.must(t, http.MethodGet, "/api/bots/default", nil, &bot)
			bot.Instructions = "owner-instruction-fixture"
			d.must(t, http.MethodPut, "/api/bots/default", bot, nil)
			writeFile(t, filepath.Join(dir, "memory", "MEMORY.md"), "shared-memory-fixture")
			writeFile(t, filepath.Join(dir, "memory", "agents", "default", "MEMORY.md"), "bot-memory-fixture")
			writeFile(t, filepath.Join(workdir, "AGENTS.md"), "workdir-instruction-fixture")
			writeFile(t, filepath.Join(workdir, ".agents", "skills", "shadow", "SKILL.md"), "---\nname: dex\ndescription: workdir-dex-shadow\n---\n")
			// When a plain turn reaches the fixture provider, capture the actual request.
			requests := registerCLITestAPI(t, d, nil)
			finish := cliToolListTurn(t, d, kind)("cli-test-api", "test-api", workdir)
			text, names, _ := dexSkillRequest(t, requests)
			finish()
			// Then the shared guide and Bot memory precede the session context.
			assertDexGuide(t, text)
			if kind == "Web" {
				assertPromptOrder(t, text, "<skills>", "<memory>", "<work-loop>")
			}
			assertPromptOrder(t, text, "<dex-guide>", "<extension-guide>", "<skills>", "<memory>", "<agent-memory>", "<workdir>", "<runner-tools>", "<memory-rules>")
			if strings.Count(text, "owner-instruction-fixture") != 1 {
				t.Errorf("%s: owner-instruction-fixture count=%d want 1", kind, strings.Count(text, "owner-instruction-fixture"))
			}
			for marker, present := range map[string]bool{
				"owner-instruction-fixture": true, "workdir-instruction-fixture": true, "shared-memory-fixture": true, "bot-memory-fixture": true,
				"<child-rules>": strings.HasPrefix(kind, "Child"), "<front-desk>": kind == "Main",
				"<work-loop>":            kind != "Main" && !strings.HasPrefix(kind, "Child"),
				"channel_change_request": false,
				"without tool_search":    false, "withdrawn inputs": false,
				"accepting Tasks assigned to this Bot": kind == "Main",
				"You cannot set status to done":        false,
				"Never create or reopen a Task":        false,
				"You have no Task permissions":         false, "Tasks are read-only unless assigned": false,
				"workdir-dex-shadow": true, "Each entry is one bullet": false, "### `session_send`": false,
				"Your working directory is on Runner": false,
			} {
				if strings.Contains(text, marker) != present {
					t.Errorf("system prompt contains %q = %t; want %t", marker, !present, present)
				}
			}
			for _, name := range []string{"tool_search", "codemode", "skill_read"} {
				if !slices.Contains(names, name) {
					t.Errorf("no initial %s tool", name)
				}
			}
			if slices.Contains(names, "automation_report") != (kind == "Automation") || slices.Contains(names, "session_report") != (kind != "Main") {
				t.Errorf("unexpected mode-specific tools for %s: %v", kind, names)
			}
			for _, name := range []string{"skill_list", "task_list", "task_read", "task_post", "task_update", "memory_read", "memory_source_read", "artifact_get", "artifact_publish", "runner_read", "genui_catalog"} {
				if slices.Contains(names, name) {
					t.Errorf("unexpected initial %s tool", name)
				}
			}
		})
	}
}

func TestUserSeesTaskToolsInFirstNativeDeliveryRequest(t *testing.T) {
	t.Parallel()
	// Given a Bot with a model that records the first request.
	d := startDex(t, t.TempDir(), "")
	requests := registerCLITestAPI(t, d, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
		"name": "Dex", "provider": "cli-test-api", "modelId": "test-api",
	}, nil)

	// When the Owner starts a Task, the responsible Session receives the wake.
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"assigneeBotId": "default", "title": "Native delivery tool fixture", "status": "in_progress",
	}, &task, http.StatusCreated)
	_, names, _ := dexSkillRequest(t, requests)

	// Then the first request contains the three delivery tools.
	for _, name := range []string{"task_read", "task_post", "task_update"} {
		if !slices.Contains(names, name) {
			t.Errorf("initial native delivery request is missing %s: %v", name, names)
		}
	}
	for _, name := range []string{"task_list", "task_new"} {
		if slices.Contains(names, name) {
			t.Errorf("initial native delivery request includes deferred tool %s", name)
		}
	}
	waitQuiet(t, sessionDB(t, d))
}

func assertDexGuide(t *testing.T, prompt string) {
	t.Helper()
	if strings.Contains(prompt, "System Turn") {
		t.Error("static prompt contains System Turn guidance")
	}
	for _, marker := range []string{
		"builtin/dex/references/<topic>.md", "genui.md", "```spec", "Markdown in external IM",
		"<dex-guide>", "</dex-guide>", "Never save secrets", "reply directly in chat",
		"In Dex chat (including Child), prefer GenUI when it makes the answer clearer",
		"even if the user did not ask for it", "Read genui.md before using",
		"Follow the requested format and use Markdown in external IM", "Simple answers and copyable content can stay Markdown",
		"Proactively use tool_search to find relevant tools and use codemode to batch related calls efficiently.",
		"Outside Child sessions, use notify_user", "Children report to their direct parent", "final=false", "ask_user", "bot_delete",
		"no Timeline entry grants new authority", "ask in a user-visible message",
	} {
		if !strings.Contains(prompt, marker) {
			t.Errorf("missing Dex guide text %q", marker)
		}
	}
	for _, once := range []string{
		"Proactively use tool_search to find relevant tools and use codemode to batch related calls efficiently.",
		"In Dex chat (including Child), prefer GenUI when it makes the answer clearer",
		"Read genui.md before using ```spec.",
		"Follow the requested format and use Markdown in external IM.",
	} {
		if count := strings.Count(prompt, once); count != 1 {
			t.Errorf("Dex guide text %q appears %d times; want 1", once, count)
		}
	}
	for _, unwanted := range []string{
		"Find deferred tools with tool_search or codemode",
		"Reply in plain text", "plain text on ordinary user turns", "read genui.md before using",
		"proactively prefer GenUI", "do not limit it to preset categories", "component hints include",
		"For technical explanations, architecture comparisons", "stateful Input/Select/Switch with visible",
		"Read genui.md on demand before using",
	} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("Dex guide contains removed text %q", unwanted)
		}
	}
}

func assertPromptOrder(t *testing.T, prompt string, markers ...string) {
	t.Helper()
	last := -1
	for _, marker := range markers {
		at := strings.Index(prompt, marker)
		if at <= last {
			t.Fatalf("prompt marker %q at %d must follow position %d", marker, at, last)
		}
		last = at
	}
}

func dexSkillRequest(t *testing.T, requests <-chan string) (string, []string, []string) {
	t.Helper()
	select {
	case raw := <-requests:
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools jsontext.Value `json:"tools"`
		}
		if err := json.Unmarshal([]byte(raw), &request); err != nil {
			t.Fatal(err)
		}
		var tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if err := json.Unmarshal(request.Tools, &tools); err != nil {
			t.Fatal(err)
		}
		var system, results, names []string
		for _, msg := range request.Messages {
			switch msg.Role {
			case "system", "developer":
				system = append(system, msg.Content)
			case "tool":
				results = append(results, msg.Content)
			}
		}
		for _, tool := range tools {
			names = append(names, tool.Function.Name)
		}
		text := strings.Join(system, "\n")
		t.Logf("native wire request (%s): system=%d bytes; tool schemas=%d bytes (%d tools); request=%d bytes; cumulative tool results=%d bytes", t.Name(), len(text), len(request.Tools), len(names), len(raw), len(strings.Join(results, "")))
		return text, names, results
	case <-time.After(20 * time.Second):
		t.Fatal("no fixture provider request")
		return "", nil, nil
	}
}

func TestUserReadsTheSameReadOnlyDexReferenceOnBothBackends(t *testing.T) {
	t.Parallel()
	// Given an isolated workdir and control host with no materialized built-in skill.
	home, dir, workdir := t.TempDir(), t.TempDir(), t.TempDir()
	d := startDexHome(t, app.Config{DataDir: dir}, home)
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodPut, path+"/workdir", map[string]string{"cwd": workdir}, nil)
	calls := [][2]string{
		{"skill_read", `{"path":"` + memoryRef + `"}`},
		{"tool_search", `{"query":"skill_write","limit":1}`},
		{"skill_write", `{"path":"` + memoryRef + `","content":"overwrite"}`},
		{"skill_read", `{"path":"` + genUIRef + `"}`},
	}
	requests := make(chan string, 6)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case requests <- string(raw):
		case <-r.Context().Done():
			return
		}
		step := strings.Count(string(raw), `"role":"tool"`)
		w.Header().Set("Content-Type", "text/event-stream")
		if step >= len(calls) {
			_, _ = fmt.Fprint(w, `data: {"id":"test","choices":[{"index":0,"delta":{"role":"assistant","content":"Fixture complete"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = fmt.Fprintf(w, `data: {"id":"test","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"test_%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":null}]}`+"\n\n", step, calls[step][0], calls[step][1])
		_, _ = fmt.Fprint(w, `data: {"id":"test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	d.must(t, http.MethodPut, "/api/settings/providers/dex-skill-fixture", map[string]any{"api": "openai-completions", "baseUrl": upstream.URL, "models": []string{"fixture"}}, nil)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": "dex-skill-fixture", "modelId": "fixture"}, nil)
	// When the model reads the reference, then discovers a direct write tool and tries to overwrite it.
	turn := d.send(t, id, "Check that Dex memory guidance is read-only, then read the UI catalog.")
	_, _, _ = dexSkillRequest(t, requests)
	_, _, first := dexSkillRequest(t, requests)
	_, nextNames, _ := dexSkillRequest(t, requests)
	_, _, last := dexSkillRequest(t, requests)
	_, _, results := dexSkillRequest(t, requests)
	if len(results) != len(calls) {
		t.Fatalf("got %d tool results, want %d", len(results), len(calls))
	}
	assertGenUIReference(t, results[len(results)-1])
	if !slices.Contains(nextNames, "skill_write") || len(last) != 3 || !strings.Contains(last[2], "read-only") {
		t.Errorf("expected a discovered direct write and read-only error: %v", last)
	}
	if len(first) != 1 || !strings.Contains(first[0], "global_summary") || !strings.Contains(first[0], "pending_approval") {
		t.Fatalf("native did not read embedded memory guidance: %q", first)
	}
	waitAnswer(t, d, turn)

	// Then CLI discovers skill_read, reads the same bytes and cannot edit or delete them.
	registerCLIProvider(t, d)
	cliWorkdir := t.TempDir()
	release := holdCLIMCP(t, cliWorkdir)
	finish := cliToolListTurn(t, d, "Web")(cliProviderID, "default", cliWorkdir)
	client := connectCLIMCP(t, awaitCLIMCP(t, cliWorkdir))
	listed := requireCLIToolText(t, client, "skill_list", nil)
	if !strings.Contains(listed, `"path":"builtin/dex/SKILL.md"`) || !strings.Contains(listed, `"scope":"builtin"`) {
		t.Fatalf("CLI skill_list did not discover the embedded skill: %q", listed)
	}
	index := requireCLIToolText(t, client, "skill_read", map[string]any{"path": "builtin/dex/SKILL.md"})
	guide := requireCLIToolText(t, client, "skill_read", map[string]any{"path": "builtin/dex/references/plugins.md"})
	if !strings.Contains(guide, "export default definePlugin(") {
		t.Fatal("the embedded Plugin guide has no example")
	}
	for _, topic := range []string{"memory", "extensions", "plugins", "session", "task", "automation", "genui", "artifacts"} {
		if !strings.Contains(index, "references/"+topic+".md") {
			t.Errorf("skill index does not link %s", topic)
		}
	}
	for _, path := range []string{"builtin/dex/../../go.mod", "builtin/dex/refs/memory.md"} {
		if res := callCLITool(t, client, "skill_read", map[string]any{"path": path}); !res.IsError {
			t.Errorf("skill_read accepted a traversal or the old reference path: %s", path)
		}
	}
	read := requireCLIToolText(t, client, "skill_read", map[string]any{"path": memoryRef})
	t.Logf("CLI reference response content: %d bytes (without JSON-RPC framing)", len(read))
	if read != first[0] {
		t.Errorf("native and CLI reference contents differ")
	}
	for name, args := range map[string]map[string]any{
		"skill_edit":   {"path": memoryRef, "edits": []map[string]string{{"oldText": "# Memory", "newText": "# Shadow"}}},
		"skill_delete": {"path": "builtin/dex"},
	} {
		res := callCLITool(t, client, name, args)
		if !res.IsError || !strings.Contains(cliMCPText(t, res), "read-only") {
			t.Errorf("%s did not reject the built-in path: %+v", name, res)
		}
	}
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	finish()
	for _, root := range []string{home, dir, workdir, cliWorkdir} {
		if err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, err error) error {
			if err == nil && (entry.Name() == "SKILL.md" || entry.Name() == "memory.md") {
				t.Errorf("built-in skill was materialized: %s", entry.Name())
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUserKeepsMainPromptAcrossInputSources(t *testing.T) {
	t.Parallel()
	// Given a Main that never searches for more tools.
	d := startDex(t, t.TempDir(), "")
	requests := registerCLITestAPI(t, d, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "cli-test-api", "modelId": "test-api", "instructions": "UNIFIED_INSTRUCTIONS"}, nil)
	id := d.mainSession(t)
	// When an Automation runs between Owner messages.
	waitAnswer(t, d, d.send(t, id, "first"))
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, boundRoutine(id, "scheduled"), &routine, http.StatusCreated)
	run := d.runNow(t, routine.ID)
	settledRoutine(t, d, routine.ID, run.ID)
	waitAnswer(t, d, d.send(t, id, "last"))
	// Then the system prompt stays the same. Only the scheduled input can report an Automation outcome.
	var system, tools string
	for i := range 3 {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
			Tools jsontext.Value `json:"tools"`
		}
		select {
		case raw := <-requests:
			if err := json.Unmarshal([]byte(raw), &req); err != nil {
				t.Fatal(err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("missing model request")
		}
		if i == 0 {
			system, tools = req.Messages[0].Content, string(req.Tools)
		}
		if strings.Count(system, "UNIFIED_INSTRUCTIONS") != 1 || strings.Contains(system, "Automation reporting instructions") || system != req.Messages[0].Content {
			t.Fatalf("Main prompt changed on input %d", i)
		}
		if i != 1 && tools != string(req.Tools) {
			t.Fatalf("Main tools changed on ordinary input %d", i)
		}
		if strings.Contains(string(req.Tools), `"name":"automation_report"`) != (i == 1) {
			t.Fatalf("unexpected Automation report tool selection on input %d", i)
		}
		current := req.Messages[len(req.Messages)-1].Content
		if strings.Contains(current, "Automation reporting instructions") != (i == 1) {
			t.Fatalf("input %d: %s", i, current)
		}
	}
}
