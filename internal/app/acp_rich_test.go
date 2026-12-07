package app_test

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/recally-io/dex/internal/api"
)

func TestUserSeesAcpDiffsAndUpdatingPlansInLiveAndSavedTranscript(t *testing.T) {
	t.Parallel()
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			project := t.TempDir()
			fixture := acpSessionCLI
			updates := `
          update '{"sessionUpdate":"tool_call","toolCallId":"patch","title":"Change notes","kind":"edit","locations":[{"path":"/project/notes.txt","line":17}],"status":"in_progress","rawInput":{"path":"other.txt","custom":"preserved"}}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"patch","status":"completed","content":[{"type":"diff","changes":[{"operation":"modify","path":"/project/notes.txt"}],"patch":{"format":"git_patch","text":"@@ -1 +1 @@\n-before\n+after"}}]}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"paths","kind":"move","status":"completed","content":[{"type":"diff","changes":[{"operation":"move","oldPath":"/project/old.txt","path":"/project/new.txt"},{"operation":"add","path":"/project/added.txt"},{"operation":"delete","path":"/project/deleted.txt"}]}]}'
          update '{"sessionUpdate":"plan_update","plan":{"planId":"active","type":"items","entries":[{"content":"Locate notes","priority":"high","status":"completed"},{"content":"Edit notes","priority":"medium","status":"in_progress"}]}}'
          update '{"sessionUpdate":"notice","severity":"warning","title":"Ephemeral CLI notice","description":"Not part of the conversation"}'
          read -r release < acp-release
          update '{"sessionUpdate":"plan_update","plan":{"planId":"active","type":"markdown","content":"## Final plan\n- [x] Edit notes"}}'
          update '{"sessionUpdate":"plan_removed","planId":"active"}'`
			if version == 1 {
				fixture = acpV1ControlsFixture()
				updates = `
          update '{"sessionUpdate":"tool_call","toolCallId":"patch","title":"Change notes","kind":"edit","status":"completed","content":[{"type":"diff","path":"/project/notes.txt","oldText":"original line","newText":"replacement line"}]}'
          update '{"sessionUpdate":"plan","entries":[{"content":"Read notes","priority":"high","status":"completed"},{"content":"Review notes","priority":"medium","status":"pending"}]}'`
			}
			fixture = strings.Replace(fixture, `        stream)`, `        *rich-output)`+updates+` ;;
        stream)`, 1)
			registerAcpFixtureCLI(t, d, "rich-output-cli", fixture)
			id := newMachineACPSession(t, d, "", project)
			w := d.watch(t, id)
			var livePlanID string
			if version == 2 {
				release := holdAcpMCP(t, project)
				if err := os.Remove(filepath.Join(project, "acp-capture-mcp")); err != nil {
					t.Fatal(err)
				}
				d.send(t, id, "rich-output")
				w.until(t, "live checklist and diff", func(tr *transcript) bool {
					if plan := acpToolOfKind(tr.items, "plan"); plan.Output == "- [x] Locate notes (high priority)\n- [ ] Edit notes (in progress)" {
						livePlanID = plan.ID
						return tr.running && plan.Status == "running" && acpToolOfKind(tr.items, "edit").Args["line"] == float64(17)
					}
					return false
				})
				if _, err := fmt.Fprintln(release, "release"); err != nil {
					t.Fatal(err)
				}
			} else {
				d.send(t, id, "rich-output")
			}
			w.until(t, "reported rich output", answeredWith("rich-output"))
			var history struct {
				Items []item `json:"items"`
			}
			d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d/history?before=9007199254740991", id), nil, &history)
			for _, items := range [][]item{w.tr.items, history.Items} {
				patch, plan := acpToolOfKind(items, "edit"), acpToolOfKind(items, "plan")
				if patch.Args["path"] != "/project/notes.txt" || plan.Status != "done" {
					t.Fatalf("expected projected path and completed plan: %+v, %+v", patch, plan)
				}
				if version == 1 {
					if patch.Output != "--- /project/notes.txt (before)\noriginal line\n+++ /project/notes.txt (after)\nreplacement line" ||
						plan.Output != "- [x] Read notes (high priority)\n- [ ] Review notes" {
						t.Fatalf("unexpected v1 diff or plan: %q, %q", patch.Output, plan.Output)
					}
					continue
				}
				if patch.Output != "@@ -1 +1 @@\n-before\n+after" || patch.Args["line"] != float64(17) || patch.Args["custom"] != "preserved" {
					t.Fatalf("unexpected v2 patch: %+v", patch)
				}
				paths := acpToolOfKind(items, "move")
				if paths.Args["path"] != "/project/new.txt" || paths.Output != "/project/old.txt -> /project/new.txt\nadd: /project/added.txt\ndelete: /project/deleted.txt" {
					t.Fatalf("unexpected v2 path diff: %+v", paths)
				}
				if plan.ID != livePlanID || plan.Output != "## Final plan\n- [x] Edit notes" {
					t.Fatalf("the plan should update in place: %+v", plan)
				}
				if slices.ContainsFunc(items, func(it item) bool {
					return strings.Contains(it.Text+it.Name+it.Output, "Ephemeral CLI notice")
				}) {
					t.Fatal("an ephemeral notice entered the transcript")
				}
			}
			if version == 2 {
				writeFile(t, filepath.Join(project, "acp-forgot-session"), "")
				d.send(t, id, "next")
				w.until(t, "replacement received a handoff", answeredWith("User message:\nnext"))
				if prompt := awaitAcpInputs(t, project, 2)[1].text; strings.Contains(prompt, "Ephemeral CLI notice") {
					t.Fatal("an ephemeral notice entered the handoff")
				}
			}
		})
	}
}

