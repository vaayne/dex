package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

func acpInteractionFixture(version int) string {
	fixture := acpSessionCLI
	if version == 1 {
		fixture = acpV1ControlsFixture()
	}
	permissionSubject := func(call string) string {
		tool := `"toolCall":` + call
		if version == 1 {
			return tool
		}
		return `"subject":{"type":"tool_call",` + tool + `}`
	}
	permission := permissionSubject(`{"toolCallId":"inspect","title":"Read notes.txt","rawInput":{"command":"head notes.txt","path":"notes.txt"},"locations":[{"path":"/project/notes.txt","line":12}]}`)
	referenceTitle := ""
	if version == 2 {
		permission = `"title":"Read the notes?",` + permission
		referenceTitle = `"title":"Approve file access?",`
	}
	return strings.NewReplacer(
		`      case "$request" in *'"capabilities":'`, `      case "$PWD:$request" in *dex-acp-probe-*:*'"elicitation"'*) exit 1 ;; esac
      advertised="$request"
      case "$request" in *'"capabilities":'`,
		`      case "$text" in
        stream)`, `      text=${text##*'\n[User Message]\n'}
      case "$text" in
        child-approval)
          case "$advertised" in *'"elicitation"'*) exit 1 ;; esac
          reply '{"jsonrpc":"2.0","id":"child-form","method":"elicitation/create","params":{"sessionId":"'"$session"'","mode":"form","message":"Cannot ask in a child","requestedSchema":{"type":"object","properties":{}}}}'
          IFS= read -r result
          case "$result" in *'"error":{"code":-32601,'*'"id":"child-form"'*) ;; *) exit 1 ;; esac
          reply '{"jsonrpc":"2.0","id":"child-permission","method":"session/request_permission","params":{"sessionId":"'"$session"'",`+permission+`,"options":[{"optionId":"grant","name":"Allow read","kind":"allow_once"}]}}'
          IFS= read -r result
          case "$result" in *'"id":"child-permission"'*'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac
          printf '%s\n' cancelled > child-refused ;;
        interaction-*)
          case "$text" in
            interaction-form|interaction-url|interaction-complete)
              case "$advertised" in *'"capabilities":{"elicitation":{"form":{},"url":{}}}'*'"clientCapabilities":{"elicitation":{"form":{},"url":{}}}'*) ;; *) exit 1 ;; esac ;;
          esac
          case "$text" in
            interaction-large-write)
              content=$(printf '%033792d' 0)
              raw='{"content":"'"$content"'","file_path":"/project/report.txt"}'
              opts='[{"optionId":"grant","name":"Allow write","kind":"allow_once"}]'
              update '{"sessionUpdate":"tool_call_update","toolCallId":"write","title":"Write","rawInput":'"$raw"'}'
              for tool in '{"toolCallId":"write"}' '{"toolCallId":"inline","rawInput":'"$raw"'}'; do
                reply '{"jsonrpc":"2.0","id":"large-write","method":"session/request_permission","params":{"sessionId":"'"$session"'","title":"Write a file?","subject":{"type":"tool_call","toolCall":'"$tool"'},"options":'"$opts"'}}'
                IFS= read -r result
                case "$result" in *'"id":"large-write"'*'"optionId":"grant","outcome":"selected"'*) ;; *) exit 1 ;; esac
              done
              reply '{"jsonrpc":"2.0","id":"no-target","method":"session/request_permission","params":{"sessionId":"'"$session"'","title":"Write a file?","subject":{"type":"tool_call","toolCall":{"toolCallId":"unknown","rawInput":{"content":"'"$content"'"}}},"options":'"$opts"'}}'
              IFS= read -r result
              case "$result" in *'"id":"no-target"'*'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac ;;
            interaction-reference)
              update '{"sessionUpdate":"tool_call","toolCallId":"inspect","title":"Tracked title","kind":"execute"}'
              update '{"sessionUpdate":"tool_call_update","toolCallId":"inspect","rawInput":{"command":"head notes.txt"},"locations":[{"path":"/project/notes.txt","line":12}]}'
              for subject in '`+permissionSubject(`{"toolCallId":"inspect"}`)+`' '`+permissionSubject(`{"toolCallId":"inspect","title":"Inline title","rawInput":{"command":"head newer.txt"},"locations":[]}`)+`'
              do
                reply '{"jsonrpc":"2.0","id":"reference","method":"session/request_permission","params":{"sessionId":"'"$session"'",`+referenceTitle+`'"$subject"',"options":[{"optionId":"grant","name":"Allow read","kind":"allow_once"}]}}'
                IFS= read -r result
                case "$result" in *'"id":"reference"'*'"optionId":"grant","outcome":"selected"'*) ;; *) exit 1 ;; esac
              done ;;
            interaction-form)
              for params in \
                '"sessionId":"'"$session"'","mode":"unknown"' \
                '"requestId":1,"mode":"form","requestedSchema":{"type":"object","properties":{}}' \
                '"sessionId":"other","mode":"form","requestedSchema":{"type":"object","properties":{}}' \
                '"sessionId":"'"$session"'","mode":"form","requestedSchema":{"type":"object","required":["config"],"properties":{"config":{"type":"object"}}}'
              do
                reply '{"jsonrpc":"2.0","id":"bad-form","method":"elicitation/create","params":{"message":"Unsupported question",'"$params"'}}'
                IFS= read -r result
                case "$result" in *'"error":{"code":-32602,'*'"id":"bad-form"'*) ;; *) exit 1 ;; esac
              done
              reply '{"jsonrpc":"2.0","id":"form","method":"elicitation/create","params":{"sessionId":"'"$session"'","mode":"form","message":"Choose build options.","requestedSchema":{"type":"object","required":["name","yes","count","amount","flavor","tier","addons"],"properties":{"name":{"type":"string","minLength":2},"yes":{"type":"boolean"},"count":{"type":"integer","minimum":1,"maximum":4},"amount":{"type":"number"},"flavor":{"type":"string","enum":["plain","mint"]},"tier":{"type":"string","oneOf":[{"const":"stable","title":"Stable"}]},"addons":{"type":"array","items":{"anyOf":[{"const":"docs","title":"Docs"},{"const":"test","title":"Tests"}]},"minItems":1,"maxItems":2}}}}}'
              IFS= read -r result
              case "$result" in *'"id":"form"'*'"action":"accept","content":{"addons":["docs","test"],"amount":2.5,"count":2,"flavor":"mint","name":"Dex","tier":"stable","yes":false}'*) ;; *) exit 1 ;; esac ;;
            interaction-url|interaction-complete)
              reply '{"jsonrpc":"2.0","id":"bad-url","method":"elicitation/create","params":{"sessionId":"'"$session"'","mode":"url","message":"Unsafe link","elicitationId":"bad","url":"javascript:alert(1)"}}'
              IFS= read -r result
              case "$result" in *'"error":{"code":-32602,'*'"id":"bad-url"'*) ;; *) exit 1 ;; esac
              reply '{"jsonrpc":"2.0","id":"link","method":"elicitation/create","params":{"sessionId":"'"$session"'","mode":"url","message":"Open the provider page.","elicitationId":"auth","url":"https://login.example.test/start"}}'
              printf '%s\n' ready > interaction-ready
              if [ "$text" = interaction-complete ]; then
                read -r release < acp-release
                reply '{"jsonrpc":"2.0","method":"elicitation/complete","params":{"elicitationId":"auth"}}'
              fi
              IFS= read -r result
              case "$text:$result" in
                interaction-url:*'"id":"link"'*'"action":"accept"'*) ;;
                interaction-complete:*'"id":"link"'*'"action":"cancel"'*) ;;
                *) exit 1 ;;
              esac ;;
            *)
              opts='[{"optionId":"grant","name":"Allow read","kind":"allow_once"},{"optionId":"reject","name":"Do not read","kind":"reject_once"}]'
              reply '{"jsonrpc":"2.0","id":"wrong","method":"session/request_permission","params":{"sessionId":"other",`+permission+`,"options":'"$opts"'}}'
              IFS= read -r result
              case "$result" in *'"id":"wrong"'*'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac
              reply '{"jsonrpc":"2.0","id":"first","method":"session/request_permission","params":{"sessionId":"'"$session"'",`+permission+`,"options":'"$opts"'}}'
              case "$text" in
                interaction-permission)
                  reply '{"jsonrpc":"2.0","id":"second","method":"session/request_permission","params":{"sessionId":"'"$session"'",`+permission+`,"options":'"$opts"'}}'
                  IFS= read -r result
                  case "$result" in *'"id":"second"'*'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac
                  update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"Still reading while waiting. "}}'
                  IFS= read -r result
                  case "$result" in *'"id":"first"'*'"optionId":"grant","outcome":"selected"'*) ;; *) exit 1 ;; esac ;;
                interaction-stop)
                  for i in 1 2; do
                    IFS= read -r result
                    case "$result" in *'"method":"session/cancel"'*|*'"id":"first"'*'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac
                  done
                  printf '%s\n' cancelled > interaction-reply
                  update '{"sessionUpdate":"state_update","state":"idle","stopReason":"cancelled"}'
                  continue ;;
                interaction-cancel|interaction-eof)
                  read -r release < acp-release
                  if [ "$text" = interaction-eof ]; then exit 0; fi
                  reply '{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":"first"}}'
                  IFS= read -r result
                  case "$result" in *'"id":"first"'*'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac ;;
                *) exit 1 ;;
              esac ;;
          esac ;;
        stream)`,
	).Replace(fixture)
}

