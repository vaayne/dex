package main

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

func TestSessionActivityGroupingAndPillPriority(t *testing.T) {
	t.Parallel()
	now := int64(10 * time.Minute / time.Millisecond)
	oneMinAgo := now - 2*time.Minute.Milliseconds()
	fiveMinAgo := now - 5*time.Minute.Milliseconds()
	stalledDeadline := now - time.Minute.Milliseconds()
	parentTitle := "Parent release"
	oneMonitor := 1
	twoMonitors := 2

	board := &api.BoardAttention{
		Recent: []api.BoardRecentSession{
			{BotId: "ops", Id: 10, Title: "Eligible done"},
			{BotId: "ops", Id: 30, Title: "Visited live title"},
		},
		Sessions: []api.BoardAttentionSession{
			// Main session waiting for Owner: keeps real ID and routes to /b/<botID>.
			{BotId: "default", Id: 100, Main: true, Title: "Ignored main title", State: api.BoardAttentionSessionStateAttention, Since: &oneMinAgo},
			{BotId: "ops", Id: 2, Title: "Child failure", ParentTitle: &parentTitle, State: api.BoardAttentionSessionStateFailed, Since: &fiveMinAgo},
			{BotId: "ops", Id: 3, Title: "Stalled worker", State: api.BoardAttentionSessionStateRunning, Busy: true, StalledAt: &stalledDeadline, LastActivityAt: &fiveMinAgo, Since: &fiveMinAgo},
			{BotId: "ops", Id: 4, Title: "Offline worker", State: api.BoardAttentionSessionStateOffline, Since: &oneMinAgo},
			// Main session with active monitor enters running with "1 monitor".
			{BotId: "coder", Id: 101, Main: true, Title: "Coder main", State: api.BoardAttentionSessionStateRunning, Busy: false, ActiveMonitors: &oneMonitor, Since: &oneMinAgo},
			// Main session that is busy without monitors stays out of running.
			{BotId: "default", Id: 102, Main: true, Title: "Busy main", State: api.BoardAttentionSessionStateRunning, Busy: true, Since: &oneMinAgo},
			// Non-main non-busy session holding 2 monitors shows "2 monitors".
			{BotId: "coder", Id: 5, Title: "Watch deploy", State: api.BoardAttentionSessionStateRunning, Busy: false, ActiveMonitors: &twoMonitors, Since: &oneMinAgo},
			// Queued non-main session enters running.
			{BotId: "coder", Id: 6, Title: "Queued task", State: api.BoardAttentionSessionStateQueued, Since: &oneMinAgo},
			// Eligible non-main done session enters unreadDone.
			{BotId: "ops", Id: 10, Title: "Eligible done", State: api.BoardAttentionSessionStateDone, Since: &oneMinAgo},
			// Ineligible done session stays out of unreadDone.
			{BotId: "ops", Id: 11, Title: "Ineligible done", State: api.BoardAttentionSessionStateDone, Since: &oneMinAgo},
			// Main done session stays out of unreadDone.
			{BotId: "ops", Id: 12, Main: true, Title: "Main done", State: api.BoardAttentionSessionStateDone, Since: &oneMinAgo},
		},
	}

	visits := []recentVisit{
		{sessionKey: sessionKey{"ops", 10}, Title: "Occupied by unreadDone", At: 100},
		{sessionKey: sessionKey{"ops", 20}, Title: "Current session", At: 99},
		{sessionKey: sessionKey{"ops", 30}, Title: "Old title", At: 98},
		{sessionKey: sessionKey{"ops", 31}, Title: "Visit 2", At: 97},
		{sessionKey: sessionKey{"ops", 32}, Title: "Visit 3", At: 96},
		{sessionKey: sessionKey{"ops", 33}, Title: "Visit 4", At: 95},
		{sessionKey: sessionKey{"ops", 34}, Title: "Visit 5", At: 94},
		{sessionKey: sessionKey{"ops", 35}, Title: "Visit 6 (trimmed)", At: 93},
	}

	view := sessionActivity(board, nil, now, visits, sessionKey{"ops", 20})

	if len(view.needs) != 2 {
		t.Fatalf("needs = %+v, want the Main wait and the failed child", view.needs)
	}
	if view.needs[0].BotID != "default" || view.needs[0].ID != 100 || !view.needs[0].main || view.needs[0].title != "Main" {
		t.Fatalf("main needs row = %+v, want real ID 100 and main=true", view.needs[0])
	}
	if got := view.needs[0].route(); got != (nativeRoute{kind: routeChat, botID: "default"}) {
		t.Fatalf("main row route() = %+v, want /b/default", got)
	}
	var foundChild bool
	for _, row := range view.needs {
		if row.BotID == "ops" && row.ID == 2 {
			foundChild = true
			if row.parentTitle != parentTitle || !row.unread {
				t.Fatalf("child failed row = %+v, want parentTitle=%q unread=true", row, parentTitle)
			}
			if got := row.route(); got != (nativeRoute{kind: routeChat, botID: "ops", sessionID: 2}) {
				t.Fatalf("child row route() = %+v, want /b/ops/s/2", got)
			}
		}
	}
	if !foundChild {
		t.Fatal("penetrated child failed session missing from Needs you")
	}

	if len(view.running) != 5 {
		t.Fatalf("running = %+v, want 5 items", view.running)
	}
	monitorTexts := map[int64]string{}
	for _, row := range view.running {
		monitorTexts[row.ID] = row.text
	}
	if monitorTexts[101] != "1 monitor" || monitorTexts[5] != "2 monitors" || monitorTexts[6] != "Queued" {
		t.Fatalf("running texts = %+v, want 101:'1 monitor', 5:'2 monitors', 6:'Queued'", monitorTexts)
	}

	if len(view.unreadDone) != 1 || view.unreadDone[0].ID != 10 || !view.unreadDone[0].unread {
		t.Fatalf("unreadDone = %+v, want only the eligible done session", view.unreadDone)
	}

	if len(view.recent) != 5 || view.recent[0].ID != 30 || view.recent[0].Title != "Visited live title" || view.recent[4].ID != 34 {
		t.Fatalf("recent = %+v, want 5 visit items starting with id 30 ('Visited live title') and ending with 34", view.recent)
	}

	// Pill priority: needs > running > unread > idle.
	if view.pill.tone != pillToneNeeds || view.pill.count != 1 || view.pill.text != "1 needs you" {
		t.Fatalf("pill = %+v, want needs(1)", view.pill)
	}
	if view.label != "Sessions: 1 needs you, 5 running, 1 unread" {
		t.Fatalf("label = %q", view.label)
	}

	runningOnly := sessionActivity(&api.BoardAttention{
		Sessions: []api.BoardAttentionSession{{BotId: "coder", Id: 5, Title: "Run", State: api.BoardAttentionSessionStateRunning, Busy: true, Since: &oneMinAgo}},
	}, nil, now, nil, sessionKey{})
	if runningOnly.pill.tone != pillToneRunning || runningOnly.pill.count != 1 || runningOnly.pill.text != "1 running" || runningOnly.label != "Sessions: 1 running" {
		t.Fatalf("running pill = %+v, label = %q", runningOnly.pill, runningOnly.label)
	}

	unreadOnly := sessionActivity(&api.BoardAttention{
		Recent:   []api.BoardRecentSession{{BotId: "ops", Id: 10, Title: "Done"}},
		Sessions: []api.BoardAttentionSession{{BotId: "ops", Id: 10, Title: "Done", State: api.BoardAttentionSessionStateDone, Since: &oneMinAgo}},
	}, nil, now, nil, sessionKey{})
	if unreadOnly.pill.tone != pillToneUnread || unreadOnly.pill.count != 1 || unreadOnly.pill.text != "1 unread" || unreadOnly.label != "Sessions: 1 unread" {
		t.Fatalf("unread pill = %+v, label = %q", unreadOnly.pill, unreadOnly.label)
	}

	idle := sessionActivity(&api.BoardAttention{}, nil, now, nil, sessionKey{})
	if idle.pill.tone != pillToneIdle || idle.pill.count != 0 || idle.pill.text != "" || idle.label != "Sessions" {
		t.Fatalf("idle pill = %+v, label = %q", idle.pill, idle.label)
	}
}

