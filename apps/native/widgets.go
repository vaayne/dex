package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/vaayne/dex/apps/assets"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/engine"
)

const (
	statusOpenURL          = "dex-workspace://open"
	statusActivityKind     = "dex_task"
	mainActivityKindPrefix = "dex_main."

	maxActivityBodyRunes     = 120
	maxActivityPromptRunes   = 80
	maxActivityActionRunes   = 18
	maxActivityQuestionRunes = 64
	maxActivityToolRunes     = 40

	doneActivityDismissAfter   = 2 * time.Minute
	failedActivityDismissAfter = 5 * time.Minute
)

var (
	widgetActionMu      sync.Mutex
	widgetActionNextID  uint64
	widgetActionID      uint64
	widgetActionHandler func(widget.ActivityPress)
)

func setWidgetActionHandler(fn func(widget.ActivityPress)) func() {
	widgetActionMu.Lock()
	widgetActionNextID++
	id := widgetActionNextID
	widgetActionID = id
	widgetActionHandler = fn
	widgetActionMu.Unlock()
	return func() {
		widgetActionMu.Lock()
		if widgetActionID == id {
			widgetActionHandler = nil
		}
		widgetActionMu.Unlock()
	}
}

func dispatchWidgetAction(press widget.ActivityPress) {
	widgetActionMu.Lock()
	fn := widgetActionHandler
	widgetActionMu.Unlock()
	if fn != nil {
		fn(press)
	}
}

type workspaceStatus struct {
	Working   int
	Attention int
	Title     string
	Route     string
}

func validStatusRoute(route string) bool {
	if route == "/board" {
		return true
	}
	parts := strings.Split(route, "/")
	if (len(parts) != 3 && len(parts) != 5) || parts[0] != "" || parts[1] != "b" || !notificationSegment(parts[2]) {
		return false
	}
	if len(parts) == 3 {
		return true
	}
	n, err := strconv.ParseInt(parts[4], 10, 64)
	return parts[3] == "s" && err == nil && n > 0 && strconv.FormatInt(n, 10) == parts[4]
}

func statusLink(target, route string) string {
	if target == "" || !validStatusRoute(route) {
		return statusOpenURL
	}
	return statusOpenURL + "?" + (url.Values{"tag": {workspaceTag(target)}, "route": {route}}).Encode()
}

func (h *workspaceHost) openStatusLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "dex-workspace" || u.Host != "open" || u.User != nil || u.Path != "" || u.Fragment != "" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err == nil && len(q) == 2 && len(q["tag"]) == 1 && len(q["route"]) == 1 && h.target != "" && q.Get("tag") == workspaceTag(h.target) {
		h.openRoute(q.Get("route"))
	}
	return true
}

func publishStatusWidget(s workspaceStatus, link string) {
	if !widget.Available() {
		return
	}
	title := s.Title
	if s.Working == 0 && s.Attention == 0 {
		title = "All caught up"
	} else if title == "" {
		if s.Working > 0 {
			title = "Dex sessions"
		} else {
			title = "Needs attention"
		}
	}
	accent := widget.RGB(tokens.Light().Primary).Dark(widget.RGB(tokens.Dark().Primary))
	counts := fmt.Sprintf("%d working · %d attention", s.Working, s.Attention)
	header := widget.Text{Content: "DEX STATUS", Style: widget.Style{TextStyle: widget.Caption2, FontWeight: ui.Bold, Color: accent}}
	titleText := widget.Text{Content: title, Style: widget.Style{TextStyle: widget.Headline, MaxLines: 2}}
	countText := widget.Text{Content: counts, Style: widget.Style{TextStyle: widget.Caption, MaxLines: 1, MinScale: 0.7}}
	column := func(children ...widget.View) widget.Column {
		return widget.Column{Style: widget.Style{AlignItems: widget.AlignStart, FillWidth: true, Gap: 6}, Children: children}
	}
	small := column(header, widget.Spacer{}, titleText, countText)
	entry := widget.Entry{View: small, URL: link, Families: map[widget.Family]widget.View{
		widget.Small: small,
		widget.Medium: column(header, widget.Spacer{}, titleText, widget.Row{
			Style: widget.Style{Gap: 12}, Children: []widget.View{
				widget.Text{Content: fmt.Sprintf("%d working", s.Working), Style: countText.Style},
				widget.Text{Content: fmt.Sprintf("Needs attention: %d", s.Attention), Style: countText.Style},
			},
		}),
		widget.Rectangular: column(titleText, countText),
		widget.Circular: widget.Column{Style: widget.Style{Gap: 1}, Children: []widget.View{
			widget.Text{Content: fmt.Sprintf("%d · %d", s.Working, s.Attention), Style: widget.Style{FontSize: 13, FontWeight: ui.Bold, MaxLines: 1, MinScale: 0.6}},
			widget.Text{Content: title, Style: widget.Style{FontSize: 9, MaxLines: 1, MinScale: 0.6}},
		}},
	}}
	if err := widget.Update("dex_status", entry); err != nil {
		slog.Warn("update Dex Status widget", "err", err)
	}
}

type mainActivityPhase uint8

