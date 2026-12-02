package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"uuid"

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
		return count(t, conn, "SELECT count(*) FROM task_tool_operations WHERE action = 'notes_file'")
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
	id := d.approve(t, a, first, first.ToolCallDigest, http.StatusAccepted)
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
	id = d.approve(t, a, second, second.ToolCallDigest, http.StatusAccepted)
	if answer := waitAnswer(t, d, id); strings.Count(answer, "tool: filed default/") != 1 || strings.Count(answer, "tool error:") != 1 {
		t.Fatalf("one approval must allow one of two calls: %q", answer)
	}
	if n := runs(); n != 2 {
		t.Fatalf("two calls with one approval ran %d times", n)
	}
	third := d.awaitQuestion(t, a, "open")

	// When the Owner changes the notes config while the Question waits, the approval does not apply.
	d.must(t, http.MethodPut, pluginSettings+"/notes/config", map[string]string{}, nil, http.StatusNoContent)
	id = d.approve(t, a, third, third.ToolCallDigest, http.StatusAccepted)
	if answer := waitAnswer(t, d, id); strings.Contains(answer, "tool: filed") {
		t.Fatalf("an approval of the old config allowed a call: %q", answer)
	}
	fourth := d.awaitQuestion(t, a, "open")
	if fourth.ID == third.ID || runs() != 2 {
		t.Fatalf("after a config change: question %+v, %d runs", fourth, runs())
	}

	// When the policy denies after the Owner was asked, the approval does not allow the call.
	setGuard(t, d, "deny")
	id = d.approve(t, a, fourth, fourth.ToolCallDigest, http.StatusAccepted)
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
	// When the policy asks about a direct bash call, Dex cannot show the Owner its full effect, so
	// it denies the call without a Question.
	d.setModel(t, "tool-retry")
	if answer := taskTurn(t, d, id, bash("asked")); runs() != 1 || !strings.Contains(answer, "cannot show") {
		t.Fatalf("an asked bash call: %q, %d runs", answer, runs())
	}
	if q := d.question(t, id); q != nil {
		t.Fatalf("a call that the Owner cannot review asked the Owner: %+v", q)
	}
	d.setModel(t, "tool")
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

// The comment policy asks the Owner before each github_comment call.
const (
	commentPolicyManifest = `{"apiVersion":1,"name":"reviewgate","version":"1",
"config":{"schema":{},"secrets":[]},
"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}},
"hooks":["toolBefore"],"toolBefore":{"tools":["github_comment"]}}`
	commentPolicyScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { toolBefore() { return { decision: "ask", reason: "Comments speak for the team." }; } },
};`
)

func installCommentPolicy(t *testing.T, d *dex) {
	t.Helper()
	in := api.PluginPackageInput{Package: new(zipForPluginTest(t, commentPolicyManifest, commentPolicyScript, false))}
	var preview struct {
		Digest      string         `json:"digest"`
		Permissions map[string]any `json:"permissions"`
	}
	d.must(t, http.MethodPost, pluginSettings+"/inspect", in, &preview)
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, preview.Permissions))}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/reviewgate/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
}

// approve answers a tool Question from the Session card, which sends the digest of the call that it shows.
func (d *dex) approve(t *testing.T, sessionID int64, q *questionView, digest string, want int) string {
	t.Helper()
	id := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", sessionID),
		map[string]string{"id": id, "text": q.Options[0], "answersQuestionId": q.ID, "toolCallDigest": digest}, nil, want)
	return id
}

type toolCallView struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
	Plugin    struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Digest  string `json:"digest"`
	} `json:"plugin"`
	Source struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"source"`
	Config       map[string]any `json:"config"`
	Secrets      []string       `json:"secrets"`
	FetchOrigins []string       `json:"fetchOrigins"`
}