func TestSessionActivityCompactTextAndDisambiguator(t *testing.T) {
	t.Parallel()
	now := int64(10 * time.Minute / time.Millisecond)
	twoMinAgo := now - 2*time.Minute.Milliseconds()
	oneMonitor := 1

	board := &api.BoardAttention{
		Recent: []api.BoardRecentSession{
			{BotId: "ops", Id: 10, Title: "Deploy"},
			{BotId: "ops", Id: 11, Title: "Watch"},
		},
		Sessions: []api.BoardAttentionSession{
			{BotId: "ops", Id: 1, Title: "Fresh run", State: api.BoardAttentionSessionStateRunning, Busy: true, Since: &now},
			{BotId: "ops", Id: 10, Title: "Deploy", State: api.BoardAttentionSessionStateDone, Since: &twoMinAgo},
			// Done with active monitor stays only in running, not unreadDone.
			{BotId: "ops", Id: 11, Title: "Watch", State: api.BoardAttentionSessionStateDone, Busy: false, ActiveMonitors: &oneMonitor, Since: &twoMinAgo},
		},
	}
	visits := []recentVisit{
		{sessionKey: sessionKey{"ops", 20}, Title: "Deploy", At: 100},
		{sessionKey: sessionKey{"coder", 21}, Title: "Deploy", At: 99},
	}

	view := sessionActivity(board, nil, now, visits, sessionKey{})
	if len(view.running) != 2 {
		t.Fatalf("running = %+v, want 2 items", view.running)
	}
	runningTexts := map[int64]string{}
	for _, row := range view.running {
		runningTexts[row.ID] = row.text
	}
	if runningTexts[1] != "" || runningTexts[11] != "1 monitor" {
		t.Fatalf("running texts = %+v, want 1:'', 11:'1 monitor'", runningTexts)
	}
	if len(view.unreadDone) != 1 || view.unreadDone[0].ID != 10 || view.unreadDone[0].text != "2m" || view.unreadDone[0].disambiguator != "#10" {
		t.Fatalf("unreadDone = %+v, want id 10 with text '2m' and disambiguator '#10'", view.unreadDone)
	}
	if len(view.recent) != 2 || view.recent[0].disambiguator != "#20" || view.recent[1].disambiguator != "" {
		t.Fatalf("recent = %+v, want ops#20 disambiguated and coder#21 empty", view.recent)
	}
}

