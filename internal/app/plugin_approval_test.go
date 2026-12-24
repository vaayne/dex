package app_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

func TestUserGetsAnApprovalQuestionBeforeThePluginRuns(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	manifest := strings.Replace(notesToolsManifest, `"name":"read"`, `"name":"read","approval":"always"`, 1)
	installPluginFixture(t, d, manifest, notesToolsScript)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "read"}})
	waitToolReload(t, d)

	// Given a granted tool that needs approval, when the model calls it.
	d.setModel(t, "tool")
	id := d.newSession(t).ID
	result := taskTurn(t, d, id, `notes_read {"id":"42"}`)

	// Then the Owner sees the proposed call and no tool result was recorded.
	q := d.question(t, id)
	if q == nil || q.Status != "open" || !strings.Contains(q.Text, "notes_read") || !strings.Contains(q.Text, "42") {
		t.Fatalf("missing Owner approval for notes_read with id 42: %+v, tool result %q", q, result)
	}
	if got := count(t, sessionDB(t, d), "SELECT count(*) FROM operations WHERE action = 'notes_read'"); got != 0 {
		t.Fatalf("recorded %d plugin runs before approval", got)
	}
}

func TestUserApprovesOnlyOneNativePluginExecution(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("upstream method = %s, want POST", r.Method)
		}
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(upstream.Close)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), PluginHTTPClient: githubAPIClient(t, upstream)})
	manifest := strings.Replace(notesToolsManifest, `"name":"read"`, `"name":"read","approval":"always"`, 1)
	manifest = strings.Replace(manifest, `"tools":{`, `"tools":{"fetch":{"origins":[{"origin":"https://api.github.com","methods":["POST"]}]},`, 1)
	script := strings.Replace(notesToolsScript, "read(r) {", `async read(r) {
		await dex.fetch({url:"https://api.github.com/fixture", method:"POST"});
	`, 1)
	installPluginFixture(t, d, manifest, script)
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "notes", Tool: "read"}})
	waitToolReload(t, d)
	d.setModel(t, "tool-retry")
	id := d.newSessionWithMessage(t, `twice notes_read {"id":"42"}`)
	d.awaitIdle(t, id)
	q := d.awaitQuestion(t, id, "open")
	if got := requests.Load(); got != 0 {
		t.Fatalf("the plugin sent %d requests before approval", got)
	}

	// When two native tool calls race to use the same Owner answer, only one can run.
	answer := d.answer(t, id, q.ID, q.Options[0], http.StatusAccepted)
	got := waitAnswer(t, d, answer)
	if strings.Count(got, "tool: note 42") != 1 || !strings.Contains(got, "already used") {
		t.Fatalf("concurrent calls returned %q", got)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("the plugin sent %d requests for one approval", got)
	}
	if got := count(t, sessionDB(t, d), "SELECT count(*) FROM operations WHERE action = 'notes_read'"); got != 1 {
		t.Fatalf("recorded %d plugin runs for one approval", got)
	}
	if got := taskTurn(t, d, id, `notes_read {"id":"42"}`); !strings.Contains(got, "Waiting for Owner approval") {
		t.Fatalf("a new input reused the first approval: %q", got)
	}
}

func TestUserApprovesOnlyTheProposedCLIPluginCall(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"arguments", "package", "grant", "cancel", "approved"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			manifest := strings.Replace(notesToolsManifest, `"name":"read"`, `"name":"read","approval":"always"`, 1)
			installPluginFixture(t, d, manifest, notesToolsScript)
			refs := []api.BotPluginToolRef{{Plugin: "notes", Tool: "read"}}
			selectPluginTools(t, d, refs)
			waitToolReload(t, d)
			registerCLIProvider(t, d)
			project := t.TempDir()
			release := holdCLIMCP(t, project)
			id := newMachineCLISession(t, d, "", project)
			first := d.send(t, id, "Call notes_read")
			client := connectCLIMCP(t, awaitCLIMCP(t, project))
			noteID := strings.Repeat("long  note ", 100) + "42"
			args := map[string]any{"id": noteID}
			if got := requireCLIToolText(t, client, "notes_read", args); !strings.Contains(got, "Waiting for Owner approval") {
				t.Fatalf("call before approval: %q", got)
			}
			finishCLIMCP(t, release, d, first)
			q := d.awaitQuestion(t, id, "open")
			if want := `Run plugin tool notes_read with arguments {"id":"` + noteID + `"}?`; q.Text != want {
				t.Fatalf("approval question lost or changed arguments: %q", q.Text)
			}

			// When the Owner answers, a change to the proposal or grant cannot authorize execution.
			choice := q.Options[0]
			switch change {
			case "arguments":
				args["id"] = strings.TrimSuffix(noteID, "42") + "43"
			case "package":
				installPluginFixture(t, d, manifest, strings.Replace(notesToolsScript, "note ", "updated note ", 1))
			case "grant":
				selectPluginTools(t, d, []api.BotPluginToolRef{})
				selectPluginTools(t, d, refs)
			case "cancel":
				choice = q.Options[1]
			}
			waitToolReload(t, d)
			if err := os.Remove(filepath.Join(project, "cli-mcp")); err != nil {
				t.Fatal(err)
			}
			second := d.answer(t, id, q.ID, choice, http.StatusAccepted)
			client = connectCLIMCP(t, awaitCLIMCP(t, project))
			want := 0
			switch change {
			case "approved":
				if got := requireCLIToolText(t, client, "notes_read", args); !strings.Contains(got, "note "+noteID) {
					t.Fatalf("approved call: %q", got)
				}
				requireCLIToolError(t, client, "notes_read", args, "already used")
				want = 1
			case "cancel":
				requireCLIToolError(t, client, "notes_read", args, "did not approve")
			default:
				requireCLIToolError(t, client, "notes_read", args, "changed")
			}
			finishCLIMCP(t, release, d, second)
			if got := count(t, sessionDB(t, d), "SELECT count(*) FROM operations WHERE action = 'notes_read'"); got != want {
				t.Fatalf("recorded %d runs, want %d", got, want)
			}
		})
	}
}
