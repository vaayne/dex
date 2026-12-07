package app_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

func assertAcpReplaced(t *testing.T, project, first, next string) {
	t.Helper()
	log := waitTaskFile(t, filepath.Join(project, "acp-prompt-sessions"))
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two prompts: %q", log)
	}
	oldID, prior, _ := strings.Cut(lines[0], " ")
	newID, prompt, _ := strings.Cut(lines[1], " ")
	if oldID == newID || prior != first || (prompt != next && !strings.HasSuffix(prompt, `User message:\n`+next)) {
		t.Fatalf("expected a new CLI session for the new message: %q", log)
	}
}

func TestUserRetriesWithContextAfterAcpConfigFailure(t *testing.T) {
	t.Parallel()
	// Given a CLI that changes its choices after discovery.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	path := newAcpSession(t, d, project)
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	d.send(t, c.Id, "earlier")
	w := d.watch(t, c.Id)
	w.until(t, "first reply", answered("new: earlier"))
	d.waitSettled(t, c.Id)

	// When a new project causes a replacement and the selected model or mode is no longer offered.
	project = t.TempDir()
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	marker := filepath.Join(project, "acp-default-only")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"modelId": "model-a"}, nil)
	waitACPFailure(t, d, d.send(t, c.Id, "unavailable model"), `ACP option is not available: model "model-a"`)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"modelId": "default", "acpMode": "retired-mode"}, nil)
	waitACPFailure(t, d, d.send(t, c.Id, "unavailable mode"), `ACP option is not available: mode "retired-mode"`)
	if _, err := os.Stat(filepath.Join(project, "acp-prompts")); !os.IsNotExist(err) {
		t.Fatalf("CLI received a prompt before settings passed: %v", err)
	}

	// Then the valid retry still receives earlier context. An unavailable thought level is ignored.
	d.must(t, http.MethodPatch, path+"/settings", map[string]string{"acpMode": "default", "thinkingLevel": "medium"}, nil)
	d.send(t, c.Id, "try again")
	w.until(t, "retry with history", answeredWith("Assistant: new: earlier"))
	if last := lastItem(&w.tr); !strings.HasPrefix(last.Text, "new: Context from earlier") || !strings.HasSuffix(last.Text, "User message:\ntry again") {
		t.Fatalf("retry: %q", last.Text)
	}
}

func TestUserUsesAcpDefaultWithoutAConfigOption(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	project := t.TempDir()
	path := newAcpSession(t, d, project)
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	if err := os.WriteFile(filepath.Join(project, "acp-no-options"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.send(t, c.Id, "choices")
	d.watch(t, c.Id).until(t, "default model without an exposed option", answered("new: default low default"))
}

func TestUserDoesNotReplayAnUnconfirmedAcpPrompt(t *testing.T) {
	t.Parallel()
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), AcpTimeout: 2 * time.Second})
	registerAcpProvider(t, d)
	project := t.TempDir()
	path := newAcpSession(t, d, project)
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	// Given the CLI accepted the prompt and disconnected before end_turn.
	lost := d.send(t, c.Id, "disconnect")
	waitACPFailure(t, d, lost, engine.AcpUnknownOutcome)
	// When the client repeats the submission and the owner then sends a new message.
	d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": lost, "text": "disconnect"}, nil, http.StatusAccepted)
	d.send(t, c.Id, "new message")
	d.watch(t, c.Id).until(t, "resumed CLI session", answered("loaded: new message"))
	// Then only the new message runs, on the same CLI session.
	log := awaitAcpInputs(t, project, 2)
	if len(log) != 2 || log[0].session != log[1].session || log[1].text != "new message" {
		t.Fatalf("unexpected continuation: %+v", log)
	}
}

func TestUserContinuesAnUnansweredAcpTurnWithAnAPIModel(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, t.TempDir())
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	// Given an unanswered ACP prompt.
	waitACPFailure(t, d, d.send(t, c.Id, "disconnect"), engine.AcpUnknownOutcome)

	// When the user selects an API model and continues without sending input again.
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": "faux", "modelId": "echo"}, nil)
	d.must(t, http.MethodPost, path+"/continue", map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)

	// Then the API model answers the original input without a new user entry.
	w := d.watch(t, c.Id)
	w.until(t, "API model answers the ACP input", answered("echo: disconnect"))
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.send(t, c.Id, "after continue")
	w.until(t, "original CLI receives the API answer", answered("loaded: Context from earlier in this Dex session:\nAssistant: echo: disconnect\n\nUser message:\nafter continue"))
}