const (
	mainPhaseWorking mainActivityPhase = iota
	mainPhaseThinking
	mainPhaseTool
	mainPhaseWriting
	mainPhaseRetrying
	mainPhaseStalled
	mainPhaseMonitoring
	mainPhaseQueued
	mainPhaseOffline
	mainPhaseAttention
	mainPhaseDone
	mainPhaseFailed
)

type mainTranscriptSummary struct {
	runTarget      string
	phase          mainActivityPhase
	toolName       string
	completedTools int
	retryAttempt   int
	promptPreview  string
	failure        string
}

func summarizeMainTranscript(state transcriptState, retry *engine.Retry) mainTranscriptSummary {
	out := mainTranscriptSummary{runTarget: state.runTarget, phase: mainPhaseWorking}
	start := 0
	for i, item := range slices.Backward(state.live) {
		if isTranscriptPrompt(item.Kind) && !item.Queued {
			start = i
			break
		}
	}
	turn := state.live[start:]
	var activeTool string
	var lastNonQueued engine.Item
	hasLast := false
	for _, item := range turn {
		if item.Queued {
			continue
		}
		lastNonQueued = item
		hasLast = true
		if item.Kind == "user" && strings.TrimSpace(item.Text) != "" {
			out.promptPreview = collapseLine(item.Text, maxActivityPromptRunes)
		}
		if item.Kind == "tool" {
			switch item.Status {
			case "done", "error":
				out.completedTools++
			case "", "running":
				activeTool = item.Name
			}
		}
		if item.Failure != "" {
			out.failure = collapseLine(item.Failure, maxActivityBodyRunes)
		}
	}
	switch {
	case activeTool != "":
		out.phase = mainPhaseTool
		out.toolName = collapseLine(activeTool, maxActivityToolRunes)
	case retry != nil && retry.Attempt > 0:
		out.phase = mainPhaseRetrying
		out.retryAttempt = retry.Attempt
	case hasLast && lastNonQueued.Kind == "thinking":
		out.phase = mainPhaseThinking
	case hasLast && lastNonQueued.Kind == "assistant" && strings.TrimSpace(lastNonQueued.Text) != "":
		out.phase = mainPhaseWriting
	}
	return out
}

type mainActivityInput struct {
	BotID          string
	BotName        string
	Avatar         string
	AvatarImage    botAvatarImage
	SessionID      int64
	State          api.BoardAttentionSessionState
	Busy           bool
	Since          int64
	StalledAt      int64
	ToolStartedAt  int64
	ActiveMonitors int
	TaskKey        string
	TaskTitle      string
	Question       *api.BoardAttentionQuestion
	Transcript     mainTranscriptSummary
}

func shortActionTag(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:4])
}