func TestUserSeesAcpPlanChangesAfterSteer(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	fixture := strings.NewReplacer(
		`        steer-*)`, `        steer-*)
          update '{"sessionUpdate":"plan_update","plan":{"planId":"same","type":"markdown","content":"Original plan"}}'
          update '{"sessionUpdate":"plan_update","plan":{"planId":"second","type":"markdown","content":"Plan to remove"}}'`,
		`          update '{"sessionUpdate":"tool_call_update","toolCallId":"work","status":"completed"}'`,
		`          update '{"sessionUpdate":"tool_call_update","toolCallId":"work","status":"completed"}'
          update '{"sessionUpdate":"plan_update","plan":{"planId":"same","type":"markdown","content":"Updated plan after steer"}}'
          update '{"sessionUpdate":"plan_removed","planId":"same"}'
          update '{"sessionUpdate":"plan_removed","planId":"second"}'`,
	).Replace(acpSessionCLI)
	registerAcpFixtureCLI(t, d, "steered-plan-cli", fixture)
	id := newMachineACPSession(t, d, "", t.TempDir())
	d.send(t, id, "steer-now")
	w := d.watch(t, id)
	w.until(t, "initial CLI plan", func(tr *transcript) bool {
		return tr.running && lastItem(tr).Text == "Working." && acpToolOfKind(tr.items, "plan").Output == "Original plan"
	})
	original := acpToolOfKind(w.tr.items, "plan")
	d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{
		"id": uuid.NewV7().String(), "text": "change", "mode": "steer",
	}, nil, http.StatusAccepted)
	w.until(t, "same CLI handled the steer", answeredWith("steered "))
	var saved struct {
		Items []item `json:"items"`
	}
	d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d/history?before=9007199254740991", id), nil, &saved)
	for _, items := range [][]item{w.tr.items, saved.Items} {
		for _, want := range []string{"Updated plan after steer", "Plan removed."} {
			if !slices.ContainsFunc(items, func(it item) bool {
				return it.Kind == "tool" && it.Args["kind"] == "plan" && it.ID != original.ID && it.Output == want && it.Status == "done"
			}) {
				t.Fatalf("missing completed plan %q in the steered response: %+v", want, items)
			}
		}
	}
}