func TestUserReviewsTheFullToolCallBeforeApprovingIt(t *testing.T) {
	t.Parallel()
	const apiToken = "synthetic-approval-preview-token"
	fake, upstream := newFakeGitHubComments(t, false)
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir, PluginHTTPClient: githubAPIClient(t, upstream)})
	conn := controlWriteDB(t, dataDir)
	runs := func() int {
		return count(t, conn, "SELECT count(*) FROM task_tool_operations WHERE action = 'github_comment'")
	}

	// Given a GitHub Source with a token, and a policy that asks the Owner before each comment.
	source := installGitHubTools(t, d, apiToken)
	d.must(t, http.MethodPut, pluginSettings+"/github/config", map[string]string{"repository": "acme/wide"}, nil, http.StatusNoContent)
	selectPlugins(t, d, "default", "github")
	installCommentPolicy(t, d)
	d.setModel(t, "tool-retry")
	id := d.newSession(t).ID
	// The body has meaningful spaces at both ends, tabs, blank lines, an em space and a zero-width space.
	body := "  Ship it\tnow  \n\n- [ ] keep   three spaces\u2003and\u200bmore  \n"
	args := map[string]any{"sourceId": source.Id, "pull": 7, "body": body}

	// When the model comments, the call does not run, and the Session asks the Owner.
	if answer := taskTurn(t, d, id, "github_comment "+taskJSON(t, args)); !strings.Contains(answer, "asked the Owner") {
		t.Fatalf("the model must end the turn for the Owner: %q", answer)
	}
	q := d.awaitQuestion(t, id, "open")

	// Then the Session shows the complete call: the exact arguments, the plugin, the Source and its
	// effective config, and the names of the secrets that the call gets, but no secret value.
	if q.Action != "tool" || !slices.Equal(q.Options, []string{"Allow github_comment once", "Deny"}) || strings.Contains(q.Text, "Ship it") {
		t.Fatalf("question: %+v", q)
	}
	sum := sha256.Sum256([]byte(q.ToolCall))
	if q.ToolCallDigest != hex.EncodeToString(sum[:]) {
		t.Fatalf("the digest must identify the shown call: %+v", q)
	}
	var call toolCallView
	if err := json.Unmarshal([]byte(q.ToolCall), &call); err != nil {
		t.Fatalf("the call must be JSON: %v\n%s", err, q.ToolCall)
	}
	if call.Tool != "github_comment" || call.Arguments["body"] != body || call.Arguments["pull"] != float64(7) || call.Arguments["sourceId"] != source.Id || len(call.Arguments) != 3 {
		t.Fatalf("the arguments must be the effective arguments: %+v", call.Arguments)
	}
	if call.Plugin.Name != "github" || call.Plugin.Version != "1.0.0" || call.Plugin.Digest == "" || call.Source.ID != source.Id || call.Source.Name != "Widgets" {
		t.Fatalf("the call must name the plugin and Source: %+v", call)
	}
	if call.Config["repository"] != "acme/widgets" || !slices.Equal(call.Secrets, []string{"webhookSecret", "token"}) || !slices.Equal(call.FetchOrigins, []string{"https://api.github.com"}) {
		t.Fatalf("the call must show its target: %+v", call)
	}
	// Invisible and non-ASCII spaces are escaped, so the Owner sees them.
	if !strings.Contains(q.ToolCall, `\u2003`) || !strings.Contains(q.ToolCall, `\u200b`) || strings.ContainsAny(q.ToolCall, "\u2003\u200b") {
		t.Fatalf("invisible characters must be visible: %s", q.ToolCall)
	}
	leaks := count(t, conn, "SELECT count(*) FROM questions WHERE instr(text || options_json || coalesce(approval, ''), ?) > 0", apiToken) +
		count(t, conn, "SELECT count(*) FROM submissions WHERE instr(content || coalesce(answer, ''), ?) > 0", apiToken)
	if strings.Contains(q.ToolCall, apiToken) || leaks != 0 {
		t.Fatalf("the secret leaked: %d rows", leaks)
	}

	// When the Owner picks Allow without the shown call, or with the digest of another call, nothing runs.
	for _, digest := range []string{"", strings.Repeat("0", 64)} {
		d.approve(t, id, q, digest, http.StatusConflict)
	}
	if d.awaitQuestion(t, id, "open").ID != q.ID || runs() != 0 || len(fake.seen()) != 0 {
		t.Fatalf("an approval without the review ran the call: %d runs", runs())
	}
	// And the Board offers only the answers that do not need the full call.
	var board struct {
		Sessions []struct {
			Question *struct {
				ID      string   `json:"id"`
				Options []string `json:"options"`
			} `json:"question"`
		} `json:"sessions"`
	}
	d.must(t, http.MethodGet, "/api/board/attention", nil, &board)
	offered := false
	for _, s := range board.Sessions {
		if s.Question != nil && s.Question.ID == q.ID {
			offered = true
			if !slices.Equal(s.Question.Options, []string{"Deny"}) {
				t.Fatalf("the Board offers an approval without the call: %+v", s.Question)
			}
		}
	}
	if !offered {
		t.Fatalf("the Board must show the Question: %+v", board)
	}

	// When the Owner approves the shown call, it runs once with the exact body.
	request := d.approve(t, id, q, q.ToolCallDigest, http.StatusAccepted)
	if answer := waitAnswer(t, d, request); !strings.HasPrefix(answer, "tool: ") || !strings.Contains(answer, "issuecomment-11") {
		t.Fatalf("the approved call: %q", answer)
	}
	calls := fake.seen()
	var sent map[string]any
	if len(calls) != 1 || calls[0].auth != "Bearer "+apiToken || json.Unmarshal([]byte(calls[0].body), &sent) != nil || sent["body"] != body {
		t.Fatalf("the call must post the reviewed body: %+v", calls)
	}
	if n := runs(); n != 1 {
		t.Fatalf("one approval ran %d calls", n)
	}
}
