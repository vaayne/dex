//go:build !js

package main

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/vaayne/dex/internal/apitypes"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/engine"
	"golang.org/x/image/draw"
)

func TestUserSeesWorkspaceStatusAndActivity(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))
	priorLegacy, err := widget.StartActivity(statusActivityKind, widget.ActivityContent{Title: "Before relaunch"})
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := widget.StartActivity(mainActivityKind("orphan"), widget.ActivityContent{Title: "Orphan"})
	if err != nil {
		t.Fatal(err)
	}
	const target = "https://dex.example"
	host := workspaceHost{target: target, status: startNativeStatus()}
	if got := app.LiveActivities(); len(got) != 2 || got[0].End != nil || got[1].End != nil {
		t.Fatalf("launch ended prior activities: %+v", got)
	}

	// Non-main sessions update the dex_status widget without starting Live Activities.
	host.status.updateWidget(target, workspaceStatus{Working: 2, Attention: 1, Title: "Build docs", Route: "/b/default/s/42"})
	entries := app.Widgets()["dex_status"]
	if len(entries) != 1 || len(entries[0].Families) != 4 || entries[0].URL != statusLink(target, "/b/default/s/42") {
		t.Fatalf("widget entry = %+v", entries)
	}

	now := time.Unix(1_700_000_000, 0)
	since := now.Add(-35 * time.Second).UnixMilli()
	stale := now.Add(2 * time.Minute).UnixMilli()

	// Empty initial sync of active mains adopts legacy for default and dismisses orphan.
	// Already-done and already-failed sessions must not start Live Activities.
	host.status.syncMainActivities(target, []mainActivityInput{
		{
			BotID:     "default",
			BotName:   "Dex",
			SessionID: 1,
			State:     apitypes.BoardAttentionSessionStateRunning,
			Busy:      true,
			Since:     since,
			StalledAt: stale,
			Transcript: mainTranscriptSummary{
				runTarget:     "run-1",
				phase:         mainPhaseTool,
				toolName:      "read_file",
				promptPreview: "Check release notes",
			},
		},
		{
			BotID:     "coder",
			BotName:   "Coder",
			SessionID: 5,
			State:     apitypes.BoardAttentionSessionStateRunning,
			Busy:      true,
			Since:     since,
		},
		{
			BotID:     "donebot",
			BotName:   "Done Bot",
			SessionID: 8,
			State:     apitypes.BoardAttentionSessionStateDone,
		},
		{
			BotID:     "failbot",
			BotName:   "Fail Bot",
			SessionID: 9,
			State:     apitypes.BoardAttentionSessionStateFailed,
		},
	}, now)

	records := app.LiveActivities()
	if len(records) != 3 {
		t.Fatalf("expected legacy + orphan + coder (no done/failed): %d records: %+v", len(records), records)
	}
	byID := map[string]nsgotest.ActivityRecord{}
	for _, r := range records {
		byID[r.Activity.ID()] = r
	}
	if rec := byID[orphan.ID()]; rec.End == nil || rec.End.Dismissal != widget.DismissNow {
		t.Fatalf("orphan activity was not dismissed immediately: %+v", rec)
	}
	defaultRec := byID[priorLegacy.ID()]
	if defaultRec.End != nil || len(defaultRec.Changes) != 2 {
		t.Fatalf("legacy activity was not adopted for default: %+v", defaultRec)
	}
	runningContent := defaultRec.Changes[1].Content
	if runningContent.Title != "Dex" || runningContent.Status != "Working" ||
		!strings.Contains(runningContent.Body, "read_file") ||
		!runningContent.Timer.Equal(time.UnixMilli(since)) ||
		!runningContent.Stale.Equal(time.UnixMilli(stale)) ||
		runningContent.URL != statusLink(target, "/b/default") ||
		len(runningContent.Actions) != 1 || runningContent.Actions[0].Title != "Stop" {
		t.Fatalf("unexpected running content: %+v", runningContent)
	}

	// Transition default to attention with a question -> fires Alert and shows option actions.
	q := &apitypes.BoardAttentionQuestion{
		Id:      "q-1",
		Text:    "Deploy v0.30.0?",
		Options: []string{"Approve", "Deny"},
	}
	host.status.syncMainActivities(target, []mainActivityInput{
		{
			BotID:     "default",
			BotName:   "Dex",
			SessionID: 1,
			State:     apitypes.BoardAttentionSessionStateAttention,
			Question:  q,
		},
		{
			BotID:     "coder",
			BotName:   "Coder",
			SessionID: 5,
			State:     apitypes.BoardAttentionSessionStateFailed,
			Transcript: mainTranscriptSummary{
				failure: "model timeout",
			},
		},
	}, now.Add(10*time.Second))

	records = app.LiveActivities()
	byID = map[string]nsgotest.ActivityRecord{}
	for _, r := range records {
		byID[r.Activity.ID()] = r
	}
	defaultRec = byID[priorLegacy.ID()]
	last := defaultRec.Changes[len(defaultRec.Changes)-1]
	if !last.Alert || last.AlertTitle != "Dex" || last.AlertBody != "Deploy v0.30.0?" {
		t.Fatalf("expected alert for new question, got %+v", last)
	}
	if !last.Content.Timer.IsZero() || last.Content.Status != "Reply" || len(last.Content.Actions) != 2 ||
		last.Content.Actions[0].Title != "Approve" || last.Content.Actions[1].Title != "Deny" {
		t.Fatalf("unexpected attention content: %+v", last.Content)
	}
	var coderRec nsgotest.ActivityRecord
	for _, r := range records {
		if r.Activity.Kind() == mainActivityKind("coder") {
			coderRec = r
		}
	}
	if coderRec.End == nil || coderRec.End.Dismissal != widget.DismissAt(now.Add(10*time.Second).Add(failedActivityDismissAfter)) {
		t.Fatalf("failed activity dismissal = %+v", coderRec.End)
	}
	if coderRec.End.Final == nil || coderRec.End.Final.Status != "Failed" || !strings.Contains(coderRec.End.Final.Body, "model timeout") {
		t.Fatalf("failed activity final content = %+v", coderRec.End.Final)
	}

	// Default transitions to done -> ends with ~2m dismissal.
	endNow := now.Add(30 * time.Second)
	host.status.syncMainActivities(target, []mainActivityInput{
		{BotID: "default", BotName: "Dex", SessionID: 1, State: apitypes.BoardAttentionSessionStateDone},
	}, endNow)
	for _, r := range app.LiveActivities() {
		if r.Activity.ID() == priorLegacy.ID() {
			if r.End == nil || r.End.Dismissal != widget.DismissAt(endNow.Add(doneActivityDismissAfter)) {
				t.Fatalf("done activity dismissal = %+v", r.End)
			}
			if r.End.Final == nil || r.End.Final.Status != "Done" {
				t.Fatalf("done activity final content = %+v", r.End.Final)
			}
		}
	}

	// Workspace switch ends any remaining running activities immediately and resets dex_status.
	host.status.syncMainActivities(target, []mainActivityInput{
		{BotID: "default", BotName: "Dex", SessionID: 1, State: apitypes.BoardAttentionSessionStateRunning, Busy: true, Since: endNow.UnixMilli()},
	}, endNow)
	host.switchTarget("https://other.example")
	for _, r := range app.LiveActivities() {
		if r.End == nil {
			t.Fatalf("workspace switch left running activity: %+v", r)
		}
	}
	if entries := app.Widgets()["dex_status"]; len(entries) != 1 || entries[0].URL != "dex-workspace://open" {
		t.Fatalf("workspace switch kept widget route: %+v", entries)
	}
}

