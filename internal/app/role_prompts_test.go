package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/prompts"
)

func TestTaskDeliveryRoleRefreshOnContinue(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	requests := registerCLITestAPI(t, d, nil)
	d.setModel(t, "spawn")
	var task api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Retry failed delivery", "status": "in_progress"}, &task, 201)
	waitQuiet(t, conn)
	id := *task.ResponsibleSessionId
	failed := d.send(t, id, "not json")
	waitSettled(t, conn, failed)
	d.must(t, "PATCH", "/api/tasks/"+task.Key, map[string]string{"deliveryAction": "stop"}, nil)
	d.must(t, "PUT", "/api/bots/default", apiBot{Name: "Dex", Provider: "cli-test-api", ModelID: "test-api"}, nil)
	d.must(t, "POST", continuePath(id), map[string]string{"id": uuid.NewV7().String()}, nil, 202)
	system, _, _ := dexSkillRequest(t, requests)
	if strings.Contains(system, "<task-delivery>") || !strings.Contains(system, prompts.WorkRole()) {
		t.Error("Continue retained a stale delivery role")
	}
	waitQuiet(t, conn)
}

type syntheticPromptSample struct {
	Backend                  string   `json:"backend"`
	Role                     string   `json:"role"`
	RoleTags                 []string `json:"roleTags"`
	HasDefaultDirectWork     bool     `json:"hasDefaultDirectWork"`
	MemoryPolicyInInstr      bool     `json:"memoryPolicyInInstructions"`
	MemoryPolicyInMemRules   bool     `json:"memoryPolicyInMemoryRules"`
	BotInstructionsCount     int      `json:"botInstructionsCount"`
	ProjectInstructionsCount int      `json:"projectInstructionsCount"`
	SystemBytes              int      `json:"systemBytes"`
	SystemEstTokens          int      `json:"systemEstTokens"`
	RoleBytes                int      `json:"roleBytes"`
	RoleEstTokens            int      `json:"roleEstTokens"`
}

func measureSyntheticPrompt(backend, role, text, botMarker, projectMarker string) syntheticPromptSample {
	var tags []string
	var roleBytes, roleTokens int
	for _, tag := range []string{"front-desk", "coordinator", "work-loop", "task-delivery", "child-rules"} {
		if body, ok := xmlSectionBody(text, tag); ok {
			tags = append(tags, tag)
			full := "<" + tag + ">" + body + "</" + tag + ">"
			roleBytes += len(full)
			roleTokens += ai.EstimateTextTokens(full)
		}
	}
	instrBody, _ := xmlSectionBody(text, "instructions")
	memRulesBody, _ := xmlSectionBody(text, "memory-rules")
	return syntheticPromptSample{
		Backend:                  backend,
		Role:                     role,
		RoleTags:                 tags,
		HasDefaultDirectWork:     strings.Contains(text, "Default to direct work"),
		MemoryPolicyInInstr:      strings.Contains(instrBody, "Use Project memory"),
		MemoryPolicyInMemRules:   strings.Contains(memRulesBody, "Use Project memory"),
		BotInstructionsCount:     strings.Count(text, botMarker),
		ProjectInstructionsCount: strings.Count(text, projectMarker),
		SystemBytes:              len(text),
		SystemEstTokens:          ai.EstimateTextTokens(text),
		RoleBytes:                roleBytes,
		RoleEstTokens:            roleTokens,
	}
}

func xmlSectionBody(text, tag string) (string, bool) {
	_, tail, ok := strings.Cut(text, "<"+tag+">")
	if !ok {
		return "", false
	}
	body, _, ok := strings.Cut(tail, "</"+tag+">")
	return body, ok
}