func TestUserContinuesAnAcpChildWithItsAPIToolScope(t *testing.T) {
	t.Parallel()
	// Given a child session whose first ACP prompt did not finish.
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	requests := registerAcpTestAPI(t, d, nil)
	parent := newParent(t, d)
	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{
		"title": "ACP child", "message": "disconnect", "provider": acpProviderID, "modelId": "default", "cwd": t.TempDir(),
	}), &child)
	id := child.conversation(t)
	w := d.watch(t, id)
	w.until(t, "failed ACP turn", func(tr *transcript) bool {
		return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool { return it.Failure == "model_error" })
	})
	d.waitSettled(t, id)

	// When the owner switches to an API model, compacts, and continues without a new message.
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": "acp-test-api", "modelId": "test-api"}, nil)
	d.must(t, http.MethodPost, sessionPath(id, "compact"), nil, nil, http.StatusAccepted)
	w.until(t, "short context needs no compaction", compaction("nothing"))
	d.must(t, http.MethodPost, sessionPath(id, "continue"), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusAccepted)

	// Then the API model gets the child rules and tools, without top-level tools.
	request := awaitAcpTestAPI(t, requests)
	if !strings.Contains(request, "This is a child session.") || !strings.Contains(request, `"name":"session_report"`) ||
		strings.Contains(request, `"name":"session_new"`) || strings.Contains(request, `"name":"automation_list"`) {
		t.Fatalf("Continue did not restore the child tool scope: %.4000s", request)
	}
	w.until(t, "continued child reply", answered("API reply"))
}

func TestUserKeepsQueuedAcpTargetsWhenChangingSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, provider, model, mode, answer string
	}{
		{"model-and-mode", acpProviderID, "model-b", "auto", "loaded: model-b low auto"},
		{"provider", "fixture-acp-b", "model-b", "auto", "Assistant: loaded: model-a low default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given Model A is running and a follow-up is already in the native inbox.
			d := startDex(t, t.TempDir(), "")
			registerAcpProvider(t, d)
			if tc.provider != acpProviderID {
				program := filepath.Join(t.TempDir(), "other-cli")
				if err := os.WriteFile(program, []byte(acpSessionCLI), 0o700); err != nil {
					t.Fatal(err)
				}
				d.must(t, http.MethodPut, "/api/settings/providers/"+tc.provider, map[string]string{"api": "acp", "command": program, "args": "acp"}, nil)
			}
			project := t.TempDir()
			path := newAcpSession(t, d, project)
			var c api.Session
			d.must(t, http.MethodGet, path, nil, &c)
			d.must(t, http.MethodPatch, path+"/settings", map[string]string{"modelId": "model-a", "acpMode": "default"}, nil)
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
			first := d.send(t, c.Id, "hold-first")
			waitTaskFile(t, filepath.Join(project, "hold-first.pid"))
			queued := d.send(t, c.Id, "choices")
			w.until(t, "native follow-up", queuedItem(queued))

			// When settings change and the user sends another message.
			d.must(t, http.MethodPatch, path+"/settings", map[string]string{"provider": tc.provider, "modelId": tc.model, "acpMode": tc.mode}, nil)
			third := d.send(t, c.Id, "choices")
			q := sqlc.New(sessionDB(t, d))
			if r, err := q.GetSubmission(t.Context(), third); err != nil || r.AdmittedAt.Valid {
				t.Fatalf("new input entered the occupied queue: %+v, %v", r, err)
			}
			if _, err := fmt.Fprintln(release, "release"); err != nil {
				t.Fatal(err)
			}

			// Then the running and queued requests keep their options, and the third uses the new target.
			w.until(t, "new target reply", answeredWith(tc.answer))
			d.waitSettled(t, c.Id)
			for id, want := range map[string]string{first: "new: hold-first", queued: "loaded: model-a low default"} {
				r, err := q.GetSubmission(t.Context(), id)
				if err != nil || r.Answer.String != want {
					t.Fatalf("input changed target: %+v, %v", r, err)
				}
			}
			if got := lastItem(&w.tr).Model; got != tc.provider+"/"+tc.model {
				t.Fatalf("third reply model = %q", got)
			}
		})
	}
}