func TestUserSeesAcpToolLocationsClearOnNullOrEmpty(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	fixture := strings.Replace(acpSessionCLI, `        stream)`, `        clear-location)
          for tool in null empty omitted; do
            update '{"sessionUpdate":"tool_call_update","toolCallId":"'"$tool"'","title":"'"$tool"'","kind":"read","locations":[{"path":"/project/old.txt","line":17}]}'
          done
          update '{"sessionUpdate":"tool_call_update","toolCallId":"null","locations":null,"status":"completed"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"empty","locations":[],"status":"completed"}'
          update '{"sessionUpdate":"tool_call_update","toolCallId":"omitted","status":"completed"}' ;;
        stream)`, 1)
	registerAcpFixtureCLI(t, d, "location-cli", fixture)
	id := newMachineACPSession(t, d, "", t.TempDir())
	d.send(t, id, "clear-location")
	w := d.watch(t, id)
	w.until(t, "location changes applied", answered("new: clear-location"))
	for _, name := range []string{"null", "empty", "omitted"} {
		i := slices.IndexFunc(w.tr.items, func(it item) bool { return it.Kind == "tool" && it.Name == "ACP: "+name })
		if i < 0 {
			t.Fatalf("tool %s missing", name)
		}
		got := w.tr.items[i]
		if name == "omitted" {
			if got.Args["path"] != "/project/old.txt" || got.Args["line"] != float64(17) {
				t.Fatalf("omission must keep the location: %+v", got)
			}
		} else if got.Args["path"] != nil || got.Args["line"] != nil {
			t.Fatalf("%s must clear the location: %+v", name, got)
		}
	}
}

func acpToolOfKind(items []item, kind string) item {
	if i := slices.IndexFunc(items, func(it item) bool { return it.Kind == "tool" && it.Args["kind"] == kind }); i >= 0 {
		return items[i]
	}
	return item{}
}

func TestUserSendsNativeAcpImagesWithPathFallback(t *testing.T) {
	t.Parallel()
	for _, version := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			project := t.TempDir()
			registerAcpFixtureCLI(t, d, "image-cli", acpImageWireFixture(version))
			id := newMachineACPSession(t, d, "", project)
			png := pngImage(t)
			pic := d.mustUpload(t, "photo.bin", png)
			note := d.mustUpload(t, "note.txt", []byte("text fallback"))
			attachments := []string{pic.ID, note.ID}
			wantLabels := "Attached images:\n- " + pic.Name
			var exactPath string
			if version == 2 {
				// One large image still fits beside the small image. The next exceeds the total cap.
				large := make([]byte, 8<<20)
				copy(large, png)
				exact := d.mustUpload(t, "exact.png", large)
				capped := d.mustUpload(t, "total-cap.png", large)
				oversized := d.mustUpload(t, "oversized.png", append(large, 0))
				attachments = append(attachments, exact.ID, capped.ID, oversized.ID)
				wantLabels += "\n- " + exact.Name
				exactPath = exact.Path
			}
			d.must(t, http.MethodPost, sessionPath(id, "messages"), api.MessageInput{
				Id: uuid.NewV7().String(), Text: "look", Attachments: &attachments,
			}, nil, http.StatusAccepted)
			d.watch(t, id).until(t, "image prompt read", answered("new: handled prompt"))
			blocks := acpImageWire(t, project, "new")
			if len(blocks) == 0 || blocks[0].Type != "text" || !strings.Contains(blocks[0].Text, note.Path) {
				t.Fatal("expected a text block and a fallback path for the non-image")
			}
			if version == 0 {
				if len(blocks) != 1 || !strings.Contains(blocks[0].Text, pic.Path) {
					t.Fatal("an unsupported CLI must receive the image as a path")
				}
				return
			}
			if len(blocks) < 2 || blocks[1].Type != "image" || blocks[1].MimeType != "image/png" ||
				!bytes.Equal(blocks[1].Data, png) || strings.Contains(blocks[0].Text, pic.Path) {
				t.Fatal("expected the native PNG, not its staged path")
			}
			if !strings.HasSuffix(blocks[0].Text, wantLabels) {
				t.Fatalf("expected filenames in image block order: %q", blocks[0].Text)
			}
			if version == 2 && (len(blocks) != 3 || len(blocks[2].Data) != 8<<20 ||
				!strings.Contains(blocks[0].Text, "total-cap.png") || !strings.Contains(blocks[0].Text, "oversized.png") ||
				strings.Contains(blocks[0].Text, exactPath)) {
				t.Fatal("both byte caps must keep the rejected images as staged paths")
			}
		})
	}
}