func waitAcpInteraction(t *testing.T, d *dex, id int64, kind string) engine.AcpInteraction {
	t.Helper()
	var pending *engine.AcpInteraction
	eventually(t, "ACP interaction "+kind, func() (bool, any) {
		var c api.Session
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &c)
		pending = c.AcpInteraction
		return kind == "" && pending == nil || pending != nil && pending.Kind == kind, pending
	})
	if pending == nil {
		return engine.AcpInteraction{}
	}
	return *pending
}

func TestUserApprovesAnAcpPermissionWhileTheCliKeepsStreaming(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			t.Parallel()
			approveAcpPermissionWhileStreaming(t, version)
		})
	}
}

func approveAcpPermissionWhileStreaming(t *testing.T, version int) {
	t.Helper()
	d := startDex(t, t.TempDir(), "")
	registerAcpFixtureCLI(t, d, "permission-cli", acpInteractionFixture(version))
	id := newMachineACPSession(t, d, "", t.TempDir())
	d.send(t, id, "interaction-permission")
	w := d.watch(t, id)
	w.until(t, "output arrives before approval", func(tr *transcript) bool {
		return tr.running && lastItem(tr).Text == "Still reading while waiting. "
	})
	pending := waitAcpInteraction(t, d, id, "permission")
	title := "Read the notes?"
	if version == 1 {
		title = "Read notes.txt"
	}
	if pending.Title != title || len(pending.Options) != 2 {
		t.Fatalf("unexpected permission: %+v", pending)
	}
	for _, detail := range []string{"command: head notes.txt", "path: notes.txt", "location: /project/notes.txt:12"} {
		if !strings.Contains(pending.Detail, detail) {
			t.Fatalf("permission details %q do not show %q", pending.Detail, detail)
		}
	}
	path := sessionPath(id, "acp-interaction")
	d.must(t, http.MethodPost, path, map[string]string{"interactionId": "stale", "action": "select", "optionId": "grant"}, nil, http.StatusConflict)
	d.must(t, http.MethodPost, path, map[string]string{"interactionId": pending.ID, "action": "select", "optionId": "unknown"}, nil, http.StatusBadRequest)
	other := newMachineACPSession(t, d, "", t.TempDir())
	d.must(t, http.MethodPost, sessionPath(other, "acp-interaction"), map[string]string{"interactionId": pending.ID, "action": "select", "optionId": "grant"}, nil, http.StatusConflict)
	d.must(t, http.MethodPost, path, map[string]string{"interactionId": pending.ID, "action": "select", "optionId": "grant"}, nil)
	w.until(t, "allow option reached the CLI", answered("Still reading while waiting. new: interaction-permission"))
	waitAcpInteraction(t, d, id, "")
}