func TestSessionActivityDisambiguatesTitlesAcrossGroups(t *testing.T) {
	t.Parallel()
	now := int64(10 * time.Minute / time.Millisecond)
	ago := now - 2*time.Minute.Milliseconds()

	board := &api.BoardAttention{
		Recent: []api.BoardRecentSession{{BotId: "ops", Id: 3, Title: "Deploy"}},
		Sessions: []api.BoardAttentionSession{
			{BotId: "ops", Id: 1, Title: "Deploy", State: api.BoardAttentionSessionStateAttention, Since: &ago},
			{BotId: "ops", Id: 2, Title: "Deploy", State: api.BoardAttentionSessionStateRunning, Busy: true, Since: &ago},
			{BotId: "ops", Id: 3, Title: "Deploy", State: api.BoardAttentionSessionStateDone, Since: &ago},
		},
	}
	visits := []recentVisit{{sessionKey: sessionKey{"ops", 4}, Title: "Deploy", At: 100}}

	view := sessionActivity(board, nil, now, visits, sessionKey{})
	if len(view.needs) != 1 || view.needs[0].disambiguator != "#1" {
		t.Fatalf("needs = %+v, want #1 for the cross-group duplicate", view.needs)
	}
	if len(view.running) != 1 || view.running[0].disambiguator != "#2" {
		t.Fatalf("running = %+v, want #2 for the cross-group duplicate", view.running)
	}
	if len(view.unreadDone) != 1 || view.unreadDone[0].disambiguator != "#3" {
		t.Fatalf("unreadDone = %+v, want #3 for the cross-group duplicate", view.unreadDone)
	}
	if len(view.recent) != 1 || view.recent[0].disambiguator != "#4" {
		t.Fatalf("recent = %+v, want #4 for the cross-group duplicate", view.recent)
	}
}