func isShortHexTag(s string) bool {
	if len(s) != 8 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func mainActivityKind(botID string) string {
	if notificationSegment(botID) && len(mainActivityKindPrefix+botID) <= 64 {
		return mainActivityKindPrefix + botID
	}
	return mainActivityKindPrefix + shortActionTag(botID)
}

func parseMainActivityKind(kind string) (string, bool) {
	botID, ok := strings.CutPrefix(kind, mainActivityKindPrefix)
	if !ok || !notificationSegment(botID) {
		return "", false
	}
	return botID, true
}

func formatStopActionID(runTarget string) string {
	return "stop:" + shortActionTag(runTarget)
}

func formatAnswerActionID(questionID string, idx int) string {
	return "answer:" + shortActionTag(questionID) + ":" + strconv.Itoa(idx)
}

type parsedActivityAction struct {
	kind string // "stop" or "answer"
	tag  string
	idx  int
}

func parseActivityActionID(id string) (parsedActivityAction, bool) {
	parts := strings.Split(id, ":")
	switch len(parts) {
	case 2:
		if parts[0] != "stop" || !isShortHexTag(parts[1]) {
			return parsedActivityAction{}, false
		}
		return parsedActivityAction{kind: "stop", tag: parts[1]}, true
	case 3:
		if parts[0] != "answer" || !isShortHexTag(parts[1]) {
			return parsedActivityAction{}, false
		}
		idx, err := strconv.Atoi(parts[2])
		if err != nil || idx < 0 || idx > 2 || strconv.Itoa(idx) != parts[2] {
			return parsedActivityAction{}, false
		}
		return parsedActivityAction{kind: "answer", tag: parts[1], idx: idx}, true
	default:
		return parsedActivityAction{}, false
	}
}

func collapseLine(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || s == "" {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func resolveMainPhase(in mainActivityInput, now time.Time) (mainActivityPhase, bool) {
	if in.Question != nil || in.State == api.BoardAttentionSessionStateAttention {
		return mainPhaseAttention, true
	}
	switch in.State {
	case api.BoardAttentionSessionStateAttention:
		return mainPhaseAttention, true
	case api.BoardAttentionSessionStateOffline:
		return mainPhaseOffline, true
	case api.BoardAttentionSessionStateQueued:
		return mainPhaseQueued, true
	case api.BoardAttentionSessionStateFailed:
		return mainPhaseFailed, false
	case api.BoardAttentionSessionStateDone:
		return mainPhaseDone, false
	case api.BoardAttentionSessionStateRunning:
		// Handled below with Busy.
	}
	if in.State == api.BoardAttentionSessionStateRunning || in.Busy {
		if in.StalledAt > 0 && now.UnixMilli() >= in.StalledAt {
			return mainPhaseStalled, true
		}
		if in.ActiveMonitors > 0 && !in.Busy {
			return mainPhaseMonitoring, true
		}
		switch in.Transcript.phase {
		case mainPhaseTool, mainPhaseThinking, mainPhaseWriting, mainPhaseRetrying:
			return in.Transcript.phase, true
		case mainPhaseWorking, mainPhaseStalled, mainPhaseMonitoring, mainPhaseQueued, mainPhaseOffline, mainPhaseAttention, mainPhaseDone, mainPhaseFailed:
			// Fall through to ToolStartedAt / generic Working.
		}
		if in.ToolStartedAt > 0 {
			return mainPhaseTool, true
		}
		return mainPhaseWorking, true
	}
	return mainPhaseDone, false
}

func mainRunKey(in mainActivityInput, phase mainActivityPhase) string {
	if phase == mainPhaseAttention && in.Question != nil && in.Question.Id != "" {
		return "q:" + in.Question.Id
	}
	return strconv.FormatInt(in.Since, 10) + ":" + strconv.FormatInt(in.SessionID, 10)
}

type activityRenderSpec struct {
	status    string
	detail    string
	secondary string
	symbol    string
	tint      widget.Color
	pillBG    widget.Color
	timer     time.Time
	stale     time.Time
}

func activityThemeColors() (light, dark tokens.Colors) {
	return tokens.Light(), tokens.Dark()
}

func tokenColor(light, dark uint32) widget.Color {
	return widget.RGB(light).Dark(widget.RGB(dark))
}

func tokenAlpha(light uint32, la float32, dark uint32, da float32) widget.Color {
	return widget.RGBA(light, la).Dark(widget.RGBA(dark, da))
}

func taskLabel(in mainActivityInput) string {
	key := strings.TrimSpace(in.TaskKey)
	title := collapseLine(in.TaskTitle, 48)
	switch {
	case key != "" && title != "":
		return key + " · " + title
	case key != "":
		return key
	default:
		return title
	}
}

func renderSpecForMain(in mainActivityInput, phase mainActivityPhase, stopping, answering bool, note string) activityRenderSpec {
	light, dark := activityThemeColors()
	green := tokenColor(light.Green, dark.Green)
	amber := tokenColor(light.Orange, dark.Orange)
	blue := tokenColor(light.BlueSolid, dark.BlueSolid)
	red := tokenColor(light.Red, dark.Red)
	greenBG := tokenAlpha(light.GreenSolid, 0.14, dark.GreenSolid, 0.22)
	amberBG := tokenAlpha(light.OrangeSolid, 0.16, dark.OrangeSolid, 0.24)
	blueBG := tokenAlpha(light.BlueSolid, 0.14, dark.BlueSolid, 0.22)
	redBG := tokenAlpha(light.RedSolid, 0.14, dark.RedSolid, 0.22)

	spec := activityRenderSpec{
		symbol: "bolt.fill",
		tint:   green,
		pillBG: greenBG,
	}
	runningSince := func() time.Time {
		if in.Since > 0 {
			return time.UnixMilli(in.Since)
		}
		return time.Time{}
	}
	staleAt := func() time.Time {
		if in.StalledAt > 0 {
			return time.UnixMilli(in.StalledAt)
		}
		return time.Time{}
	}
	prompt := in.Transcript.promptPreview
	task := taskLabel(in)

	switch phase {
	case mainPhaseAttention:
		spec.status = "Reply"
		spec.symbol = "hand.raised.fill"
		spec.tint = amber
		spec.pillBG = amberBG
		if in.Question != nil && strings.TrimSpace(in.Question.Text) != "" {
			spec.detail = collapseLine(in.Question.Text, maxActivityQuestionRunes)
		} else {
			spec.detail = "Needs your reply"
		}
		spec.secondary = task
	case mainPhaseThinking:
		spec.status = "Working"
		spec.detail = cmp.Or(prompt, "Thinking…")
		spec.symbol = "sparkles"
		spec.timer = runningSince()
		spec.stale = staleAt()
		if in.Transcript.completedTools > 0 {
			spec.secondary = fmt.Sprintf("%d tool steps done", in.Transcript.completedTools)
		}
	case mainPhaseTool:
		spec.status = "Working"
		spec.symbol = "wrench.and.screwdriver.fill"
		spec.timer = runningSince()
		spec.stale = staleAt()
		if in.Transcript.toolName != "" {
			spec.detail = "Running " + in.Transcript.toolName
		} else {
			spec.detail = "Running tool…"
		}
		spec.secondary = prompt
		if spec.secondary == "" && in.Transcript.completedTools > 0 {
			spec.secondary = fmt.Sprintf("%d tool steps done", in.Transcript.completedTools)
		}
	case mainPhaseWriting:
		spec.status = "Working"
		spec.detail = cmp.Or(prompt, "Writing reply…")
		spec.symbol = "text.bubble.fill"
		spec.timer = runningSince()
		spec.stale = staleAt()
		if in.Transcript.completedTools > 0 {
			spec.secondary = fmt.Sprintf("%d tool steps done", in.Transcript.completedTools)
		}
	case mainPhaseRetrying:
		spec.status = "Retry"
		spec.symbol = "arrow.clockwise"
		spec.tint = amber
		spec.pillBG = amberBG
		spec.timer = runningSince()
		spec.stale = staleAt()
		if in.Transcript.retryAttempt > 0 {
			spec.detail = fmt.Sprintf("Retrying attempt %d", in.Transcript.retryAttempt)
		} else {
			spec.detail = "Retrying…"
		}
		spec.secondary = prompt
	case mainPhaseStalled:
		spec.status = "Stalled"
		spec.detail = cmp.Or(prompt, "No recent activity")
		spec.symbol = "exclamationmark.triangle.fill"
		spec.tint = amber
		spec.pillBG = amberBG
		spec.timer = runningSince()
		spec.secondary = "Tap to check"
	case mainPhaseMonitoring:
		spec.status = "Active"
		spec.symbol = "eye.fill"
		spec.tint = blue
		spec.pillBG = blueBG
		spec.timer = runningSince()
		if in.ActiveMonitors > 1 {
			spec.detail = fmt.Sprintf("%d monitors active", in.ActiveMonitors)
		} else {
			spec.detail = "1 monitor active"
		}
		spec.secondary = prompt
	case mainPhaseQueued:
		spec.status = "Queued"
		spec.detail = cmp.Or(prompt, "Waiting to start")
		spec.symbol = "clock.fill"
		spec.tint = blue
		spec.pillBG = blueBG
		spec.timer = runningSince()
	case mainPhaseOffline:
		spec.status = "Offline"
		spec.detail = "Waiting for Runner to reconnect"
		spec.symbol = "wifi.slash"
		spec.tint = amber
		spec.pillBG = amberBG
		spec.secondary = prompt
	case mainPhaseFailed:
		spec.status = "Failed"
		spec.detail = cmp.Or(in.Transcript.failure, "Run failed — tap to inspect")
		spec.symbol = "xmark.circle.fill"
		spec.tint = red
		spec.pillBG = redBG
		spec.secondary = prompt
	case mainPhaseDone:
		spec.status = "Done"
		spec.detail = cmp.Or(prompt, "Reply ready")
		spec.symbol = "checkmark.circle.fill"
	case mainPhaseWorking:
		spec.status = "Working"
		spec.detail = cmp.Or(prompt, "Working…")
		spec.timer = runningSince()
		spec.stale = staleAt()
		if in.Transcript.completedTools > 0 {
			spec.secondary = fmt.Sprintf("%d tool steps done", in.Transcript.completedTools)
		}
	}

	if stopping {
		spec.status = "Stopping"
		spec.detail = "Stopping current run…"
		spec.timer = time.Time{}
		spec.stale = time.Time{}
	}
	if answering {
		spec.status = "Sending"
		if note != "" {
			spec.detail = collapseLine(note, maxActivityBodyRunes)
		} else {
			spec.detail = "Sending reply…"
		}
	} else if note != "" {
		spec.secondary = collapseLine(note, maxActivityBodyRunes)
	}
	return spec
}

func buildMainActivityActions(in mainActivityInput, phase mainActivityPhase, stopping, answering bool) []widget.ActivityAction {
	if stopping || answering {
		return nil
	}
	switch phase {
	case mainPhaseAttention:
		if in.Question == nil || len(in.Question.Options) == 0 || len(in.Question.Options) > 3 {
			return nil
		}
		actions := make([]widget.ActivityAction, 0, len(in.Question.Options))
		for i, opt := range in.Question.Options {
			title := collapseLine(opt, maxActivityActionRunes)
			if title == "" {
				return nil
			}
			symbol := ""
			if len(in.Question.Options) == 2 {
				if i == 0 {
					symbol = "checkmark"
				} else {
					symbol = "xmark"
				}
			}
			actions = append(actions, widget.ActivityAction{
				ID:     formatAnswerActionID(in.Question.Id, i),
				Title:  title,
				Symbol: symbol,
			})
		}
		return actions
	case mainPhaseWorking, mainPhaseThinking, mainPhaseTool, mainPhaseWriting, mainPhaseRetrying, mainPhaseStalled:
		if in.Transcript.runTarget == "" {
			return nil
		}
		return []widget.ActivityAction{{
			ID:     formatStopActionID(in.Transcript.runTarget),
			Title:  "Stop",
			Symbol: "stop.fill",
		}}
	case mainPhaseMonitoring, mainPhaseQueued, mainPhaseOffline, mainPhaseDone, mainPhaseFailed:
		return nil
	}
	return nil
}

func buildActionButtons(actions []widget.ActivityAction, phase mainActivityPhase) widget.View {
	if len(actions) == 0 {
		return nil
	}
	light, dark := activityThemeColors()
	primaryBG := tokenColor(light.Primary, dark.Primary)
	primaryFG := tokenColor(light.PrimaryForeground, dark.PrimaryForeground)
	secondaryBG := tokenColor(light.Accent, dark.Accent)
	dangerBG := tokenAlpha(light.RedSolid, 0.14, dark.RedSolid, 0.22)
	dangerFG := tokenColor(light.Red, dark.Red)

	children := make([]widget.View, 0, len(actions))
	for i, act := range actions {
		bg, fg := secondaryBG, widget.Color{}
		if phase == mainPhaseAttention && i == 0 {
			bg, fg = primaryBG, primaryFG
		} else if strings.HasPrefix(act.ID, "stop:") {
			bg, fg = dangerBG, dangerFG
		}
		var label widget.View = widget.Text{
			Content: act.Title,
			Style: widget.Style{
				TextStyle:  widget.Caption,
				FontWeight: ui.Semibold,
				Color:      fg,
				MaxLines:   1,
				MinScale:   0.75,
			},
		}
		if act.Symbol != "" {
			label = widget.Row{
				Style: widget.Style{Gap: 4, AlignItems: widget.AlignCenter},
				Children: []widget.View{
					widget.Symbol{Name: act.Symbol, Style: widget.Style{FontSize: 11, FontWeight: ui.Semibold, Color: fg}},
					label,
				},
			}
		}
		children = append(children, widget.Button{
			Action: act.ID,
			Style: widget.Style{
				FillWidth:    true,
				Background:   bg,
				CornerRadius: 999,
				Padding:      core.Symmetric(8, 12),
			},
			Children: []widget.View{label},
		})
	}
	return widget.Row{
		Style:    widget.Style{Gap: 8, FillWidth: true, AlignItems: widget.AlignCenter},
		Children: children,
	}
}

func activityAvatarData(in mainActivityInput) []byte {
	if in.Avatar == bot.AvatarUpload && len(in.AvatarImage.data) > 0 {
		return in.AvatarImage.data
	}
	mascot, hasMascot := strings.CutPrefix(in.Avatar, "mascot:")
	var path string
	switch {
	case hasMascot && slices.Contains(bot.Mascots, mascot):
		path = "bots/" + mascot + ".webp"
	case in.BotID == "default":
		path = "dex-avatar.png"
	default:
		// Match the code-point hash in Web's bot-avatar.tsx.
		hash := 0
		for _, r := range cmp.Or(in.BotID, in.BotName) {
			hash = (hash*31 + int(r)) % len(bot.Mascots)
		}
		path = "bots/" + bot.Mascots[hash] + ".webp"
	}
	data, _ := assets.BotAvatars.ReadFile(path)
	return data
}

func activityAvatarBadge(data []byte, tint widget.Color) widget.Stack {
	// Live Activity geometry is fixed across shell density modes.
	const avatarRadius, dotSize = 10, 8
	return widget.Stack{
		Style: widget.Style{AlignItems: widget.AlignEnd},
		Children: []widget.View{
			widget.Image{Data: data, Cover: true, Style: widget.Style{Width: 34, Height: 34, CornerRadius: avatarRadius}},
			widget.Rectangle{Fill: tint, Style: widget.Style{Width: dotSize, Height: dotSize, CornerRadius: dotSize / 2}},
		},
	}
}

func buildMainActivityContent(target string, in mainActivityInput, phase mainActivityPhase, stopping, answering bool, note string) widget.ActivityContent {
	light, dark := activityThemeColors()
	title := cmp.Or(strings.TrimSpace(in.BotName), strings.TrimSpace(in.BotID), "Dex")
	link := statusOpenURL
	if notificationSegment(in.BotID) {
		link = statusLink(target, "/b/"+in.BotID)
	}
	spec := renderSpecForMain(in, phase, stopping, answering, note)
	actions := buildMainActivityActions(in, phase, stopping, answering)

	content := widget.ActivityContent{
		Title:      title,
		Body:       spec.detail,
		Status:     spec.status,
		Timer:      spec.timer,
		Symbol:     spec.symbol,
		Actions:    actions,
		URL:        link,
		Tint:       spec.tint,
		Background: tokenColor(light.Card, dark.Card),
		Stale:      spec.stale,
	}
	if runtime.GOOS == "android" {
		return content
	}

	var trailing widget.View
	if !spec.timer.IsZero() {
		trailing = widget.Date{
			Time:   spec.timer,
			Format: widget.Timer,
			Style: widget.Style{
				TextStyle:   widget.Caption,
				FontWeight:  ui.Semibold,
				FontVariant: core.FontTabularNums,
				Color:       spec.tint,
				MaxLines:    1,
			},
		}
	} else {
		trailing = widget.Text{
			Content: spec.status,
			Style: widget.Style{
				TextStyle:    widget.Caption2,
				FontWeight:   ui.Semibold,
				Color:        spec.tint,
				Background:   spec.pillBG,
				CornerRadius: 999,
				Padding:      core.Symmetric(4, 8),
				MaxLines:     1,
			},
		}
	}

	var lockIcon widget.View = widget.Symbol{Name: spec.symbol, Style: widget.Style{TextStyle: widget.Subheadline, FontWeight: ui.Semibold, Color: spec.tint}}
	if data := activityAvatarData(in); len(data) > 0 {
		badge := activityAvatarBadge(data, spec.tint)
		lockIcon, content.Leading = badge, badge
		compact := widget.Image{Data: data, Cover: true, Style: widget.Style{Width: 20, Height: 20, CornerRadius: 6}}
		content.CompactLeading, content.Minimal = compact, compact
	}
	lockChildren := []widget.View{
		widget.Row{
			Style: widget.Style{Gap: 6, AlignItems: widget.AlignCenter, FillWidth: true},
			Children: []widget.View{
				lockIcon,
				widget.Text{Content: title, Style: widget.Style{TextStyle: widget.Headline, FontWeight: ui.Semibold, Color: widget.Primary, MaxLines: 1, MinScale: 0.85}},
				widget.Spacer{},
				trailing,
			},
		},
		widget.Text{Content: spec.detail, Style: widget.Style{TextStyle: widget.Subheadline, Color: widget.Primary, MaxLines: 2}},
	}
	if spec.secondary != "" {
		lockChildren = append(lockChildren, widget.Text{
			Content: spec.secondary,
			Style:   widget.Style{TextStyle: widget.Caption, Color: widget.Secondary, MaxLines: 1},
		})
	}
	actionRow := buildActionButtons(actions, phase)
	if actionRow != nil {
		lockChildren = append(lockChildren, actionRow)
	}

	content.LockScreen = widget.Column{
		Style:    widget.Style{AlignItems: widget.AlignStart, FillWidth: true, Gap: 8, Padding: core.All(16)},
		Children: lockChildren,
	}
	// The iOS center, bottom and compact trailing regions use the top-level
	// details, actions and timer or status. This saves space in the state.
	return fitActivityContent(content)
}

func fitActivityContent(c widget.ActivityContent) widget.ActivityContent {
	if _, err := widget.ActivityState(c); errors.Is(err, widget.ErrActivityTooLarge) {
		c.LockScreen = nil
		c.Center = nil
		c.Leading = nil
		c.CompactLeading = nil
		c.Minimal = nil
	}
	return c
}

type mainRenderKey struct {
	target       string
	botName      string
	avatar       string
	avatarDigest [sha256.Size]byte
	sessionID    int64
	phase        mainActivityPhase
	status       string
	detail       string
	secondary    string
	since        int64
	stalledAt    int64
	runTarget    string
	question     string
	options      string
	stopping     bool
	answering    bool
}

type trackedMainActivity struct {
	activity            *widget.Activity
	botID               string
	botName             string
	target              string
	sessionID           int64
	runKey              string
	runTarget           string
	questionID          string
	questionOptions     []string
	lastAlertQuestionID string
	lastRenderKey       mainRenderKey
	stopping            bool
	answering           bool
	lastInput           mainActivityInput
	lastPhase           mainActivityPhase
	lastContent         widget.ActivityContent
}

type nativeStatus struct {
	mu        sync.Mutex
	seeded    bool
	adopted   map[string]*widget.Activity
	legacy    []*widget.Activity
	mains     map[string]*trackedMainActivity
	dismissed map[string]string
}

func (n *nativeStatus) ensureMaps() {
	if n.adopted == nil {
		n.adopted = map[string]*widget.Activity{}
	}
	if n.mains == nil {
		n.mains = map[string]*trackedMainActivity{}
	}
	if n.dismissed == nil {
		n.dismissed = map[string]string{}
	}
}

func startNativeStatus() *nativeStatus {
	n := &nativeStatus{}
	n.ensureMaps()
	if widget.ActivitiesEnabled() {
		for _, activity := range widget.Activities() {
			if botID, ok := parseMainActivityKind(activity.Kind()); ok {
				n.adopted[botID] = activity
			} else if activity.Kind() == statusActivityKind {
				n.legacy = append(n.legacy, activity)
			}
		}
	}
	return n
}

func (n *nativeStatus) updateWidget(target string, s workspaceStatus) {
	publishStatusWidget(s, statusLink(target, s.Route))
}

func (n *nativeStatus) popAdoptedLocked(botID string) *widget.Activity {
	if activity := n.adopted[botID]; activity != nil {
		delete(n.adopted, botID)
		return activity
	}
	if len(n.legacy) > 0 {
		activity := n.legacy[0]
		n.legacy = n.legacy[1:]
		return activity
	}
	return nil
}

func (n *nativeStatus) syncMainActivities(target string, sessions []mainActivityInput, now time.Time) {
	if n == nil || !widget.ActivitiesEnabled() {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ensureMaps()

	seen := make(map[string]bool, len(sessions))
	for _, in := range sessions {
		if in.BotID == "" {
			continue
		}
		seen[in.BotID] = true
		phase, active := resolveMainPhase(in, now)
		if !active {
			n.endTrackedLocked(target, in.BotID, &in, phase, now)
			continue
		}
		runKey := mainRunKey(in, phase)
		if dismissed := n.dismissed[in.BotID]; dismissed != "" {
			if dismissed == runKey {
				continue
			}
			delete(n.dismissed, in.BotID)
		}

		tracked := n.mains[in.BotID]
		stopping := tracked != nil && tracked.stopping && in.Transcript.runTarget != "" && tracked.runTarget == in.Transcript.runTarget
		questionID := ""
		var questionOptions []string
		if phase == mainPhaseAttention && in.Question != nil {
			questionID = in.Question.Id
			questionOptions = in.Question.Options
		}
		answering := tracked != nil && tracked.answering && questionID != "" && tracked.questionID == questionID

		spec := renderSpecForMain(in, phase, stopping, answering, "")
		key := mainRenderKey{
			target:       target,
			botName:      cmp.Or(strings.TrimSpace(in.BotName), strings.TrimSpace(in.BotID), "Dex"),
			avatar:       in.Avatar,
			avatarDigest: in.AvatarImage.digest,
			sessionID:    in.SessionID,
			phase:        phase,
			status:       spec.status,
			detail:       spec.detail,
			secondary:    spec.secondary,
			since:        in.Since,
			stalledAt:    in.StalledAt,
			runTarget:    in.Transcript.runTarget,
			question:     questionID,
			options:      strings.Join(questionOptions, "\x00"),
			stopping:     stopping,
			answering:    answering,
		}
		if tracked != nil && tracked.lastRenderKey == key {
			continue
		}

		content := buildMainActivityContent(target, in, phase, stopping, answering, "")
		if tracked == nil {
			activity := n.popAdoptedLocked(in.BotID)
			if activity == nil {
				var err error
				activity, err = widget.StartActivity(mainActivityKind(in.BotID), content)
				if err != nil {
					slog.Warn("start Dex Main Live Activity", "bot", in.BotID, "err", err)
					continue
				}
			} else if err := activity.Update(content); err != nil {
				if errors.Is(err, widget.ErrActivityEnded) {
					n.dismissed[in.BotID] = runKey
				} else {
					slog.Warn("update adopted Dex Main Live Activity", "bot", in.BotID, "err", err)
				}
				continue
			}
			alerted := ""
			if !n.seeded && questionID != "" {
				alerted = questionID
			}
			n.mains[in.BotID] = &trackedMainActivity{
				activity:            activity,
				botID:               in.BotID,
				botName:             key.botName,
				target:              target,
				sessionID:           in.SessionID,
				runKey:              runKey,
				runTarget:           in.Transcript.runTarget,
				questionID:          questionID,
				questionOptions:     append([]string(nil), questionOptions...),
				lastAlertQuestionID: alerted,
				lastRenderKey:       key,
				stopping:            stopping,
				answering:           answering,
				lastInput:           in,
				lastPhase:           phase,
				lastContent:         content,
			}
			continue
		}

		var err error
		if n.seeded && phase == mainPhaseAttention && questionID != "" && tracked.lastAlertQuestionID != questionID {
			err = tracked.activity.Alert(content, key.botName, spec.detail)
			if err == nil {
				tracked.lastAlertQuestionID = questionID
			}
		} else {
			err = tracked.activity.Update(content)
		}
		if err != nil {
			if errors.Is(err, widget.ErrActivityEnded) {
				delete(n.mains, in.BotID)
				n.dismissed[in.BotID] = runKey
			} else {
				slog.Warn("update Dex Main Live Activity", "bot", in.BotID, "err", err)
			}
			continue
		}
		if !n.seeded && questionID != "" {
			tracked.lastAlertQuestionID = questionID
		}
		tracked.botName = key.botName
		tracked.target = target
		tracked.sessionID = in.SessionID
		tracked.runKey = runKey
		tracked.runTarget = in.Transcript.runTarget
		tracked.questionID = questionID
		tracked.questionOptions = append([]string(nil), questionOptions...)
		tracked.lastRenderKey = key
		tracked.stopping = stopping
		tracked.answering = answering
		tracked.lastInput = in
		tracked.lastPhase = phase
		tracked.lastContent = content
	}

	for botID := range n.mains {
		if !seen[botID] {
			n.endTrackedLocked(target, botID, nil, mainPhaseDone, now)
		}
	}

	if !n.seeded {
		n.seeded = true
		for botID, activity := range n.adopted {
			if err := activity.End(nil, widget.DismissNow); err != nil && !errors.Is(err, widget.ErrActivityEnded) {
				slog.Warn("end orphaned Dex Main Live Activity", "bot", botID, "err", err)
			}
		}
		clear(n.adopted)
		for _, activity := range n.legacy {
			if err := activity.End(nil, widget.DismissNow); err != nil && !errors.Is(err, widget.ErrActivityEnded) {
				slog.Warn("end orphaned legacy Dex Live Activity", "err", err)
			}
		}
		n.legacy = nil
	}
}

func (n *nativeStatus) endTrackedLocked(target, botID string, in *mainActivityInput, phase mainActivityPhase, now time.Time) {
	tracked := n.mains[botID]
	if tracked == nil {
		return
	}
	delete(n.mains, botID)
	var finalIn mainActivityInput
	if in != nil {
		finalIn = *in
		if finalIn.BotName == "" {
			finalIn.BotName = tracked.botName
		}
		if finalIn.Transcript.promptPreview == "" {
			finalIn.Transcript.promptPreview = tracked.lastInput.Transcript.promptPreview
		}
	} else {
		finalIn = tracked.lastInput
		finalIn.Question = nil
	}
	finalIn.Since = 0
	finalIn.StalledAt = 0
	dismiss := widget.DismissAt(now.Add(doneActivityDismissAfter))
	if phase == mainPhaseFailed {
		dismiss = widget.DismissAt(now.Add(failedActivityDismissAfter))
	} else {
		phase = mainPhaseDone
	}
	finalContent := buildMainActivityContent(target, finalIn, phase, false, false, "")
	if err := tracked.activity.End(&finalContent, dismiss); err != nil && !errors.Is(err, widget.ErrActivityEnded) {
		slog.Warn("end Dex Main Live Activity", "bot", botID, "err", err)
	}
}

func (n *nativeStatus) handleAction(ctx context.Context, client *workspaceClient, press widget.ActivityPress, refresh func()) {
	if n == nil || client == nil || press.Activity == nil {
		return
	}
	parsed, ok := parseActivityActionID(press.Action)
	if !ok {
		return
	}

	n.mu.Lock()
	var tracked *trackedMainActivity
	for _, candidate := range n.mains {
		if candidate.activity.ID() == press.Activity.ID() {
			tracked = candidate
			break
		}
	}
	if tracked == nil {
		n.mu.Unlock()
		return
	}

	switch parsed.kind {
	case "stop":
		if tracked.runTarget == "" || shortActionTag(tracked.runTarget) != parsed.tag || tracked.stopping {
			n.mu.Unlock()
			return
		}
		tracked.stopping = true
		activity := tracked.activity
		botID, sessionID, runTarget := tracked.botID, tracked.sessionID, tracked.runTarget
		optimistic := buildMainActivityContent(tracked.target, tracked.lastInput, tracked.lastPhase, true, false, "")
		tracked.lastContent = optimistic
		n.mu.Unlock()

		_ = activity.Update(optimistic)
		reqCtx, cancel := context.WithTimeout(ctx, workspaceRequestTimeout)
		err := client.AbortSession(reqCtx, botID, sessionID, runTarget)
		cancel()
		if err == nil {
			if refresh != nil {
				refresh()
			}
			return
		}
		if _, conflict := errors.AsType[*workspaceConflictError](err); conflict {
			if refresh != nil {
				refresh()
			}
			return
		}
		slog.Warn("stop Dex Main session from Live Activity", "bot", botID, "err", err)
		n.mu.Lock()
		var fallback widget.ActivityContent
		shouldRestore := false
		if current := n.mains[botID]; current != nil && current.activity.ID() == activity.ID() && current.runTarget == runTarget {
			current.stopping = false
			fallback = buildMainActivityContent(current.target, current.lastInput, current.lastPhase, false, false, "Could not stop — tap to open")
			current.lastContent = fallback
			shouldRestore = true
		}
		n.mu.Unlock()
		if shouldRestore {
			_ = activity.Update(fallback)
		}
		if refresh != nil {
			refresh()
		}

	case "answer":
		if tracked.questionID == "" || shortActionTag(tracked.questionID) != parsed.tag || parsed.idx >= len(tracked.questionOptions) || tracked.answering {
			n.mu.Unlock()
			return
		}
		tracked.answering = true
		activity := tracked.activity
		botID, sessionID := tracked.botID, tracked.sessionID
		questionID := tracked.questionID
		optionText := tracked.questionOptions[parsed.idx]
		optimistic := buildMainActivityContent(tracked.target, tracked.lastInput, mainPhaseAttention, false, true, "Sending: "+optionText)
		tracked.lastContent = optimistic
		n.mu.Unlock()

		_ = activity.Update(optimistic)
		reqCtx, cancel := context.WithTimeout(ctx, workspaceRequestTimeout)
		err := client.SendMessage(reqCtx, botID, sessionID, api.MessageInput{
			Id:                uuid.NewV7().String(),
			Text:              optionText,
			AnswersQuestionId: &questionID,
		})
		cancel()
		if err == nil {
			if refresh != nil {
				refresh()
			}
			return
		}
		if _, conflict := errors.AsType[*workspaceConflictError](err); conflict {
			if refresh != nil {
				refresh()
			}
			return
		}
		slog.Warn("answer Dex Main question from Live Activity", "bot", botID, "err", err)
		n.mu.Lock()
		var fallback widget.ActivityContent
		shouldRestore := false
		if current := n.mains[botID]; current != nil && current.activity.ID() == activity.ID() && current.questionID == questionID {
			current.answering = false
			fallback = buildMainActivityContent(current.target, current.lastInput, mainPhaseAttention, false, false, "Could not send — tap to open")
			current.lastContent = fallback
			shouldRestore = true
		}
		n.mu.Unlock()
		if shouldRestore {
			_ = activity.Update(fallback)
		}
		if refresh != nil {
			refresh()
		}
	}
}

func (n *nativeStatus) reset() {
	if n == nil {
		publishStatusWidget(workspaceStatus{}, statusOpenURL)
		return
	}
	n.mu.Lock()
	var toEnd []*widget.Activity
	for _, tracked := range n.mains {
		toEnd = append(toEnd, tracked.activity)
	}
	for _, activity := range n.adopted {
		toEnd = append(toEnd, activity)
	}
	toEnd = append(toEnd, n.legacy...)
	clear(n.mains)
	clear(n.adopted)
	clear(n.dismissed)
	n.legacy = nil
	n.seeded = false
	n.mu.Unlock()

	for _, activity := range toEnd {
		if err := activity.End(nil, widget.DismissNow); err != nil && !errors.Is(err, widget.ErrActivityEnded) {
			slog.Warn("reset Dex Live Activity", "err", err)
		}
	}
	publishStatusWidget(workspaceStatus{}, statusOpenURL)
}