func TestUserSeesAcpPermissionDetailsForAnExistingToolCall(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			registerAcpFixtureCLI(t, d, "permission-cli", acpInteractionFixture(version))
			id := newMachineACPSession(t, d, "", t.TempDir())
			d.send(t, id, "interaction-reference")
			for _, want := range []struct{ title, detail string }{
				{"Tracked title", "command: head notes.txt\nlocation: /project/notes.txt:12"},
				{"Inline title", "command: head newer.txt"},
			} {
				if version == 2 {
					want.title, want.detail = "Approve file access?", want.detail+"\n"+want.title
				}
				pending := waitAcpInteraction(t, d, id, "permission")
				if pending.Detail != want.detail || pending.Title != want.title {
					t.Fatalf("permission title/detail = %q / %q, want %q / %q", pending.Title, pending.Detail, want.title, want.detail)
				}
				d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), map[string]string{
					"interactionId": pending.ID, "action": "select", "optionId": "grant",
				}, nil)
			}
			d.watch(t, id).until(t, "the CLI received both approvals", answered("new: interaction-reference"))
		})
	}
}

func TestUserSeesAcpWriteTargetWithoutLargeFileContent(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpFixtureCLI(t, d, "permission-cli", acpInteractionFixture(2))
	id := newMachineACPSession(t, d, "", t.TempDir())
	d.send(t, id, "interaction-large-write")
	for _, want := range []string{"file_path: /project/report.txt\nWrite", "file_path: /project/report.txt"} {
		pending := waitAcpInteraction(t, d, id, "permission")
		if pending.Detail != want {
			t.Fatalf("permission detail = %q, want %q", pending.Detail, want)
		}
		d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), map[string]string{
			"interactionId": pending.ID, "action": "select", "optionId": "grant",
		}, nil)
	}
	d.watch(t, id).until(t, "the CLI received both approvals and the targetless request was cancelled", answered("new: interaction-large-write"))
}