func TestUserSeesLiveActivityAvatarWithinPayloadLimit(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	longCJK := strings.Repeat("需要确认是否执行线上数据库迁移并保留回滚脚本", 6)
	longOpt := strings.Repeat("确认并继续执行当前方案", 4)
	longPrompt := strings.Repeat("请帮我重构实时活动视图并验证所有边界情况", 6)

	cases := []struct {
		name  string
		in    mainActivityInput
		phase mainActivityPhase
	}{
		{
			name: "tool-running",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex Assistant",
				SessionID: 1,
				State:     apitypes.BoardAttentionSessionStateRunning,
				Busy:      true,
				Since:     now.UnixMilli(),
				StalledAt: now.Add(2 * time.Minute).UnixMilli(),
				Transcript: mainTranscriptSummary{
					runTarget:      "run-very-long-identifier",
					phase:          mainPhaseTool,
					toolName:       strings.Repeat("execute_command_", 6),
					completedTools: 12,
					promptPreview:  collapseLine(longPrompt, maxActivityPromptRunes),
				},
			},
			phase: mainPhaseTool,
		},
		{
			name: "attention-three-long-cjk-options",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex Assistant",
				SessionID: 1,
				State:     apitypes.BoardAttentionSessionStateAttention,
				TaskKey:   "T-1234",
				TaskTitle: strings.Repeat("升级生产发布流水线并验证回滚能力", 3),
				Question: &apitypes.BoardAttentionQuestion{
					Id:      "q-long-cjk",
					Text:    longCJK,
					Options: []string{longOpt, longOpt + "二", longOpt + "三"},
				},
			},
			phase: mainPhaseAttention,
		},
		{
			name: "failed",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex",
				SessionID: 1,
				State:     apitypes.BoardAttentionSessionStateFailed,
				Transcript: mainTranscriptSummary{
					failure:       strings.Repeat("上游模型返回错误状态并重试失败 ", 6),
					promptPreview: collapseLine(longPrompt, maxActivityPromptRunes),
				},
			},
			phase: mainPhaseFailed,
		},
		{
			name: "done",
			in: mainActivityInput{
				BotID:     "default",
				BotName:   "Dex",
				SessionID: 1,
				State:     apitypes.BoardAttentionSessionStateDone,
				Transcript: mainTranscriptSummary{
					promptPreview: collapseLine(longPrompt, maxActivityPromptRunes),
				},
			},
			phase: mainPhaseDone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Given a Main activity with potentially long text.
			// When the app builds the activity for iOS.
			content := buildMainActivityContent("https://dex.example", tc.in, tc.phase, false, false, "")

			// Then every avatar slot fits in the same activity state.
			defaultSpec := bot.ResolveBloubAvatar("default", "Dex", "")
			for _, slot := range []struct {
				name         string
				view         widget.View
				size, radius core.Points
			}{
				{"lockScreen", content.LockScreen, 34, 10},
				{"leading", content.Leading, 34, 10},
				{"compactLeading", content.CompactLeading, 20, 6},
				{"minimal", content.Minimal, 20, 6},
			} {
				avatar := activityTestImage(slot.view)
				size := int(slot.size)
				cfg, err := png.DecodeConfig(bytes.NewReader(avatar.Data))
				if err != nil || cfg.Width != size || cfg.Height != size {
					t.Errorf("%s PNG = %d×%d, want %d×%d: %v", slot.name, cfg.Width, cfg.Height, size, size, err)
					continue
				}
				want := decodeBloubAvatar(t, defaultSpec, size)
				if !avatarMatches(avatar, want) || !avatar.Cover ||
					avatar.Style.Width != slot.size || avatar.Style.Height != slot.size || avatar.Style.CornerRadius != slot.radius {
					t.Errorf("%s is missing the %vpt default Bloub avatar", slot.name, slot.size)
				}
			}
			if t.Failed() {
				return
			}
			// nsgo v0.7.0 checks the size before it rejects images in a pushed
			// activity. Reserve space for the static kind and activity ID.
			content.Title += strings.Repeat("x", 128)
			if _, err := widget.ActivityState(content); err == nil || err.Error() != "widget: a pushed activity's views hold no images" {
				t.Fatalf("ActivityState with static attribute allowance: %v", err)
			}
		})
	}
}

