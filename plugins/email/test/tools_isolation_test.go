package emailtest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func waitBotToolsReload(t *testing.T, d *mailDex, botID string) {
	t.Helper()
	eventually(t, "tools reload for "+botID, func() (bool, any) {
		var info struct {
			ReloadPending bool `json:"reloadPending"`
		}
		d.must(t, http.MethodGet, "/api/bots/"+botID+"/integrations", nil, &info)
		return !info.ReloadPending, info
	})
}

func botPluginTools(t *testing.T, d *mailDex, botID string) api.BotPluginToolList {
	t.Helper()
	var list api.BotPluginToolList
	d.must(t, http.MethodGet, "/api/bots/"+botID+"/integrations/plugin-tools", nil, &list)
	return list
}

func setBotTools(t *testing.T, d *mailDex, botID string, tools ...string) {
	t.Helper()
	refs := make([]api.BotPluginToolRef, 0, len(tools))
	for _, tool := range tools {
		refs = append(refs, api.BotPluginToolRef{Plugin: pluginName, Tool: tool})
	}
	var list api.BotPluginToolList
	d.must(t, http.MethodPut, "/api/bots/"+botID+"/integrations/plugin-tools", api.BotPluginToolSelection{Tools: refs}, &list)
	waitBotToolsReload(t, d, botID)
}