func registerAcpTestAPI(t *testing.T, d *dex, release <-chan struct{}) <-chan string {
	t.Helper()
	requests := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case requests <- string(body):
		case <-r.Context().Done():
			return
		}
		if release != nil {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-t.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"test-api\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"API reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	d.must(t, http.MethodPut, "/api/settings/providers/acp-test-api", map[string]any{
		"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test-key", "models": []string{"test-api"},
	}, nil)
	return requests
}

func awaitAcpTestAPI(t *testing.T, requests <-chan string) string {
	t.Helper()
	var request string
	eventually(t, "API request", func() (bool, any) {
		select {
		case request = <-requests:
			return true, nil
		default:
			return false, nil
		}
	})
	return request
}

func TestUserSwitchesFromBusyAPIToAcp(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	release := make(chan struct{})
	requests := registerAcpTestAPI(t, d, release)
	project := t.TempDir()
	path := newAcpSession(t, d, project)
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": "acp-test-api", "modelId": "test-api"}, nil)
	// Given a running API request.
	d.send(t, c.Id, "API question")
	awaitAcpTestAPI(t, requests)

	// When the next ACP input waits for that run.
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	next := d.send(t, c.Id, "ACP question")
	if r, err := sqlc.New(sessionDB(t, d)).GetSubmission(t.Context(), next); err != nil || r.AdmittedAt.Valid {
		t.Fatalf("ACP input entered the native queue during the API run: %+v, %v", r, err)
	}
	close(release)

	// Then settlement wakes the waiting input without another user action.
	d.watch(t, c.Id).until(t, "ACP sees the completed API turn", answered("new: Context from earlier in this Dex session:\nUser: API question\nAssistant: API reply\n\nUser message:\nACP question"))
}