func TestUserFindsUnreadSessionsInDesktopSidebar(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Popover persistence check"}); err != nil {
		t.Fatal(err)
	}

	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:sidebar-sessions-unread", 15*time.Second)
	app.WaitFor("id:sidebar-session-default-"+strconv.FormatInt(session.Id, 10), 10*time.Second)
	// Sessions is one parent group: the Unread subgroup heading and All sessions live inside it,
	// parallel to the Bots group rather than as sibling sections.
	app.WaitFor("id:sidebar-sessions >> id:sidebar-sessions-unread", 10*time.Second)
	app.WaitFor("id:sidebar-sessions >> id:sidebar-all-sessions", 10*time.Second)
	app.WaitFor("id:sidebar-bots", 10*time.Second)
	if app.Exists("id:open-activity") || app.Exists("id:right-panel") {
		t.Fatal("desktop has an Activity control outside the sidebar")
	}
	app.Press("id:sidebar-all-sessions")
	app.WaitFor("id:sessions-view", 15*time.Second)
}

func TestWorkspaceStatusIndicatorsAndBotStatusColors(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless resize between Desktop and Pad")
	}
	dex := startNativeDex(t, "")
	provErr := "provider unreachable"
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/bots":
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, api.ListBots200JSONResponse{
				Bots: []api.Bot{
					{ID: "default", Name: "Dex", Activity: &api.BotActivity{AutomationFailed: true}},
					{ID: "worker", Name: "Worker", Activity: &api.BotActivity{ActiveSessions: 1}},
					{ID: "quiet", Name: "Quiet", Activity: &api.BotActivity{ActiveSessions: 1}},
				},
			})
			return
		case r.Method == http.MethodGet && r.URL.Path == "/api/board/attention":
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, api.BoardAttention{
				Sessions: []api.BoardAttentionSession{
					{BotId: "default", Id: 100, Title: "Main", Main: true, State: api.BoardAttentionSessionStateAttention, Question: &api.BoardAttentionQuestion{Id: "ask-1", Text: "Review?", Options: []string{"Yes"}}},
					{BotId: "worker", Id: 200, Title: "Main", Main: true, State: api.BoardAttentionSessionStateRunning, Busy: true},
					// A child session alone never lights its Bot status dot, and ActiveSessions is ignored.
					{BotId: "quiet", Id: 300, Title: "Child", Main: false, State: api.BoardAttentionSessionStateRunning, Busy: true},
				},
				TaskAttention: &[]api.BoardAttentionTaskReview{{Key: "T-1", Title: "Review", AssigneeBotId: "quiet"}},
				Results:       []api.AutomationResultSummary{{BotId: "worker"}},
			})
			return
		case r.Method == http.MethodGet && r.URL.Path == "/api/settings":
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, api.Settings{
				Providers: []api.Provider{{Id: "broken", Error: &provErr}},
			})
			return
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })

	theme := dexTheme()
	app := startMacDesktop(t, root,
		nsgotest.Storage(map[string]string{savedOriginKey: remote.URL, appearanceKey: "light"}),
		nsgotest.Size(1120, 760),
	)
	app.WaitFor("id:desktop-sidebar", 15*time.Second)

	// Automations failed dot and Settings provider error dot in Desktop sidebar.
	autoDot := app.WaitFor("id:sidebar-automations-error", 10*time.Second)
	if autoDot.Style.Background != theme.Light.Danger {
		t.Fatalf("sidebar automations error dot = %v, want Danger %v", autoDot.Style.Background, theme.Light.Danger)
	}
	settingsDot := app.WaitFor("id:sidebar-settings-error", 10*time.Second)
	if settingsDot.Style.Background != theme.Light.Danger {
		t.Fatalf("sidebar settings error dot = %v, want Danger %v", settingsDot.Style.Background, theme.Light.Danger)
	}

	// Bot status dot colors: needs -> Warning (orange), working -> Accent (terracotta).
	app.WaitFor("id:sidebar-bots >> text:Quiet", 10*time.Second)
	needsDot := app.WaitFor("id:bot-status-default", 10*time.Second)
	if needsDot.Style.Background != theme.Light.Warning {
		t.Fatalf("default bot needs dot = %v, want Warning %v", needsDot.Style.Background, theme.Light.Warning)
	}
	workingDot := app.WaitFor("id:bot-status-worker", 10*time.Second)
	if workingDot.Style.Background != theme.Light.Accent {
		t.Fatalf("worker bot working dot = %v, want Accent %v", workingDot.Style.Background, theme.Light.Accent)
	}
	if app.Exists("id:bot-status-quiet") {
		t.Fatal("quiet bot status dot is lit by a child session or task")
	}

	// The Main question and Review each add one item to the badge. Automation updates add none.
	app.WaitUntil(10*time.Second, func() bool { return app.Badge == 2 })

	// Resize to Pad tier and check rail indicators and bot status colors.
	app.Resize(800, 760)
	app.WaitFor("id:pad-rail", 10*time.Second)
	if app.WaitFor("id:rail-automations-error", 10*time.Second).Style.Background != theme.Light.Danger {
		t.Fatal("pad rail automations dot is not Danger")
	}
	if app.WaitFor("id:rail-settings-error", 10*time.Second).Style.Background != theme.Light.Danger {
		t.Fatal("pad rail settings dot is not Danger")
	}
	if app.WaitFor("id:rail-bot-status-default", 10*time.Second).Style.Background != theme.Light.Warning {
		t.Fatal("pad rail default bot needs dot is not Warning")
	}
	if app.WaitFor("id:rail-bot-status-worker", 10*time.Second).Style.Background != theme.Light.Accent {
		t.Fatal("pad rail worker bot working dot is not Accent")
	}
	if app.Exists("id:rail-bot-status-quiet") {
		t.Fatal("pad rail quiet bot status dot is lit by a child session or task")
	}
}