func TestUserQueuesAnAcpImageInsteadOfSteering(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	project := t.TempDir()
	registerAcpFixtureCLI(t, d, "image-steer-cli", acpImageWireFixture(2))
	release := holdAcpMCP(t, project)
	if err := os.Remove(filepath.Join(project, "acp-capture-mcp")); err != nil {
		t.Fatal(err)
	}
	id := newMachineACPSession(t, d, "", project)
	d.send(t, id, "hold image")
	w := d.watch(t, id)
	w.until(t, "CLI can accept a steer", func(tr *transcript) bool {
		return tr.running && lastItem(tr).Text == "Holding prompt"
	})
	pic := d.mustUpload(t, "photo.png", pngImage(t))
	steer := uuid.NewV7().String()
	d.must(t, http.MethodPost, sessionPath(id, "messages"), api.MessageInput{
		Id: steer, Text: "look", Attachments: new([]string{pic.ID}), Mode: new(api.Steer),
	}, nil, http.StatusAccepted)
	w.until(t, "image queued", queuedItem(steer))
	if _, err := fmt.Fprintln(release, "release"); err != nil {
		t.Fatal(err)
	}
	w.until(t, "image ran in a resumed process", answered("loaded: handled prompt"))
	if blocks := acpImageWire(t, project, "loaded"); len(blocks) != 2 || blocks[1].Type != "image" {
		t.Fatal("expected a native image after the running turn")
	}
}

func acpImageWireFixture(version int) string {
	fixture := acpSessionCLI
	switch version {
	case 1:
		fixture = strings.Replace(acpV1ControlsFixture(), `"resume":{}}`, `"resume":{}},"promptCapabilities":{"image":true}`, 1)
	case 2:
		fixture = strings.Replace(fixture, `"session":{"systemPrompt"`, `"session":{"prompt":{"image":{}},"systemPrompt"`, 1)
	}
	finish := `      printf '{"jsonrpc":"2.0","id":%s,"result":{"messageId":"user"}}\n' "$next"
      update '{"sessionUpdate":"state_update","state":"running"}'
      case "$request" in *'"text":"hold image"'*)
        update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"Holding prompt"}}'
        read -r release < acp-release ;;
      esac
      update '{"sessionUpdate":"agent_message_chunk","messageId":"answer","content":{"type":"text","text":"'"$phase"': handled prompt"}}'
      update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}'`
	if version == 1 {
		finish = `      update '{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"'"$phase"': handled prompt"}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next"`
	}
	return strings.Replace(fixture, `      text=${request#*'"text":"'}`,
		`      printf '%s\n' "$request" > "image-wire-$phase"
`+finish+`
      continue
      text=${request#*'"text":"'}`, 1)
}

type acpWireBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MimeType string `json:"mimeType"`
	Data     []byte `json:"data"`
}

func acpImageWire(t *testing.T, project, phase string) []acpWireBlock {
	t.Helper()
	var wire struct {
		Params struct {
			Prompt []acpWireBlock `json:"prompt"`
		} `json:"params"`
	}
	data, err := os.ReadFile(filepath.Join(project, "image-wire-"+phase))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	return wire.Params.Prompt
}