func TestUserKeepsEmailToolsRefusedIsolatedAndRevocable(t *testing.T) {
	// The Dex plugin VM budget is process-wide; keep full-host E2E cases sequential.
	fake, upstream := startFakeGmailServer(t)
	const alice = "alice@example.test"
	const bob = "bob@example.test"
	fake.addAccount("alice-token", alice)
	fake.addAccount("bob-token", bob)
	fake.seed(alice, fakeMessage{ID: "cached1", Subject: "Alice cached", Body: "Synthetic SECRET_CACHED_BODY_MARKER"})
	fake.seed(bob, fakeMessage{ID: "bob1", Subject: "Bob cached", Body: "Synthetic BOB_PRIVATE_BODY"})

	dataDir := t.TempDir()
	d := startMailDex(t, dataDir, upstream)
	installMailPlugin(t, d)
	botA := createBot(t, d, "Mail Tool Alice")
	botB := createBot(t, d, "Mail Tool Bob")
	conn := controlWriteDB(t, dataDir)
	subA := createMailSubscription(t, d, botA, alice, "alice-token", false, false)

	eventually(t, "alice baseline cached", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, subA.Id)
		return cursor.Phase == "ready" && lastError == "" && cachedMessageExists(dataDir, cursor.NS, "cached1"),
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	cursorA, _ := subscriptionCursor(t, conn, subA.Id)
	if n := countRows(t, conn, "SELECT count(*) FROM vault_entries WHERE kind = 'credential' AND name = ?", "plugin-tools/"+pluginName); n != 0 {
		t.Fatalf("tool module stored a credential row: %d", n)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM vault_entries WHERE kind = 'credential' AND name = ?", "plugin-source/"+subA.Id); n != 1 {
		t.Fatalf("subscription credential row count = %d", n)
	}

	// Manifest and effective tool permissions expose no tool credentials or network origin.
	list := botPluginTools(t, d, botA)
	if len(list.Tools) != 4 {
		t.Fatalf("tool catalog = %+v", list.Tools)
	}
	for _, tool := range list.Tools {
		if tool.Plugin != pluginName || tool.Enabled != true || tool.Selected {
			t.Fatalf("unexpected initial tool %+v", tool)
		}
		if tool.Permissions.Fetch != nil || len(tool.Permissions.Secrets) != 0 {
			t.Fatalf("tool declares network or secret permission: %+v", tool.Permissions)
		}
	}

	sessionA := mainSession(t, d, botA)
	sessionB := mainSession(t, d, botB)
	beforeRequests, _, _ := fake.snapshot()
	requestTotal := func(values map[string]int) int {
		total := 0
		for _, n := range values {
			total += n
		}
		return total
	}

	// Bot B has no grant, so the host refuses before the plugin runs.
	denied := taskTool(t, d, botB, sessionB, "mail_search", map[string]any{"query": "Alice"})
	if !strings.HasPrefix(denied, "tool error:") || strings.Contains(denied, "SECRET_CACHED_BODY_MARKER") {
		t.Fatalf("unauthorized Bot tool result: %q", denied)
	}
	if requestTotal(beforeRequests) != requestTotal(mustSnapshot(fake)) {
		t.Fatal("unauthorized tool call reached the Gmail upstream")
	}

	// Grant all tools to Bot A. Every handler refuses before reading cached mail.
	setBotTools(t, d, botA, "search", "read", "send", "reply")
	selected := botPluginTools(t, d, botA)
	for _, tool := range selected.Tools {
		if !tool.Selected {
			t.Fatalf("grant not saved for %s", tool.Tool)
		}
	}
	beforeRequests, _, _ = fake.snapshot()
	refusedCalls := []struct {
		name string
		args map[string]any
	}{
		{"mail_search", map[string]any{"query": "SECRET_CACHED_BODY_MARKER"}},
		{"mail_read", map[string]any{"message": "cached1", "offset": 0}},
		{"mail_send", map[string]any{"to": []string{"bob@example.test"}, "subject": "No send", "body": "Must not send"}},
		{"mail_reply", map[string]any{"message": "cached1", "body": "Must not reply"}},
	}
	for _, call := range refusedCalls {
		got := taskTool(t, d, botA, sessionA, call.name, call.args)
		if !strings.Contains(got, "unavailable in the installed package") || strings.Contains(got, "SECRET_CACHED_BODY_MARKER") {
			t.Fatalf("%s result = %q", call.name, got)
		}
	}
	selfAsserted := taskTool(t, d, botA, sessionA, "mail_search", map[string]any{"query": "x", "botId": botB, "account": bob})
	if !strings.HasPrefix(selfAsserted, "tool error:") || !strings.Contains(selfAsserted, "unknown field") ||
		strings.Contains(selfAsserted, "SECRET_CACHED_BODY_MARKER") {
		t.Fatalf("self-asserted identity schema result = %q", selfAsserted)
	}
	if got := requestTotal(mustSnapshot(fake)); got != requestTotal(beforeRequests) {
		t.Fatalf("authorized refused tools reached Gmail: before=%d after=%d", requestTotal(beforeRequests), got)
	}
	if fake.sendCount() != 0 {
		t.Fatalf("send endpoint called: %d", fake.sendCount())
	}

	// The same grant is available to an Automation on the same Bot and still
	// refuses because the host supplies no trusted subscription scope per call.
	setBotModel(t, d, botA, "tool")
	var routine struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots/"+botA+"/automations", map[string]any{
		"name":     "Mail search automation",
		"prompt":   `mail_search {"query":"SECRET_CACHED_BODY_MARKER"}`,
		"timeZone": "UTC",
		"session":  "new",
		"enabled":  true,
		"schedule": map[string]any{"kind": "daily", "time": "09:00"},
	}, &routine, http.StatusCreated)
	var run struct {
		SessionID int64  `json:"sessionId"`
		Status    string `json:"status"`
	}
	d.must(t, http.MethodPost, "/api/bots/"+botA+"/automations/"+routine.ID+"/run", nil, &run, http.StatusAccepted)
	if run.SessionID == 0 {
		t.Fatalf("automation run = %+v", run)
	}
	automationAnswer := waitAssistant(t, d, botA, run.SessionID, "")
	if !strings.Contains(automationAnswer, "unavailable in the installed package") || strings.Contains(automationAnswer, "SECRET_CACHED_BODY_MARKER") {
		t.Fatalf("automation tool result = %q", automationAnswer)
	}
	if got := requestTotal(mustSnapshot(fake)); got != requestTotal(beforeRequests) {
		t.Fatalf("automation tool call reached Gmail: before=%d after=%d", requestTotal(beforeRequests), got)
	}

	// Granting a tool to a Bot without the subscription still refuses because the
	// host passes no trusted per-call scope; self-reported account/bot arguments do not help.
	setBotTools(t, d, botB, "search")
	grantedB := taskTool(t, d, botB, sessionB, "mail_search", map[string]any{"query": "Bob"})
	if !strings.Contains(grantedB, "unavailable in the installed package") || strings.Contains(grantedB, "BOB_PRIVATE_BODY") || strings.Contains(grantedB, "SECRET_CACHED_BODY_MARKER") {
		t.Fatalf("granted Bot B without subscription scope result = %q", grantedB)
	}

	// Revoking the grant removes the Tool; the cached body still must not leak.
	setBotTools(t, d, botA)
	revoked := taskTool(t, d, botA, sessionA, "mail_search", map[string]any{"query": "SECRET"})
	if !strings.HasPrefix(revoked, "tool error:") || strings.Contains(revoked, "SECRET_CACHED_BODY_MARKER") || strings.Contains(revoked, "unavailable in the installed package") {
		t.Fatalf("revoked tool result = %q", revoked)
	}
	if got := cachedBody(t, dataDir, cursorA.NS, "cached1"); !strings.Contains(got, "SECRET_CACHED_BODY_MARKER") {
		t.Fatalf("test fixture cache unexpectedly changed: %q", got)
	}

	// Re-grant and delete the subscription. Dex keeps the plugin cache files, but
	// the Tool still has no trusted subscription scope and cannot return them.
	setBotTools(t, d, botA, "search", "read")
	d.must(t, http.MethodDelete, "/api/settings/events/"+subA.Id, nil, nil, http.StatusNoContent)
	afterDelete := taskTool(t, d, botA, sessionA, "mail_search", map[string]any{"query": "SECRET"})
	if !strings.Contains(afterDelete, "unavailable in the installed package") || strings.Contains(afterDelete, "SECRET_CACHED_BODY_MARKER") {
		t.Fatalf("deleted subscription leaked cache through Tool: %q", afterDelete)
	}
	if !cachedMessageExists(dataDir, cursorA.NS, "cached1") {
		t.Fatal("host fixture expectation changed: cache was physically deleted with the subscription")
	}

	// A second account uses a different cache namespace. Swapping its credential
	// to another account fails before writing or reading across accounts.
	subB := createMailSubscription(t, d, botB, bob, "bob-token", false, false)
	eventually(t, "bob baseline cached separately", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, subB.Id)
		return cursor.Phase == "ready" && lastError == "" && cachedMessageExists(dataDir, cursor.NS, "bob1"),
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	cursorB, _ := subscriptionCursor(t, conn, subB.Id)
	if cursorB.NS == cursorA.NS {
		t.Fatal("two accounts share a cache namespace")
	}
	if slices.Contains(cachedMetaIDs(t, dataDir, cursorB.NS), "cached1") || slices.Contains(cachedMetaIDs(t, dataDir, cursorA.NS), "bob1") {
		t.Fatalf("caches crossed namespaces: A=%v B=%v", cachedMetaIDs(t, dataDir, cursorA.NS), cachedMetaIDs(t, dataDir, cursorB.NS))
	}
	setSubscriptionToken(t, d, subB.Id, "alice-token")
	forcePoll(t, conn, subB.Id)
	eventually(t, "cross-account credential refused", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, subB.Id)
		return lastError != "" && cursor.NS == cursorB.NS && cursor.HistoryID == cursorB.HistoryID &&
				cachedMessageExists(dataDir, cursorB.NS, "bob1") && !cachedMessageExists(dataDir, cursorB.NS, "cached1"),
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if fake.sendCount() != 0 {
		t.Fatalf("captured send calls during tool tests: %d", fake.sendCount())
	}
}

func mustSnapshot(fake *fakeGmail) map[string]int {
	requests, _, _ := fake.snapshot()
	return requests
}