func TestUserSwitchesAcpToAPIAndBack(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	requests := registerAcpTestAPI(t, d, nil)
	project := t.TempDir()
	path := newAcpSession(t, d, project)
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	// Given an ACP transcript with text, thinking, and CLI tools.
	d.send(t, c.Id, "tool-only")
	d.waitSettled(t, c.Id)
	d.send(t, c.Id, "ACP reply text")
	w := d.watch(t, c.Id)
	w.until(t, "ACP reply", answered("loaded: ACP reply text"))

	// When the user switches to an API model, capture its first request.
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": "acp-test-api", "modelId": "test-api"}, nil)
	d.send(t, c.Id, "API question")
	request := awaitAcpTestAPI(t, requests)
	for _, present := range []string{"loaded: ACP reply text", "Tool: Inspect project (completed)", `"tools":[`, `"name":"bash"`} {
		if !strings.Contains(request, present) {
			t.Errorf("request missing %q: %.2500s", present, request)
		}
	}
	for _, absent := range []string{"dex.acp_tool", "private reasoning", "private tool output", "private-input.txt", `"role":"tool"`} {
		if strings.Contains(request, absent) {
			t.Errorf("request contains %q", absent)
		}
	}
	w.until(t, "API reply", answered("API reply"))
	d.waitSettled(t, c.Id)
	d.must(t, http.MethodPost, path+"/compact", nil, nil, http.StatusAccepted)
	w.until(t, "API compact is available", compaction("nothing"))

	// Then the original CLI session needs the missed API context before it can run a command.
	if err := os.WriteFile(filepath.Join(project, "acp-commands"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.must(t, http.MethodGet, path, nil, &c)
	if c.AcpHandoff != nil && *c.AcpHandoff {
		t.Fatal("the original CLI session is still available")
	}
	waitACPFailure(t, d, d.send(t, c.Id, "/usage"), "Send a normal message first, then run /usage. The CLI must first receive the earlier messages.")
	if log := readAcpInputs(t, project); len(log) != 2 {
		t.Fatalf("the refused command reached the CLI: %+v", log)
	}
	d.send(t, c.Id, "back to ACP")
	w.until(t, "original CLI gets only the missed context", answered("loaded: Context from earlier in this Dex session:\nUser: API question\nAssistant: API reply\nUser: /usage\n\nUser message:\nback to ACP"))
	d.send(t, c.Id, "no more missed history")
	w.until(t, "missed context was sent once", answered("loaded: no more missed history"))
}

func TestUserCompactsLongAcpHistoryBeforeFirstAPIRequest(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, t.TempDir())
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	w := d.watch(t, c.Id)
	for _, word := range []string{"alpha", "bravo", "charlie", "delta", "echo"} {
		text := strings.TrimSpace(strings.Repeat(word+" ", 30000/(len(word)+1)))
		d.send(t, c.Id, text)
		w.until(t, word+" answer", answeredWith(text))
	}
	// When the user sends the first API input, Dex must compact before generation.
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": "faux", "modelId": "section-small"}, nil)
	d.send(t, c.Id, "first API input")
	w.until(t, "first API answer with a preceding compaction boundary", func(tr *transcript) bool {
		last := lastItem(tr)
		return !tr.running && last.Kind == "assistant" && last.Model == "faux/section-small" && compaction("")(tr)
	})
	// Then the context boundary causes replacement when the user switches back.
	d.must(t, http.MethodPut, path+"/settings", map[string]string{"provider": acpProviderID, "modelId": "default"}, nil)
	d.send(t, c.Id, "after compaction")
	w.until(t, "new CLI after compaction", func(tr *transcript) bool {
		return answeredWith("after compaction")(tr) && strings.HasPrefix(lastItem(tr).Text, "new: Context from earlier")
	})
}

func TestUserForksAndClearsAcpContext(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, t.TempDir())
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	d.send(t, c.Id, "tool-only")
	d.waitSettled(t, c.Id)
	// Fork after a CLI-owned tool record without assistant text.
	var entryID int64
	d.watch(t, c.Id).until(t, "committed tool", func(tr *transcript) bool {
		for _, it := range tr.items {
			if it.Kind == "tool" && it.EntryID > 0 {
				entryID = it.EntryID
				return true
			}
		}
		return false
	})
	var fork api.ForkSession201JSONResponse
	d.must(t, http.MethodPost, path+"/fork", map[string]any{"entryId": entryID}, &fork, http.StatusCreated)
	d.send(t, fork.SessionId, "fork message")
	d.watch(t, fork.SessionId).until(t, "fork sees the tool record", answeredWith("Tool: Inspect project (completed)"))
	// Clear resets the original context and only its handoff goes to the next CLI session.
	d.must(t, http.MethodPost, path+"/clear", map[string]string{"id": uuid.NewV7().String(), "handoff": "new topic"}, nil, http.StatusAccepted)
	d.send(t, c.Id, "after clear")
	d.watch(t, c.Id).until(t, "no old history after Clear", answered("new: Context from earlier in this Dex session:\nnew topic\n\nUser message:\nafter clear"))
}

func TestUserGetsABoundedAcpHandoffForOneLongEntry(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpProvider(t, d)
	path := newAcpSession(t, d, t.TempDir())
	var c api.Session
	d.must(t, http.MethodGet, path, nil, &c)
	text := "first " + strings.Repeat("字", 24000)
	d.send(t, c.Id, text)
	w := d.watch(t, c.Id)
	w.until(t, "long ACP answer", answered("new: "+text))
	d.waitSettled(t, c.Id)
	project := t.TempDir()
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": project}, nil)
	d.send(t, c.Id, "next")
	w.until(t, "bounded handoff", answeredWith("User message:\nnext"))
	answer := lastItem(&w.tr).Text
	handoff := strings.TrimSuffix(strings.TrimPrefix(answer, "new: "), "next")
	if len(handoff) > 64<<10 || !utf8.ValidString(answer) || !slices.ContainsFunc(strings.Split(answer, "\n"), func(line string) bool {
		return strings.HasSuffix(line, "bytes of earlier context omitted.]")
	}) || !strings.Contains(answer, "User: first") || !strings.Contains(answer, "Assistant: new: first") {
		t.Fatalf("invalid handoff: %d bytes, tail %.100s", len(answer), answer[max(0, len(answer)-100):])
	}
}