func TestUserSeesTheSameBloubAvatarAsWeb(t *testing.T) {
	t.Parallel()
	check := func(in mainActivityInput, wantCanonical string) {
		t.Helper()
		spec, ok := bot.ParseBloubAvatar(wantCanonical)
		if !ok {
			t.Fatalf("invalid want Bloub avatar %q", wantCanonical)
		}
		// When the activity builds its Minimal view, it shows the matching static Bloub PNG.
		content := buildMainActivityContent("https://dex.example", in, mainPhaseThinking, false, false, "")
		want := decodeBloubAvatar(t, spec, 20)
		if !avatarMatches(activityTestImage(content.Minimal), want) {
			t.Errorf("Bot %q (%q), choice %q: want Bloub %q", in.BotID, in.BotName, in.Avatar, wantCanonical)
		}
	}
	check(mainActivityInput{BotID: "default"}, bot.DefaultBotBloubAvatar)
	for _, ch := range bot.BloubCharacters {
		canonical := "bloub:plush:" + ch
		check(mainActivityInput{BotID: "default", Avatar: canonical}, canonical)
	}
	check(mainActivityInput{BotID: "ops", Avatar: "bloub:plush:cloud:blue"}, "bloub:plush:cloud:blue")
	check(mainActivityInput{BotID: "ops", Avatar: "bloub:flat:ghost:purple"}, "bloub:flat:ghost:purple")
	for legacy, want := range bot.LegacyMascotBloub {
		check(mainActivityInput{BotID: "default", Avatar: "mascot:" + legacy}, want)
	}
	// Every fallback hash slot resolves deterministically.
	for i, want := range bot.DefaultBloubAvatars {
		// Find a single-rune ID whose hash modulo len(DefaultBloubAvatars) is i.
		r := rune('0' + i)
		id := string(r)
		idx := int(r) % len(bot.DefaultBloubAvatars)
		check(mainActivityInput{BotID: id}, bot.DefaultBloubAvatars[idx])
		_ = want
	}
	check(mainActivityInput{BotID: "🐈修复", BotName: "Ignored", Avatar: "upload"}, bot.ResolveBloubAvatar("🐈修复", "Ignored", "").Canonical)
	check(mainActivityInput{BotName: "猫🐕", Avatar: "mascot:missing"}, bot.ResolveBloubAvatar("", "猫🐕", "").Canonical)
}

