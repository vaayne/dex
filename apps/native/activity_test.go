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
			// Penetrated child session not in board.Recent must still enter needs.
			{BotId: "ops", Id: 2, Title: "Child failure", ParentTitle: &parentTitle, State: api.BoardAttentionSessionStateFailed, Since: &fiveMinAgo},
			// Stalled session enters needs even without board.Recent eligibility.
			{BotId: "ops", Id: 3, Title: "Stalled worker", State: api.BoardAttentionSessionStateRunning, Busy: true, StalledAt: &stalledDeadline, LastActivityAt: &fiveMinAgo, Since: &fiveMinAgo},
			// Offline session enters needs.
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

	view := sessionActivity(board, now, visits, sessionKey{"ops", 20})

	// Needs: attention, stalled, offline, failed (4 total, including penetrated child).
	if len(view.needs) != 4 {
		t.Fatalf("needs = %+v, want 4 items", view.needs)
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
		t.Fatal("penetrated child failed session missing from needs")
	}

	// Running: main with 1 monitor, non-main with 2 monitors, queued non-main (3 total).
	if len(view.running) != 3 {
		t.Fatalf("running = %+v, want 3 items", view.running)
	}
	monitorTexts := map[int64]string{}
	for _, row := range view.running {
		monitorTexts[row.ID] = row.text
	}
	if monitorTexts[101] != "1 monitor" || monitorTexts[5] != "2 monitors" || monitorTexts[6] != "Queued" {
		t.Fatalf("running texts = %+v, want 101:'1 monitor', 5:'2 monitors', 6:'Queued'", monitorTexts)
	}

	// UnreadDone: only eligible non-main done (id 10).
	if len(view.unreadDone) != 1 || view.unreadDone[0].ID != 10 || !view.unreadDone[0].unread {
		t.Fatalf("unreadDone = %+v, want only id 10", view.unreadDone)
	}

	// Recent: excludes occupied (10) and current (20), shares 5 rows with unreadDone (1 + 4), uses live title for 30.
	if len(view.recent) != 4 || view.recent[0].ID != 30 || view.recent[0].Title != "Visited live title" || view.recent[3].ID != 33 {
		t.Fatalf("recent = %+v, want 4 items starting with id 30 ('Visited live title') and ending with 33", view.recent)
	}

	// Pill priority: needs > running > unread > idle.
	if view.pill.tone != pillToneNeeds || view.pill.count != 4 || view.pill.text != "4 needs you" {
		t.Fatalf("pill = %+v, want needs(4)", view.pill)
	}
	if view.label != "Sessions: 4 needs you, 3 running, 1 unread" {
		t.Fatalf("label = %q", view.label)
	}

	runningOnly := sessionActivity(&api.BoardAttention{
		Sessions: []api.BoardAttentionSession{{BotId: "coder", Id: 5, Title: "Run", State: api.BoardAttentionSessionStateRunning, Busy: true, Since: &oneMinAgo}},
	}, now, nil, sessionKey{})
	if runningOnly.pill.tone != pillToneRunning || runningOnly.pill.count != 1 || runningOnly.pill.text != "1 running" || runningOnly.label != "Sessions: 1 running" {
		t.Fatalf("running pill = %+v, label = %q", runningOnly.pill, runningOnly.label)
	}

	unreadOnly := sessionActivity(&api.BoardAttention{
		Recent:   []api.BoardRecentSession{{BotId: "ops", Id: 10, Title: "Done"}},
		Sessions: []api.BoardAttentionSession{{BotId: "ops", Id: 10, Title: "Done", State: api.BoardAttentionSessionStateDone, Since: &oneMinAgo}},
	}, now, nil, sessionKey{})
	if unreadOnly.pill.tone != pillToneUnread || unreadOnly.pill.count != 1 || unreadOnly.pill.text != "1 unread" || unreadOnly.label != "Sessions: 1 unread" {
		t.Fatalf("unread pill = %+v, label = %q", unreadOnly.pill, unreadOnly.label)
	}

	idle := sessionActivity(&api.BoardAttention{}, now, nil, sessionKey{})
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

	view := sessionActivity(board, now, visits, sessionKey{})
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