func TestUserKeepsTheDrawerInANarrowMacWindow(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses the narrow macOS drawer layout")
	}
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	// Create a second bot and a completed session for the drawer and Activity.
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots", api.CreateBotInput{Name: "Second Bot"}, nil); err != nil {
		t.Fatal(err)
	}
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Mobile sheet mark read"}); err != nil {
		t.Fatal(err)
	}
	var secondID string
	bots, err := client.ListBots(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bots {
		if b.ID != "default" {
			secondID = b.ID
		}
	}
	if secondID == "" {
		t.Fatal("second bot was not created")
	}

	app := nsgotest.Start(t, root,
		nsgotest.Size(393, 852),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomPhone, ReduceMotion: true}),
		nsgotest.Storage(map[string]string{savedOriginKey: client.origin}),
	)
	app.WaitFor(workspaceView, 15*time.Second)

	// A narrow macOS window keeps its drawer even with a phone idiom.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:sidebar-drawer", 10*time.Second)
	app.WaitFor("id:drawer-sidebar >> text:Second Bot", 10*time.Second)

	// Minimal Bot rows omit inline + and gear buttons across all bots.
	if app.Exists("id:new-isolated-session-default") || app.Exists("id:bot-settings-default") {
		t.Fatal("mobile drawer bot row should not show inline + or gear buttons")
	}
	if app.Exists("id:new-isolated-session-"+secondID) || app.Exists("id:bot-settings-"+secondID) {
		t.Fatal("unselected bot should not show inline + or gear buttons")
	}
	app.WaitFor("id:drawer-sidebar >> id:sidebar-all-sessions", 10*time.Second)
	app.WaitFor("id:drawer-sidebar >> id:sidebar-session-default-"+strconv.FormatInt(session.Id, 10), 15*time.Second)

	// Drawer close button and footer controls have 44pt touch targets.
	closeBtn := app.Find("id:close-drawer")
	if closeBtn.Frame.Size.Width < 44 || closeBtn.Frame.Size.Height < 44 {
		t.Fatalf("close-drawer size = %v, want >= 44x44", closeBtn.Frame.Size)
	}
	wsBtn := app.Find("id:drawer-workspace")
	if wsBtn.Frame.Size.Height < 44 {
		t.Fatalf("drawer-workspace height = %v, want >= 44", wsBtn.Frame.Size.Height)
	}
	settingsBtn := app.Find("id:drawer-settings")
	if settingsBtn.Frame.Size.Width < 44 || settingsBtn.Frame.Size.Height < 44 {
		t.Fatalf("drawer-settings size = %v, want >= 44x44", settingsBtn.Frame.Size)
	}

	app.Press("id:drawer-sidebar >> id:sidebar-all-sessions")
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitFor("id:sessions-view", 10*time.Second)
}