func decodeBloubAvatar(t *testing.T, spec bot.BloubAvatar, size int) *image.NRGBA {
	t.Helper()
	raw, err := bot.RenderBloubPNG(spec, size)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	bounds := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(out, out.Bounds(), img, bounds.Min, draw.Src)
	return out
}

func testAvatarPixels(square image.Image, size int) *image.NRGBA {
	thumb := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.BiLinear.Scale(thumb, thumb.Bounds(), square, square.Bounds(), draw.Src, nil)
	return thumb
}

func avatarMatches(view widget.Image, want *image.NRGBA) bool {
	img, err := png.Decode(bytes.NewReader(view.Data))
	if err != nil || img.Bounds() != want.Bounds() {
		return false
	}
	for y := range want.Bounds().Dy() {
		for x := range want.Bounds().Dx() {
			if color.NRGBAModel.Convert(img.At(x, y)) != want.At(x, y) {
				return false
			}
		}
	}
	return true
}

func activityTestImage(view widget.View) widget.Image {
	var children []widget.View
	switch v := view.(type) {
	case widget.Image:
		return v
	case widget.Row:
		children = v.Children
	case widget.Column:
		children = v.Children
	case widget.Stack:
		children = v.Children
	}
	for _, child := range children {
		if image := activityTestImage(child); len(image.Data) > 0 {
			return image
		}
	}
	return widget.Image{}
}