func TestSyntheticFiveRolePromptMatrix(t *testing.T) {
	t.Parallel()
	const botMarker = "SYNTHETIC_CODER_STRATEGY"
	const projectMarker = "SYNTHETIC_PROJECT_CONTEXT"
	wantRoles := map[string][]string{
		"BotMain":             {"front-desk"},
		"ProjectMain":         {"front-desk", "coordinator"},
		"ProjectWork":         {"work-loop"},
		"ProjectTaskDelivery": {"task-delivery"},
		"ProjectTaskChild":    {"child-rules"},
	}

	for _, backend := range []string{"native", "cli"} {
		for _, role := range []string{"BotMain", "ProjectMain", "ProjectWork", "ProjectTaskDelivery", "ProjectTaskChild"} {
			t.Run(backend+"/"+role, func(t *testing.T) {
				t.Parallel()
				d := startDex(t, t.TempDir(), "")
				conn := sessionDB(t, d)
				dir := t.TempDir()

				var requests <-chan string
				provider, model := "cli-test-api", "test-api"
				if backend == "native" {
					requests = registerCLITestAPI(t, d, nil)
				} else {
					d.app.SetDexOARScript(writeTestDexOAR(t, dexoarFixtureScript))
					d.must(t, http.MethodPut, cliSettingsPath, api.ProviderInput{Api: "oar", Args: new("demo"), Models: &[]string{"default"}}, nil)
					provider, model = cliProviderID, "default"
				}

				// Create Project while default Bot uses faux/echo (except ProjectMain) so Coordinator wakes never pollute captured backend output.
				initProvider, initModel := "faux", "echo"
				if role == "ProjectMain" {
					initProvider, initModel = provider, model
				}
				d.must(t, http.MethodPut, "/api/bots/default", apiBot{
					Name: "Dex", Provider: initProvider, ModelID: initModel, Instructions: botMarker,
				}, nil)
				var p bot.Project
				d.must(t, http.MethodPost, "/api/projects", map[string]any{
					"name": "SyntheticProj", "instructions": projectMarker, "workdir": bot.Workdir{RunnerID: "local", Path: dir},
				}, &p, http.StatusCreated)
				botProvider, botModel := provider, model
				if role == "ProjectTaskChild" {
					botProvider, botModel = "faux", "tool"
				}
				d.must(t, http.MethodPut, "/api/bots/default", apiBot{
					Name: "Dex", Provider: botProvider, ModelID: botModel, Instructions: botMarker,
				}, nil)

				var promptText string
				switch role {
				case "BotMain":
					id := d.mainSession(t)
					d.must(t, http.MethodPut, workdirURL(id), map[string]string{"cwd": dir}, nil)
					if backend == "native" {
						d.send(t, id, "hello main")
						promptText, _, _ = dexSkillRequest(t, requests)
						waitQuiet(t, conn)
					} else {
						waitSettled(t, conn, d.send(t, id, "hello main"))
						promptText = cliSystemPrompt(t, dir)
					}
				case "ProjectMain":
					c := botSession{bots: &bots{t: t, d: d}, bot: "coordinator", id: p.MainSessionID}
					if backend == "native" {
						c.send("hello project main")
						promptText, _, _ = dexSkillRequest(t, requests)
						waitQuiet(t, conn)
					} else {
						waitSettled(t, conn, c.send("hello project main"))
						promptText = cliSystemPrompt(t, dir)
					}
				case "ProjectWork":
					var sess sessionListItem
					d.must(t, http.MethodPost, "/api/bots/default/sessions", map[string]string{"projectId": p.ID}, &sess, http.StatusCreated)
					if backend == "native" {
						d.send(t, sess.ID, "hello project chat")
						promptText, _, _ = dexSkillRequest(t, requests)
						waitQuiet(t, conn)
					} else {
						waitSettled(t, conn, d.send(t, sess.ID, "hello project chat"))
						promptText = cliSystemPrompt(t, dir)
					}
				case "ProjectTaskDelivery":
					var task api.TaskSummary
					d.must(t, http.MethodPost, "/api/tasks", map[string]string{
						"projectId": p.ID, "assigneeBotId": "default", "title": "Deliver work", "status": "in_progress",
					}, &task, http.StatusCreated)
					if backend == "native" {
						promptText, _, _ = dexSkillRequest(t, requests)
						waitQuiet(t, conn)
					} else {
						waitQuiet(t, conn)
						promptText = cliSystemPrompt(t, dir)
					}
				case "ProjectTaskChild":
					var task api.TaskSummary
					d.must(t, http.MethodPost, "/api/tasks", map[string]string{
						"projectId": p.ID, "assigneeBotId": "default", "title": "Deliver with child", "status": "in_progress",
					}, &task, http.StatusCreated)
					parent := *task.ResponsibleSessionId
					waitQuiet(t, conn)
					args := taskJSON(t, map[string]string{
						"title": "Child worker", "message": "do child work", "provider": provider, "modelId": model,
					})
					turn := uuid.NewV7().String()
					d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", parent),
						map[string]string{"id": turn, "text": "session_new " + args}, nil, http.StatusAccepted)
					if backend == "native" {
						promptText, _, _ = dexSkillRequest(t, requests)
						waitQuiet(t, conn)
					} else {
						waitAnswer(t, d, turn)
						waitQuiet(t, conn)
						promptText = cliSystemPrompt(t, dir)
					}
				}

				sample := measureSyntheticPrompt(backend, role, promptText, botMarker, projectMarker)
				raw, err := json.Marshal(sample)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("synthetic prompt sample %s", raw)

				if got, want := strings.Join(sample.RoleTags, ","), strings.Join(wantRoles[role], ","); got != want {
					t.Errorf("%s/%s roles = %q, want %q", backend, role, got, want)
				}
				if sample.HasDefaultDirectWork {
					t.Errorf("%s/%s still contains 'Default to direct work'", backend, role)
				}
				inProject := role != "BotMain"
				if sample.MemoryPolicyInInstr {
					t.Errorf("%s/%s leaked Project memory policy into <instructions>", backend, role)
				}
				if sample.MemoryPolicyInMemRules != inProject {
					t.Errorf("%s/%s memoryPolicyInMemoryRules = %v, want %v", backend, role, sample.MemoryPolicyInMemRules, inProject)
				}
				wantBotCount := 1
				if role == "ProjectMain" {
					wantBotCount = 0
				}
				if sample.BotInstructionsCount != wantBotCount {
					t.Errorf("%s/%s botInstructionsCount = %d, want %d", backend, role, sample.BotInstructionsCount, wantBotCount)
				}
				wantProjCount := 0
				if inProject {
					wantProjCount = 1
				}
				if sample.ProjectInstructionsCount != wantProjCount {
					t.Errorf("%s/%s projectInstructionsCount = %d, want %d", backend, role, sample.ProjectInstructionsCount, wantProjCount)
				}
			})
		}
	}
}
