package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

func acpInteractionFixture(version int) string {
	fixture := acpSessionCLI
	if version == 1 {
		fixture = acpV1Fixture()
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
		`      case "$text" in
        stream)`, `      text=${text##*'\n[User Message]\n'}
      case "$text" in
        child-approval)
          reply '{"jsonrpc":"2.0","id":"child-permission","method":"session/request_permission","params":{"sessionId":"'"$session"'",`+permission+`,"options":[{"optionId":"grant","name":"Allow read","kind":"allow_once"}]}}'
          IFS= read -r result
          case "$result" in *'"id":"child-permission"'*'"optionId":"grant"'*) ;; *) exit 1 ;; esac
          printf '%s\n' granted > child-granted ;;
        interaction-*)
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

func waitAcpInteraction(t *testing.T, d *dex, id int64, wantPending bool) engine.AcpInteraction {
	t.Helper()
	var pending *engine.AcpInteraction
	eventually(t, fmt.Sprintf("ACP permission pending: %t", wantPending), func() (bool, any) {
		var c api.Session
		d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &c)
		pending = c.AcpInteraction
		return (pending != nil) == wantPending, pending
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
	pending := waitAcpInteraction(t, d, id, true)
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
	waitAcpInteraction(t, d, id, false)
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
				pending := waitAcpInteraction(t, d, id, true)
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
		pending := waitAcpInteraction(t, d, id, true)
		if pending.Detail != want {
			t.Fatalf("permission detail = %q, want %q", pending.Detail, want)
		}
		d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), map[string]string{
			"interactionId": pending.ID, "action": "select", "optionId": "grant",
		}, nil)
	}
	d.watch(t, id).until(t, "the CLI received both approvals and the targetless request was cancelled", answered("new: interaction-large-write"))
}

func TestUserApprovesAcpInteractionInTheChild(t *testing.T) {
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
	id := child.conversation(t)
	pending := waitAcpInteraction(t, d, id, true)
	w := d.watch(t, parent)
	w.until(t, "child needs attention", func(tr *transcript) bool { return tr.children[id] == "attention" })
	answer := map[string]string{"interactionId": pending.ID, "action": "select", "optionId": "grant"}
	d.must(t, http.MethodPost, sessionPath(parent, "acp-interaction"), answer, nil, http.StatusConflict)
	d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), answer, nil)
	waitTaskFile(t, filepath.Join(project, "child-granted"))
	waitAcpInteraction(t, d, id, false)
	w.until(t, "child no longer needs attention", func(tr *transcript) bool {
		return tr.children[id] == "running" || tr.children[id] == "idle"
	})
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
			pending := waitAcpInteraction(t, d, id, true)
			if action == "stop" {
				d.must(t, http.MethodPost, sessionPath(id, "abort"), nil, nil)
				waitTaskFile(t, filepath.Join(project, "interaction-reply"))
			} else if _, err := fmt.Fprintln(release, "release"); err != nil {
				t.Fatal(err)
			}
			waitAcpInteraction(t, d, id, false)
			d.must(t, http.MethodPost, sessionPath(id, "acp-interaction"), map[string]string{"interactionId": pending.ID, "action": "select", "optionId": "grant"}, nil, http.StatusConflict)
			if action == "cancel" {
				d.watch(t, id).until(t, "cancel outcome reached the CLI", answered("new: interaction-cancel"))
			}
		})
	}
}