func TestUserSeesUploadedLiveActivityAvatarChange(t *testing.T) {
	// Given a running Bot with an upload that takes time to arrive.
	blueSquare := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(blueSquare, blueSquare.Bounds(), image.NewUniform(color.RGBA{R: 40, G: 110, B: 230, A: 255}), image.Point{}, draw.Src)
	var firstUpload bytes.Buffer
	if err := png.Encode(&firstUpload, blueSquare); err != nil {
		t.Fatal(err)
	}
	cat := firstUpload.Bytes()
	catImage := blueSquare
	// The horizontal margins must disappear from both uploaded thumbnails.
	green := image.NewUniform(color.RGBA{G: 255, A: 255})
	wide := image.NewRGBA(image.Rect(0, 0, 160, 80))
	draw.Draw(wide, wide.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	draw.Draw(wide, image.Rect(40, 0, 120, 80), green, image.Point{}, draw.Src)
	var replacement bytes.Buffer
	if err := png.Encode(&replacement, wide); err != nil {
		t.Fatal(err)
	}
	var oversized bytes.Buffer
	if err := png.Encode(&oversized, image.NewGray(image.Rect(0, 0, 4097, 4096))); err != nil {
		t.Fatal(err)
	}
	defaultSpec := bot.ResolveBloubAvatar("default", "Dex", "")
	defaultLarge, defaultSmall := decodeBloubAvatar(t, defaultSpec, 34), decodeBloubAvatar(t, defaultSpec, 20)
	type avatarResponse struct {
		etag   string
		data   []byte
		status int
	}
	replies := make(chan avatarResponse)
	requests := make(chan string, 8)
	invalidate := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/events/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: ready\ndata: {}\n\n")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-invalidate:
				_, _ = fmt.Fprint(w, "event: invalidate\ndata: {\"topics\":[\"bots\"]}\n\n")
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("GET /api/bots", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"bots":[{"id":"default","name":"Dex","avatar":"upload"}]}`)
	})
	mux.HandleFunc("GET /api/board/attention", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"sessions":[{"botId":"default","id":1,"main":true,"state":"running","busy":true}]}`)
	})
	mux.HandleFunc("GET /api/events/held", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"total":0}`)
	})
	mux.HandleFunc("GET /api/bots/default/avatar-image", func(w http.ResponseWriter, r *http.Request) {
		select {
		case requests <- r.Header.Get("If-None-Match"):
		case <-r.Context().Done():
			return
		}
		select {
		case response := <-replies:
			w.Header().Set("ETag", response.etag)
			w.Header().Set("Content-Type", http.DetectContentType(response.data))
			w.WriteHeader(response.status)
			_, _ = w.Write(response.data)
		case <-r.Context().Done():
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// When the workspace opens, the activity shows a mascot before the upload arrives.
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{target: server.URL, status: startNativeStatus()}
		startWorkspaceStore(cx, &workspaceClient{origin: server.URL}, &host, new(nativeNotifications), func() {})
		return core.View{}
	}, nsgotest.Widgets(true), nsgotest.LiveActivities(true))
	waitPixels := func(large, small *image.NRGBA) {
		t.Helper()
		app.WaitUntil(5*time.Second, func() bool {
			records := app.LiveActivities()
			if len(records) != 1 {
				return false
			}
			changes := records[0].Changes
			c := changes[len(changes)-1].Content
			return avatarMatches(activityTestImage(c.LockScreen), large) &&
				avatarMatches(activityTestImage(c.Leading), large) &&
				avatarMatches(activityTestImage(c.CompactLeading), small) &&
				avatarMatches(activityTestImage(c.Minimal), small)
		})
	}
	waitImage := func(img image.Image) {
		t.Helper()
		waitPixels(testAvatarPixels(img, 34), testAvatarPixels(img, 20))
	}
	waitPixels(defaultLarge, defaultSmall)

	// Then revalidation keeps a 304 image, detects a replacement at the same
	// URL, and falls back when an upload exceeds the pixel limit.
	reply := func(wantETag string, response avatarResponse) {
		t.Helper()
		var etag string
		app.WaitUntil(5*time.Second, func() bool {
			select {
			case etag = <-requests:
				return true
			default:
				return false
			}
		})
		if etag != wantETag {
			t.Fatalf("If-None-Match = %q, want %q", etag, wantETag)
		}
		select {
		case replies <- response:
		case <-time.After(5 * time.Second):
			t.Fatal("avatar request ended before reply")
		}
	}
	reply("", avatarResponse{`"cat"`, cat, http.StatusOK})
	waitImage(catImage)
	invalidate <- struct{}{}
	reply(`"cat"`, avatarResponse{`"cat"`, nil, http.StatusNotModified})
	invalidate <- struct{}{}
	reply(`"cat"`, avatarResponse{`"wide"`, replacement.Bytes(), http.StatusOK})
	waitImage(wide.SubImage(image.Rect(40, 0, 120, 80)))
	invalidate <- struct{}{}
	reply(`"wide"`, avatarResponse{"", nil, http.StatusServiceUnavailable})
	waitPixels(defaultLarge, defaultSmall)
	invalidate <- struct{}{}
	reply("", avatarResponse{`"cat"`, cat, http.StatusOK})
	waitImage(catImage)
	invalidate <- struct{}{}
	reply(`"cat"`, avatarResponse{`"oversized"`, oversized.Bytes(), http.StatusOK})
	waitPixels(defaultLarge, defaultSmall)
}

func TestMainSessionLiveActivityActions(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))

	var mu sync.Mutex
	var aborts []string
	var answers []apitypes.MessageInput
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/bots/default/sessions/7/abort":
			mu.Lock()
			aborts = append(aborts, r.URL.Query().Get("runTarget"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/bots/default/sessions/7/messages":
			var msg apitypes.MessageInput
			if err := json.UnmarshalRead(r.Body, &msg); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			answers = append(answers, msg)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	client := &workspaceClient{origin: server.URL}
	host := workspaceHost{target: server.URL, status: startNativeStatus()}
	refreshes := 0
	refresh := func() { refreshes++ }
	now := time.Unix(1_700_000_000, 0)
	const runTarget = "run /?+"

	host.status.syncMainActivities(server.URL, []mainActivityInput{{
		BotID:     "default",
		BotName:   "Dex",
		SessionID: 7,
		State:     apitypes.BoardAttentionSessionStateRunning,
		Busy:      true,
		Since:     now.UnixMilli(),
		Transcript: mainTranscriptSummary{
			runTarget: runTarget,
			phase:     mainPhaseWorking,
		},
	}}, now)
	activity := app.LiveActivities()[0].Activity

	// Stale stop tag must make zero HTTP calls.
	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatStopActionID("different-run"),
	}, refresh)
	if len(aborts) != 0 || refreshes != 0 {
		t.Fatalf("stale stop triggered request: aborts=%v refreshes=%d", aborts, refreshes)
	}

	// Valid stop sends exact runTarget and updates optimistically.
	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatStopActionID(runTarget),
	}, refresh)
	if len(aborts) != 1 || aborts[0] != runTarget || refreshes != 1 {
		t.Fatalf("stop got aborts=%v refreshes=%d", aborts, refreshes)
	}
	changes := app.LiveActivities()[0].Changes
	if got := changes[len(changes)-1].Content; got.Status != "Stopping" || len(got.Actions) != 0 {
		t.Fatalf("expected optimistic stopping state, got %+v", got)
	}

	// Transition to question and verify stale + valid answers.
	q := &apitypes.BoardAttentionQuestion{Id: "q-42", Text: "Proceed?", Options: []string{"Yes", "No"}}
	host.status.syncMainActivities(server.URL, []mainActivityInput{{
		BotID:     "default",
		BotName:   "Dex",
		SessionID: 7,
		State:     apitypes.BoardAttentionSessionStateAttention,
		Question:  q,
	}}, now.Add(5*time.Second))

	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatAnswerActionID("q-stale", 0),
	}, refresh)
	if len(answers) != 0 || refreshes != 1 {
		t.Fatalf("stale answer triggered request: answers=%v refreshes=%d", answers, refreshes)
	}

	host.status.handleAction(t.Context(), client, widget.ActivityPress{
		Activity: activity,
		Action:   formatAnswerActionID("q-42", 1),
	}, refresh)
	if len(answers) != 1 || answers[0].Text != "No" || answers[0].AnswersQuestionId == nil || *answers[0].AnswersQuestionId != "q-42" || refreshes != 2 {
		t.Fatalf("answer got answers=%+v refreshes=%d", answers, refreshes)
	}
	changes = app.LiveActivities()[0].Changes
	if got := changes[len(changes)-1].Content; got.Status != "Sending" || len(got.Actions) != 0 {
		t.Fatalf("expected optimistic sending state, got %+v", got)
	}
}

func TestMainSessionLiveActivityRespectsUserDismissal(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))
	const target = "https://dex.example"
	host := workspaceHost{target: target, status: startNativeStatus()}
	now := time.Unix(1_700_000_000, 0)
	firstSince := now.UnixMilli()

	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: apitypes.BoardAttentionSessionStateRunning, Busy: true, Since: firstSince,
	}}, now)
	first := app.LiveActivities()[0].Activity

	// Simulate user dismissing the activity from the Lock Screen.
	if err := first.End(nil, widget.DismissNow); err != nil {
		t.Fatal(err)
	}
	// Updating the same run receives ErrActivityEnded and must not respawn it.
	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: apitypes.BoardAttentionSessionStateRunning, Busy: true, Since: firstSince,
		Transcript: mainTranscriptSummary{phase: mainPhaseThinking},
	}}, now.Add(time.Second))
	if got := len(app.LiveActivities()); got != 1 {
		t.Fatalf("dismissed run respawned: %d activities", got)
	}

	// Re-syncing the same dismissed run stays suppressed.
	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: apitypes.BoardAttentionSessionStateRunning, Busy: true, Since: firstSince,
		Transcript: mainTranscriptSummary{phase: mainPhaseWriting},
	}}, now.Add(2*time.Second))
	if got := len(app.LiveActivities()); got != 1 {
		t.Fatalf("same dismissed run respawned on next sync: %d activities", got)
	}

	// A new run (new Since) starts a fresh Live Activity.
	host.status.syncMainActivities(target, []mainActivityInput{{
		BotID: "default", BotName: "Dex", SessionID: 1,
		State: apitypes.BoardAttentionSessionStateRunning, Busy: true, Since: now.Add(10 * time.Second).UnixMilli(),
	}}, now.Add(10*time.Second))
	if got := app.LiveActivities(); len(got) != 2 || got[1].End != nil {
		t.Fatalf("new run did not start a fresh activity: %+v", got)
	}
}

func TestSummarizeMainTranscriptIgnoresStreamingNoise(t *testing.T) {
	t.Parallel()
	state := transcriptState{runTarget: "r1"}
	state.apply(transcriptEvent{engine.Event{
		Type:      "snapshot",
		Running:   true,
		RunTarget: "r1",
		Items: []engine.Item{
			{Kind: "user", ID: "u1", Text: "  Ship   0.30.0  please  "},
			{Kind: "tool", ID: "t1", Name: "bash", Status: "done"},
			{Kind: "assistant", ID: "a1", Text: "Hello"},
		},
	}})
	first := summarizeMainTranscript(state, nil)
	state.apply(transcriptEvent{engine.Event{Type: "append", ID: "a1", Text: " world!"}})
	second := summarizeMainTranscript(state, nil)
	if first != second {
		t.Fatalf("streaming append changed summary: %+v vs %+v", first, second)
	}
	if first.phase != mainPhaseWriting || first.completedTools != 1 || first.promptPreview != "Ship 0.30.0 please" {
		t.Fatalf("unexpected summary: %+v", first)
	}
}

func TestUserOpensStatusLinkOnlyInMatchingWorkspace(t *testing.T) {
	t.Parallel()
	host := workspaceHost{target: "https://dex.example", ready: true}
	var routes []string
	host.send = func(_ string, value any) { routes = append(routes, value.(string)) }
	for _, link := range []string{
		"dex-workspace://open",
		statusLink("https://other.example", "/board"),
		"dex-workspace://open?tag=" + workspaceTag(host.target) + "&route=%2Fb%2Fdefault%2Fs%2F0",
		"dex-workspace://open?tag=" + workspaceTag(host.target) + "&route=%2Fb%2F..",
		"dex-workspace://open?tag=" + workspaceTag(host.target) + "&route=%2Fb%2Fdefault%2Fsettings",
	} {
		if !host.openStatusLink(link) {
			t.Fatalf("did not recognize link %q", link)
		}
	}
	if len(routes) != 0 {
		t.Fatalf("routed unsafe links: %v", routes)
	}
	host.openStatusLink(statusLink(host.target, "/b/default/s/42"))
	host.openStatusLink(statusLink(host.target, "/board"))
	if len(routes) != 2 || routes[0] != "/b/default/s/42" || routes[1] != "/board" {
		t.Fatalf("routes = %v", routes)
	}
}