func TestUserOpensSessionsFromTheDesktopMenu(t *testing.T) {
	t.Parallel()
	app := desktopTestWorkspace(t, startNativeTestHTTP(t))
	app.Resize(1280, 800)
	app.ChooseMenu("View", "All sessions")
	app.WaitFor("id:sessions-view", 5*time.Second)
	if app.Exists("id:right-panel") {
		t.Fatal("desktop opened a right panel")
	}
}

func TestActivityCountsOnlyOwnerActions(t *testing.T) {
	t.Parallel()
	board := &api.BoardAttention{Results: []api.AutomationResultSummary{{BotId: "ops"}}}
	if n, _ := attentionForBot(board, ""); n != 0 {
		t.Fatalf("Updates counted as Needs you: %d", n)
	}
	board.TaskAttention = &[]api.BoardAttentionTaskReview{{Key: "T-1", Title: "Review", AssigneeBotId: "ops"}}
	board.Automations = []api.BoardAttentionAutomation{{BotId: "editor", Name: "Digest", Setup: true}}
	v := sessionActivity(board, nil, 0, nil, sessionKey{})
	if v.need != 2 || len(v.targets) != 2 || v.targets[0].route.path() != "/board/T-1" || v.targets[1].route.path() != "/b/editor/bot" {
		t.Fatalf("task and setup: %+v", v)
	}
	board.Sessions = []api.BoardAttentionSession{{BotId: "ops", Id: 42, Question: &api.BoardAttentionQuestion{Id: "ask"}}}
	board.Automations[0].TargetSessionId = new(int64(11))
	held := &api.ListHeldEvents200JSONResponse{Total: 3, Events: []api.HeldEvent{{Id: "e1", EventType: "Review"}}}
	v = sessionActivity(board, held, 0, nil, sessionKey{})
	if n, _ := attentionForBot(board, "ops"); n != 2 || workspaceStatusOf(board, held).Attention != 6 || v.need != 6 || v.pill.count != 6 || len(v.needs) != 1 || len(v.targets) != 3 || v.targets[1].route.path() != "/b/editor/s/11" || v.targets[2].route.path() != "/board" || v.heldNote != "Held events: latest 1 of 3" {
		t.Fatalf("ops %d, activity %+v", n, v)
	}
}

func TestReadableSessionTitleMatchesWebGuard(t *testing.T) {
	if got := readableSessionTitle(`bash {"command":"echo hello"}`); got != "" {
		t.Errorf("tool payload title = %q, want empty", got)
	}
	if got := readableSessionTitle(`session_report {"text":"done"}`); got != "" {
		t.Errorf("tool payload title = %q, want empty", got)
	}
	if got := readableSessionTitle("[iOS] 修复设置页"); got != "[iOS] 修复设置页" {
		t.Errorf("bracketed readable title = %q, want preserved", got)
	}
}
