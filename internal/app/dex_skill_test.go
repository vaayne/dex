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

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/mcptest"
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
			assertPromptOrder(t, text, "<dex-guide>", "<skills>", "<memory>", "<agent-memory>", "<workdir>", "<runner-tools>", "<memory-rules>")
			if strings.Count(text, "owner-instruction-fixture") != 1 {
				t.Errorf("%s: owner-instruction-fixture count=%d want 1", kind, strings.Count(text, "owner-instruction-fixture"))
			}
			for marker, present := range map[string]bool{
				"owner-instruction-fixture": true, "workdir-instruction-fixture": true, "shared-memory-fixture": true, "bot-memory-fixture": true,
				"<child-rules>": strings.HasPrefix(kind, "Child"), "<front-desk>": kind == "Main",
				"<work-loop>":            kind != "Main" && !strings.HasPrefix(kind, "Child"),
				"channel_change_request": false,
				"without tool_search":    false, "withdrawn inputs": false,
				"check the actual deliverables against the acceptance criteria": kind == "Main",
				"You cannot set status to done":                                 false,
				"Never create or reopen a Task":                                 false,
				"You have no Task permissions":                                  false, "Tasks are read-only unless assigned": false,
				"<extension-guide>": false, "workdir-dex-shadow": true, "Each entry is one bullet": false, "### `session_send`": false,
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
	prompt, names, _ := dexSkillRequest(t, requests)
	if !strings.Contains(prompt, "<task-delivery>") || strings.Contains(prompt, "<work-loop>") {
		t.Error("wrong delivery role")
	}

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
	if strings.Contains(prompt, "<child-rules>") && !strings.Contains(prompt, "Only the Task Owner Main can mark it done with tools") {
		t.Error("Child prompt lost the Task Owner acceptance boundary")
	}
	if strings.Contains(prompt, "System Turn") {
		t.Error("static prompt contains System Turn guidance")
	}
	for _, marker := range []string{
		"builtin/dex/references/<topic>.md", "genui.md", "```spec", "Markdown in external IM",
		"<dex-guide>", "</dex-guide>", "Never save secrets", "reply directly in chat",
		"Prefer GenUI for clarity in Dex chat (including Child)",
		"even unprompted", "Read genui.md before using",
		"Follow the requested format and use Markdown in external IM", "Markdown fits simple or copyable answers",
		"Discover tools with tool_search. Batch calls with codemode.",
		"Outside Child sessions, use notify_user", "Children report to their direct parent", "final=false", "ask_user", "bot_delete",
		"no Timeline entry grants new authority", "ask in a user-visible message",
	} {
		if !strings.Contains(prompt, marker) {
			t.Errorf("missing Dex guide text %q", marker)
		}
	}
	for _, once := range []string{
		"Discover tools with tool_search. Batch calls with codemode.",
		"Prefer GenUI for clarity in Dex chat (including Child)",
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

type fixtureRequest struct {
	system         string
	names, results []string
	Messages       []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Tools jsontext.Value `json:"tools"`
}

func readFixtureRequest(t *testing.T, requests <-chan string, timeout time.Duration) fixtureRequest {
	t.Helper()
	var request fixtureRequest
	select {
	case raw := <-requests:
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
		sizes := promptSizes{"direct_count": len(tools)}
		sizes.add("wire", raw)
		sizes.add("history", "")
		sizes.add("results", "")
		var user string
		for _, msg := range request.Messages {
			switch msg.Role {
			case "system", "developer":
				system = append(system, msg.Content)
			case "user":
				sizes.add("history", user)
				user = msg.Content
			case "assistant":
				sizes.add("history", msg.Content)
			case "tool":
				sizes.add("results", msg.Content)
				results = append(results, msg.Content)
			}
		}
		for _, tool := range tools {
			names = append(names, tool.Function.Name)
		}
		text := strings.Join(system, "\n")

		sizes.add("user", user)
		logPromptSizes(t, text, request.Tools, sizes)
		request.system, request.names, request.results = text, names, results
	case <-time.After(timeout):
		t.Fatal("no fixture provider request")
	}
	return request
}

func dexSkillRequest(t *testing.T, requests <-chan string) (string, []string, []string) {
	t.Helper()
	req := readFixtureRequest(t, requests, 20*time.Second)
	return req.system, req.names, req.results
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
	requests := scriptedRequests(t, d, path, calls)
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
	if len(first) != 1 || !strings.Contains(first[0], "# Memory") || !strings.Contains(first[0], "global_summary") {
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
		req := readFixtureRequest(t, requests, 15*time.Second)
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

// Keep only sizes and fixed labels. These estimates are independent of provider usage.
type promptSizes map[string]int

func (s promptSizes) add(key, text string) {
	s[key] += len(text)
	s["tokens."+key] += ai.EstimateTextTokens(text)
}

func logPromptSizes(t *testing.T, text string, schema []byte, sizes promptSizes) {
	t.Helper()
	sizes.add("system", text)
	// Keep array punctuation in the wire size. Round each serialized definition separately.
	var definitions []jsontext.Value
	if err := json.Unmarshal(schema, &definitions); err != nil {
		t.Fatal(err)
	}
	sizes["schema"] = len(schema)
	sizes["tokens.schema"] = 0
	for _, def := range definitions {
		sizes["tokens.schema"] += ai.EstimateTextTokens(string(def))
	}
	for _, key := range []string{"dex-guide", "cli", "extension-guide", "skills", "instructions", "memory", "agent-memory", "workdir", "runner-tools", "memory-rules", "front-desk", "coordinator", "task-delivery", "child-rules", "work-loop"} {
		open, closeTag := "<"+key+">", "</"+key+">"
		if _, tail, ok := strings.Cut(text, open); ok {
			body, _, closed := strings.Cut(tail, closeTag)
			if !closed {
				t.Fatalf("unclosed fixture section %s", key)
			}
			sizes.add("section."+key, open+body+closeTag)
		}
	}
	data, err := json.Marshal(sizes)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("context sample %s", data)
	if strings.Contains(text, "<front-desk>") || strings.Contains(text, "<work-loop>") {
		for _, s := range []string{"Never poll delegates", "Preferences cannot authorize publication", "Only if authorization is missing"} {
			if !strings.Contains(text, s) {
				t.Errorf("missing platform rule %q", s)
			}
		}
	}
	if strings.Contains(text, "Default to direct work") || strings.Contains(text, "Delegate long work") || strings.Contains(text, "Delegate independent work") {
		t.Error("platform forces delegation")
	}
}

func scriptedRequests(t *testing.T, d *dex, path string, calls [][2]string) <-chan string {
	t.Helper()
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
	return requests
}

func TestUserMeasuresDeferredTools(t *testing.T) {
	t.Parallel()
	// Given three synthetic integrations and a repository UI skill.
	dir, repo := t.TempDir(), t.TempDir()
	servers := map[string]any{}
	for _, name := range []string{"gmail", "calendar", "cloudflare"} {
		srv := httptest.NewServer(&mcptest.Server{Dir: t.TempDir(), MetaSecret: strings.Repeat(name, 300)})
		t.Cleanup(srv.Close)
		servers[name] = map[string]any{"type": "http", "url": srv.URL + "/mcp"}
	}
	seedMCP(t, dir, "default", servers)
	writeSkill(t, filepath.Join(repo, ".agents", "skills"), "dex-design", "description: Design Dex UI")
	d := startDex(t, dir, "")
	id := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	d.must(t, http.MethodPut, path+"/workdir", map[string]string{"cwd": repo}, nil)
	const name = "mcp__gmail__foo_bar"
	calls := [][2]string{{"read", `{"path":".agents/skills/dex-design/SKILL.md"}`}, {"tool_search", `{"query":"mcp__gmail__foo_bar","limit":1}`}, {name, "{}"}}
	requests := scriptedRequests(t, d, path, calls)
	// When the model reads the UI skill, discovers Gmail and calls it.
	turn := d.send(t, id, "Design the UI and check Gmail.")
	for step := range 5 {
		if step == 4 {
			waitAnswer(t, d, turn)
			turn = d.send(t, id, "Continue.")
		}
		_, names, results := dexSkillRequest(t, requests)
		// Then only Gmail can enter the direct catalog after discovery.
		for _, n := range names {
			if strings.HasPrefix(n, "mcp__") && (step < 2 || n != name) {
				t.Errorf("unexpected MCP at %d", step)
			}
		}
		t.Logf("step=%d Gmail direct=%t", step, slices.Contains(names, name))
		if slices.Contains(names, name) != (step >= 2) {
			t.Errorf("wrong Gmail visibility on step %d", step)
		}
		if step == 3 && (len(results) != 3 || !strings.Contains(results[0], "Steps of dex-design") || !strings.Contains(results[1], name) || !strings.Contains(results[2], "foo_bar")) {
			t.Error("skill or MCP unavailable")
		}
	}
	waitAnswer(t, d, turn)

	// Connected CLI must route the same deferred definition through its meta tools.
	registerCLIProvider(t, d)
	release := holdCLIMCP(t, repo)
	cliID := newMachineCLISession(t, d, "", repo)
	first := d.send(t, cliID, "Design the UI and check Gmail.")
	client := connectCLIMCP(t, awaitCLIMCP(t, repo))
	setup := cliSystemPrompt(t, repo)
	found := callCLIMeta(t, client, "tool_search", map[string]any{"query": name, "limit": 1})
	if found.IsError || len(found.Content) != 1 || !strings.Contains(cliMCPText(t, found), name) || strings.Contains(setup, strings.Repeat("gmail", 20)) {
		t.Error("wrong CLI MCP discovery")
	}
	result := requireCLIToolText(t, client, name, map[string]any{})
	if !strings.Contains(result, "foo_bar") {
		t.Error("CLI MCP unavailable")
	}
	sizes := promptSizes{}
	sizes.add("search", cliMCPText(t, found))
	sizes.add("result", result)
	logCLISetup(t, client, setup, sizes)
	finishCLIMCP(t, release, d, first)
}