func TestUserDoesNotGetAcpInteractionFromAChild(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerAcpFixtureCLI(t, d, "permission-cli", acpInteractionFixture(2))
	d.setModel(t, "echo")
	parent := newParent(t, d)
	project := t.TempDir()
	var child childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_new", map[string]any{
		"title": "ACP child", "message": "child-approval", "provider": acpProviderID, "modelId": "default", "cwd": project,
	}), &child)
	waitTaskFile(t, filepath.Join(project, "child-refused"))
	id, err := strconv.ParseInt(child.ID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	waitAcpInteraction(t, d, id, "")
	d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), map[string]string{
		"interactionId": "not-active", "action": "select", "optionId": "grant",
	}, nil, http.StatusForbidden)
}

func TestUserSeesAcpInteractionDismissedByStopCancellationOrEOF(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"stop", "cancel", "eof"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			registerAcpFixtureCLI(t, d, "permission-cli", acpInteractionFixture(2))
			project := t.TempDir()
			release := holdAcpMCP(t, project)
			if err := os.Remove(filepath.Join(project, "acp-capture-mcp")); err != nil {
				t.Fatal(err)
			}
			id := newMachineACPSession(t, d, "", project)
			d.send(t, id, "interaction-"+action)
			pending := waitAcpInteraction(t, d, id, "permission")
			if action == "stop" {
				d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
				waitTaskFile(t, filepath.Join(project, "interaction-reply"))
			} else if _, err := fmt.Fprintln(release, "release"); err != nil {
				t.Fatal(err)
			}
			waitAcpInteraction(t, d, id, "")
			d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), map[string]string{"interactionId": pending.ID, "action": "select", "optionId": "grant"}, nil, http.StatusConflict)
			if action == "cancel" {
				d.watch(t, id).until(t, "cancel outcome reached the CLI", answered("new: interaction-cancel"))
			}
		})
	}
}

func TestUserAnswersAcpElicitationAndRejectsInvalidAnswers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode    string
		version int
	}{{"form", 1}, {"form", 2}, {"url", 2}, {"complete", 2}} {
		t.Run(fmt.Sprintf("%s-%d", tc.mode, tc.version), func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			registerAcpFixtureCLI(t, d, "questions-cli", acpInteractionFixture(tc.version))
			project := t.TempDir()
			release := holdAcpMCP(t, project)
			if err := os.Remove(filepath.Join(project, "acp-capture-mcp")); err != nil {
				t.Fatal(err)
			}
			id := newMachineACPSession(t, d, "", project)
			d.send(t, id, "interaction-"+tc.mode)
			path := sessionPath(id, "acp-interaction")
			if tc.mode == "form" {
				pending := waitAcpInteraction(t, d, id, "form")
				if len(pending.Fields) != 7 {
					t.Fatalf("form schema lost fields: %+v", pending.Fields)
				}
				answers := map[string]any{"name": "Dex", "yes": false, "count": 2.5, "amount": 2.5, "flavor": "mint", "tier": "stable", "addons": []string{"docs", "test"}}
				body := map[string]any{"interactionId": pending.ID, "action": "accept", "answers": answers}
				d.must(t, http.MethodPost, path, body, nil, http.StatusBadRequest)
				answers["count"] = 2
				d.must(t, http.MethodPost, path, body, nil)
			} else {
				pending := waitAcpInteraction(t, d, id, "url")
				if pending.Host != "login.example.test" || pending.URL != "https://login.example.test/start" || pending.CLI != "questions-cli" {
					t.Fatalf("unexpected URL request: %+v", pending)
				}
				if tc.mode == "complete" {
					if _, err := fmt.Fprintln(release, "release"); err != nil {
						t.Fatal(err)
					}
				} else {
					d.must(t, http.MethodPost, path, map[string]string{"interactionId": pending.ID, "action": "accept"}, nil)
				}
			}
			d.watch(t, id).until(t, "elicitation response reached the CLI", answeredWith("interaction-"+tc.mode))
			waitAcpInteraction(t, d, id, "")
		})
	}
}
