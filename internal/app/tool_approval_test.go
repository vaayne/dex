package app_test

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

// The guard policy covers notes_file and bash. Its config mode is the decision, or a failure. A
// bash command with "forbidden" is denied. The policy gets no secrets and no network access.
const (
	guardManifest = `{"apiVersion":1,"name":"guard","version":"1",
"config":{"schema":{"type":"object","properties":{"mode":{"type":"string"}}},"secrets":[]},
"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}},
"hooks":["toolBefore"],"toolBefore":{"tools":["notes_file","bash"]}}`
	guardScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { async toolBefore(r) {
    if (r.type !== "toolBefore" || r.botId !== "default" || r.secrets !== undefined || typeof r.arguments !== "object") throw new Error("bad request");
    let reached = false;
    try { await dex.fetch({ url: "https://example.com/" }); reached = true; } catch {}
    if (reached) throw new Error("fetch ran");
    const mode = r.config.mode ?? "ask";
    if (mode === "throw") throw new Error("policy failed");
    if (mode === "spin") while (true) {}
    if (mode === "bad") return { decision: "maybe" };
    if (String(r.arguments.command ?? "").includes("forbidden")) return { decision: "deny", reason: "No forbidden commands." };
    return { decision: mode, reason: "Check " + r.tool + " first." };
  } },
};`
)

func installGuard(t *testing.T, d *dex, mode string) {
	t.Helper()
	in := api.PluginPackageInput{Package: new(zipForPluginTest(t, guardManifest, guardScript, false))}
	var preview struct {
		Digest      string         `json:"digest"`
		Permissions map[string]any `json:"permissions"`
	}
	d.must(t, http.MethodPost, pluginSettings+"/inspect", in, &preview)
	// The Owner confirms which tool calls the policy decides.
	if hooks, _ := preview.Permissions["hooks"].([]any); !slices.Equal(hooks, []any{"toolBefore"}) {
		t.Fatalf("the Owner must confirm the policy: %+v", preview.Permissions)
	}
	if tools, _ := preview.Permissions["toolPolicies"].([]any); !slices.Equal(tools, []any{"notes_file", "bash"}) {
		t.Fatalf("the Owner must confirm the tools of the policy: %+v", preview.Permissions)
	}
	unconfirmed := maps.Clone(preview.Permissions)
	unconfirmed["toolPolicies"] = []string{"bash"}
	if status, raw := d.call(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, unconfirmed))}); status != http.StatusConflict {
		t.Fatalf("an unconfirmed policy must fail the install: %d %s", status, raw)
	}
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, preview.Permissions))}, nil)
	setGuard(t, d, mode)
	d.must(t, http.MethodPut, pluginSettings+"/guard/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
}

func setGuard(t *testing.T, d *dex, mode string) {
	t.Helper()
	d.must(t, http.MethodPut, pluginSettings+"/guard/config", map[string]string{"mode": mode}, nil, http.StatusNoContent)
}

const allowNotes = "Allow notes_file once"

func TestUserApprovesAnAskedToolCallOnceInItsOwnSession(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	cfg := app.Config{DataDir: dataDir}
	d := startDexWith(t, cfg)
	conn := controlWriteDB(t, dataDir)
	runs := func() int {
		return count(t, conn, "SELECT count(*) FROM operations WHERE action = 'notes_file'")
	}

	// Given a notes tool and a policy that asks the Owner before each notes call.
	notes := installNotes(t, d, "notes", "file", "filed", "Alpha")
	selectPlugins(t, d, "default", "notes")
	installGuard(t, d, "ask")
	d.setModel(t, "tool-retry")
	a := d.newSession(t).ID
	call := "notes_file " + taskJSON(t, map[string]any{"sourceId": notes[0].Id})

	// When the model in Session A calls the tool, the call does not run, and A gets a Question.
	if answer := taskTurn(t, d, a, call); !strings.HasPrefix(answer, "tool error:") || !strings.Contains(answer, "asked the Owner") {
		t.Fatalf("the model must end the turn for the Owner: %q", answer)
	}
	first := d.awaitQuestion(t, a, "open")
	if !slices.Equal(first.Options, []string{allowNotes, "Deny"}) || !strings.Contains(first.Text, "notes_file") || !strings.Contains(first.Text, "Check notes_file first.") {
		t.Fatalf("question: %+v", first)
	}
	// And the same call in Session B of the same Bot does not run and gets its own Question.
	b := d.newSession(t).ID
	if b == a {
		t.Fatal("a second Session is required")
	}
	if answer := taskTurn(t, d, b, call); !strings.HasPrefix(answer, "tool error:") {
		t.Fatalf("session B: %q", answer)
	}
	if q := d.awaitQuestion(t, b, "open"); q.ID == first.ID {
		t.Fatal("session B shares the Question of A")
	}
	if n := runs(); n != 0 {
		t.Fatalf("an unapproved call ran %d times", n)
	}

	// When Dex restarts and the Owner approves in A, the model's retry runs once.
	d.stop()
	d = startDexWith(t, cfg)
	id := d.answer(t, a, first.ID, allowNotes, http.StatusAccepted)
	if answer := waitAnswer(t, d, id); !strings.HasPrefix(answer, "tool: filed default/") {
		t.Fatalf("the approved retry: %q", answer)
	}
	if n := runs(); n != 1 {
		t.Fatalf("an approved call ran %d times", n)
	}
	d.awaitNoQuestion(t, a)

	// Then the next same call asks again, and B still cannot run it.
	if answer := taskTurn(t, d, a, call); !strings.HasPrefix(answer, "tool error:") {
		t.Fatalf("a used approval allowed another call: %q", answer)
	}
	second := d.awaitQuestion(t, a, "open")
	if answer := taskTurn(t, d, b, call); !strings.HasPrefix(answer, "tool error:") || !strings.Contains(answer, "Question") {
		t.Fatalf("session B with an open Question: %q", answer)
	}
	if n := runs(); n != 1 {
		t.Fatalf("calls without a new approval ran: %d", n)
	}

	// When the model makes the same call twice in one message after an approval, one call runs and
	// the other asks again.
	if answer := taskTurn(t, d, a, "twice "+call); strings.Count(answer, "tool error:") != 2 {
		t.Fatalf("calls with an open Question: %q", answer)
	}
	id = d.answer(t, a, second.ID, allowNotes, http.StatusAccepted)
	if answer := waitAnswer(t, d, id); strings.Count(answer, "tool: filed default/") != 1 || strings.Count(answer, "tool error:") != 1 {
		t.Fatalf("one approval must allow one of two calls: %q", answer)
	}
	if n := runs(); n != 2 {
		t.Fatalf("two calls with one approval ran %d times", n)
	}
	third := d.awaitQuestion(t, a, "open")

	// When the Owner changes the notes config while the Question waits, the approval does not apply.
	d.must(t, http.MethodPut, pluginSettings+"/notes/config", map[string]string{}, nil, http.StatusNoContent)
	id = d.answer(t, a, third.ID, allowNotes, http.StatusAccepted)
	if answer := waitAnswer(t, d, id); strings.Contains(answer, "tool: filed") {
		t.Fatalf("an approval of the old config allowed a call: %q", answer)
	}
	fourth := d.awaitQuestion(t, a, "open")
	if fourth.ID == third.ID || runs() != 2 {
		t.Fatalf("after a config change: question %+v, %d runs", fourth, runs())
	}

	// When the policy denies after the Owner was asked, the approval does not allow the call.
	setGuard(t, d, "deny")
	id = d.answer(t, a, fourth.ID, allowNotes, http.StatusAccepted)
	if answer := waitAnswer(t, d, id); strings.Contains(answer, "tool: filed") || !strings.Contains(answer, "Check notes_file first.") {
		t.Fatalf("a deny must win over an approval: %q", answer)
	}
	if n := runs(); n != 2 {
		t.Fatalf("a denied call ran: %d", n)
	}
	d.awaitNoQuestion(t, a)
	if status := questionStatus(t, conn, fourth.ID); status != "consumed" {
		t.Fatalf("a settled answer must close its approval: %s", status)
	}
}

func TestUserDoesNotGetApprovalForForbiddenBoundRoutineNotification(t *testing.T) {
	t.Parallel()
	// Given a policy that asks before sending and denies publishing.
	data := t.TempDir()
	d := startDex(t, data, "")
	const manifest = `{"apiVersion":1,"name":"notify-guard","version":"1",
"config":{"schema":{"type":"object"},"secrets":[]},"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}},
"hooks":["toolBefore"],"toolBefore":{"tools":["notify_user","artifact_publish"]}}`
	const script = `globalThis.dexPlugin = { webhook() { return { response: { status: 204 }, events: [] }; }, hooks: { toolBefore(r) {
	  if (r.tool === "artifact_publish") return { decision: "deny", reason: "Publishing is blocked by policy." };
	  return { decision: "ask", reason: "Check this notification first." };
	} } };`
	pkg := new(zipForPluginTest(t, manifest, script, false))
	var preview struct {
		Digest      string         `json:"digest"`
		Permissions map[string]any `json:"permissions"`
	}
	d.must(t, http.MethodPost, pluginSettings+"/inspect", api.PluginPackageInput{Package: pkg}, &preview)
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: pkg, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, preview.Permissions))}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/notify-guard/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	d.setModel(t, "tool-retry")
	main := d.mainSession(t)
	telegramSource(t, data, "report.txt", []byte("fixture report"))
	conn := sessionDB(t, d)
	run := func(prompt string) string {
		t.Helper()
		body := boundRoutine(main, prompt)
		body["notification"] = map[string]string{"mode": "none"}
		var routine automationInfo
		d.must(t, http.MethodPost, routinesPath, body, &routine, http.StatusCreated)
		started := d.runNow(t, routine.ID)
		settledRoutine(t, d, routine.ID, started.ID)
		return waitResultSubmission(t, conn, started.ID, "done").answer
	}

	// A bound run cannot request approval for a send it is not allowed to perform.
	answer := run(`notify_user {"content":"Ready","artifactId":"report","version":1}`)
	if q := d.question(t, main); q != nil {
		t.Fatalf("forbidden send created an approval: %+v", q)
	}
	if !strings.Contains(answer, "artifact_publish") {
		t.Fatalf("expected the send permission denial, got %q", answer)
	}

	// Publishing is a separate action and still goes through the plugin policy.
	if answer := run(`artifact_publish {"path":"report.txt"}`); !strings.Contains(answer, "Publishing is blocked by policy.") {
		t.Fatalf("publish did not receive the policy denial: %q", answer)
	}
	if got := listArtifacts(t, d, "default"); len(got) != 0 {
		t.Fatalf("a forbidden call published artifacts: %+v", got)
	}

	// The same policy can ask about an allowed user's send, then permit the approved retry.
	if answer := taskTurn(t, d, main, `notify_user {"content":"Owner notice","final":false}`); !strings.Contains(answer, "asked the Owner") {
		t.Fatalf("authorized send did not ask for approval: %q", answer)
	}
	q := d.awaitQuestion(t, main, "open")
	if !strings.Contains(q.Text, "Check this notification first.") || !slices.Contains(q.Options, "Allow notify_user once") {
		t.Fatalf("wrong approval question: %+v", q)
	}
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE channel = 'web'`); n != 0 {
		t.Fatalf("queued %d notifications before approval", n)
	}
	id := d.answer(t, main, q.ID, "Allow notify_user once", http.StatusAccepted)
	if answer := waitAnswer(t, d, id); !strings.Contains(answer, "Queued via Outbox") {
		t.Fatalf("approved send did not queue: %q", answer)
	}
	if n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND body = 'Owner notice'`); n != 1 {
		t.Fatalf("approved send queued %d notices, want 1", n)
	}
}

func TestUserToolPolicyDeniesFailuresAndNestedCalls(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir})
	work := t.TempDir()
	marks := filepath.Join(work, "runs")
	runs := func() int {
		data, err := os.ReadFile(marks)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.Count(string(data), "\n")
	}
	bash := func(word string) string {
		return "bash " + taskJSON(t, map[string]string{"command": fmt.Sprintf("echo %s >> '%s'", word, marks)})
	}
	nested := func(word string) string {
		return "codemode " + taskJSON(t, map[string]string{"code": fmt.Sprintf("return await tools.bash({command: %q});", fmt.Sprintf("echo %s >> '%s'", word, marks))})
	}

	// Given a policy for bash that allows calls.
	installGuard(t, d, "allow")
	d.setModel(t, "tool-retry")
	id := d.newSession(t).ID
	if answer := taskTurn(t, d, id, bash("allowed")); !strings.HasPrefix(answer, "tool:") || runs() != 1 {
		t.Fatalf("an allowed call: %q, %d runs", answer, runs())
	}

	// When the policy denies the arguments, fails, runs too long, or returns an invalid decision, the call does not run.
	for _, c := range []struct{ mode, word, reason string }{
		{"allow", "forbidden", "No forbidden commands."},
		{"throw", "thrown", "policy"},
		{"spin", "slow", "policy"},
		{"bad", "invalid", "policy"},
	} {
		setGuard(t, d, c.mode)
		if answer := taskTurn(t, d, id, bash(c.word)); !strings.HasPrefix(answer, "tool error:") || !strings.Contains(answer, c.reason) {
			t.Fatalf("%s: %q", c.mode, answer)
		}
		if n := runs(); n != 1 {
			t.Fatalf("%s: a call ran without an allow: %d", c.mode, n)
		}
	}

	// When code mode calls bash, the policy decides the nested call too. An ask denies it without a Question.
	setGuard(t, d, "allow")
	d.setModel(t, "tool")
	if answer := taskTurn(t, d, id, nested("forbidden")); runs() != 1 {
		t.Fatalf("a denied nested call ran: %q", answer)
	}
	setGuard(t, d, "ask")
	if answer := taskTurn(t, d, id, nested("asked")); runs() != 1 || !strings.Contains(answer, "directly") {
		t.Fatalf("an asked nested call: %q, %d runs", answer, runs())
	}
	if q := d.question(t, id); q != nil {
		t.Fatalf("a nested call asked the Owner: %+v", q)
	}
	setGuard(t, d, "allow")
	if answer := taskTurn(t, d, id, nested("nested")); runs() != 2 {
		t.Fatalf("an allowed nested call: %q, %d runs", answer, runs())
	}

	// When the Owner disables the policy, it does not decide calls.
	setGuard(t, d, "throw")
	d.must(t, http.MethodPut, pluginSettings+"/guard/enabled", map[string]bool{"enabled": false}, nil, http.StatusNoContent)
	d.setModel(t, "tool-retry")
	if answer := taskTurn(t, d, id, bash("free")); !strings.HasPrefix(answer, "tool:") || runs() != 3 {
		t.Fatalf("a disabled policy decided a call: %q, %d runs", answer, runs())
	}
}

func TestUserTaskSessionAskWithVaultValueCreatesNoApproval(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	conn := sessionDB(t, d)
	const fixture = "synthetic-approval-fixture-7f3a"
	marks := filepath.Join(t.TempDir(), "runs")

	// Given a Task delivery Session, a Vault value, and a policy that asks the Owner before bash.
	d.must(t, http.MethodPut, "/api/bots/default/vault", map[string]string{
		"scope": "agent", "name": "APPROVAL_FIXTURE", "value": fixture,
	}, nil)
	d.setModel(t, "echo")
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Vault approval", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	var detail struct {
		Task struct {
			ResponsibleSessionID int64 `json:"responsibleSessionId"`
		} `json:"task"`
	}
	d.must(t, http.MethodGet, "/api/tasks/"+task.Key, nil, &detail)
	waitQuiet(t, conn)
	installGuard(t, d, "ask")
	d.setModel(t, "tool-retry")

	// When the model asks to run a command that contains the Vault value.
	call := "bash " + taskJSON(t, map[string]string{"command": fmt.Sprintf("echo %s >> '%s'", fixture, marks)})
	answer := taskTurn(t, d, detail.Task.ResponsibleSessionID, call)

	// Then the call gets a generic refusal, and no Question or notice contains the value.
	if !strings.Contains(answer, "known Vault value") || strings.Contains(answer, fixture) || strings.Contains(answer, "asked the Owner") {
		t.Fatalf("the secret-bearing call did not receive a generic refusal: %q", answer)
	}
	if n := count(t, conn, "SELECT count(*) FROM questions"); n != 0 {
		t.Fatalf("a secret-bearing call created %d Questions", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE instr(body, ?) > 0", fixture); n != 0 {
		t.Fatalf("a secret-bearing call created %d notices with the value", n)
	}
	if _, err := os.Stat(marks); !os.IsNotExist(err) {
		t.Fatalf("the refused call ran: %v", err)
	}
}