func TestLiveSessionsSidebarPersistenceAndDesktopPillToggle(t *testing.T) {
	t.Parallel()
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	var session api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, botPath("default")+"/sessions", nil, &session); err != nil {
		t.Fatal(err)
	}
	if err := client.SendMessage(t.Context(), "default", session.Id, api.MessageInput{Id: uuid.NewV7().String(), Text: "Sidebar persistence check"}); err != nil {
		t.Fatal(err)
	}

	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:sidebar-sessions-recent >> text:1", 20*time.Second)

	// Desktop expanded sidebar hides the header status pill.
	if app.Exists("id:open-activity") {
		t.Fatal("header status pill should be hidden while desktop sidebar is expanded")
	}

	// Recent is collapsed by default in the sidebar; toggling expands it and persists preference.
	rowID := "id:sidebar-sessions-row-default-" + strconv.FormatInt(session.Id, 10)
	if app.Exists(rowID) {
		t.Fatal("sidebar Recent should be collapsed by default")
	}
	app.Press("id:sidebar-sessions-recent")
	app.WaitFor(rowID, 15*time.Second)
	raw, _ := app.Storage().GetItem(sidebarSessionsExpandKey)
	var saved sessionsExpandPrefs
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || !saved.Recent {
		t.Fatalf("persisted expand prefs = %q (err=%v), want recent=true", raw, err)
	}

	// Clicking All -> navigates to All sessions.
	app.Press("id:sidebar-sessions-all")
	app.WaitFor("id:sessions-view", 15*time.Second)

	// Collapsing the desktop sidebar shows the header status pill; opening the popover and
	// re-expanding the sidebar closes the popover and hides the pill.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:open-activity", 10*time.Second)
	app.Press("id:open-activity")
	app.WaitFor("id:all-sessions", 10*time.Second)
	// Desktop popover mark-read button keeps 32pt target size.
	markBtn := app.WaitFor("id:overlay-sessions-mark-read-default-"+strconv.FormatInt(session.Id, 10), 10*time.Second)
	if markBtn.Frame.Size.Width != 32 || markBtn.Frame.Size.Height != 32 {
		t.Fatalf("desktop popover mark-read size = %v, want 32x32", markBtn.Frame.Size)
	}

	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitForGone("id:open-activity", 10*time.Second)
	app.WaitForGone("id:all-sessions", 10*time.Second)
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
				},
			})
			return
		case r.Method == http.MethodGet && r.URL.Path == "/api/board/attention":
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, api.BoardAttention{
				Sessions: []api.BoardAttentionSession{
					{BotId: "default", Id: 7, Title: "Need input", State: api.BoardAttentionSessionStateAttention},
				},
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
	needsDot := app.WaitFor("id:bot-status-default", 10*time.Second)
	if needsDot.Style.Background != theme.Light.Warning {
		t.Fatalf("default bot needs dot = %v, want Warning %v", needsDot.Style.Background, theme.Light.Warning)
	}
	workingDot := app.WaitFor("id:bot-status-worker", 10*time.Second)
	if workingDot.Style.Background != theme.Light.Accent {
		t.Fatalf("worker bot working dot = %v, want Accent %v", workingDot.Style.Background, theme.Light.Accent)
	}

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
}

func TestMobileDrawerTouchTargetsAndSelectedBotActions(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("uses headless mobile drawer layout")
	}
	client := startNativeTestHTTP(t)
	setNativeTestModel(t, client, "echo")
	// Create a second bot and a completed session for sheet action size check.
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

	// Open the mobile drawer.
	app.AccessibilityAction("role:button Toggle Sidebar", core.ActionActivate)
	app.WaitFor("id:sidebar-drawer", 10*time.Second)
	app.WaitFor("id:drawer-sidebar >> text:Second Bot", 10*time.Second)

	// Selected bot (default) shows 44pt + and gear buttons; unselected bot hides them.
	newBtn := app.WaitFor("id:new-isolated-session-default", 10*time.Second)
	gearBtn := app.WaitFor("id:bot-settings-default", 10*time.Second)
	if newBtn.Frame.Size.Width < 44 || newBtn.Frame.Size.Height < 44 {
		t.Fatalf("mobile selected bot + button size = %v, want >= 44x44", newBtn.Frame.Size)
	}
	if gearBtn.Frame.Size.Width < 44 || gearBtn.Frame.Size.Height < 44 {
		t.Fatalf("mobile selected bot gear button size = %v, want >= 44x44", gearBtn.Frame.Size)
	}
	if app.Exists("id:new-isolated-session-"+secondID) || app.Exists("id:bot-settings-"+secondID) {
		t.Fatal("unselected bot should not show inline + or gear buttons")
	}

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

	// Close drawer and verify Mobile Sheet mark-read button has 44pt touch target.
	app.Press("id:close-drawer")
	app.WaitForGone("id:sidebar-drawer", 10*time.Second)
	app.WaitFor(`label:"Sessions: 1 unread"`, 15*time.Second)
	app.Press("id:open-activity")
	app.WaitFor("id:activity-sheet", 10*time.Second)
	markBtn := app.WaitFor("id:overlay-sessions-mark-read-default-"+strconv.FormatInt(session.Id, 10), 10*time.Second)
	if markBtn.Frame.Size.Width < 44 || markBtn.Frame.Size.Height < 44 {
		t.Fatalf("mobile sheet mark-read size = %v, want >= 44x44", markBtn.Frame.Size)
	}
	app.Back()
	app.WaitForGone("id:activity-sheet", 10*time.Second)

	// Resizing from Mobile to Pad switches activityControl to a Popover (no activity-sheet).
	app.Resize(800, 852)
	app.WaitFor("id:pad-rail", 10*time.Second)
	app.Press("id:open-activity")
	app.WaitFor("id:all-sessions", 10*time.Second)
	if app.Exists("id:activity-sheet") {
		t.Fatal("Pad tier should open a popover instead of activity-sheet")
	}
	app.Back()
	app.WaitForGone("id:all-sessions", 10*time.Second)

	// Resizing back from Pad to Mobile switches activityControl back to the Bottom Sheet.
	app.Resize(393, 852)
	app.WaitForGone("id:pad-rail", 10*time.Second)
	app.Press("id:open-activity")
	app.WaitFor("id:activity-sheet", 10*time.Second)
}
