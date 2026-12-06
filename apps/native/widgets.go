package main

import (
	"cmp"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/widget"
	teapot "github.com/recally-io/dex/apps/native/internal/theme"
)

const statusOpenURL = "dex-workspace://open"
const statusActivityKind = "dex_task"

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

type nativeStatus struct{ activity *widget.Activity }

func startNativeStatus() nativeStatus {
	if widget.ActivitiesEnabled() {
		for _, activity := range widget.Activities() {
			if activity.Kind() == statusActivityKind {
				return nativeStatus{activity: activity}
			}
		}
	}
	return nativeStatus{}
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
	accent := widget.RGB(teapot.Light().Primary).Dark(widget.RGB(teapot.Dark().Primary))
	counts := fmt.Sprintf("%d working · %d attention", s.Working, s.Attention)
	header := widget.Text{Content: "DEX STATUS", Style: widget.Style{TextStyle: widget.Caption2, FontWeight: ui.Bold, Color: accent}}
	titleText := widget.Text{Content: title, Style: widget.Style{TextStyle: widget.Headline, MaxLines: 2}}
	countText := widget.Text{Content: counts, Style: widget.Style{TextStyle: widget.Caption, MaxLines: 1, MinScale: 0.7}}
	column := func(children ...widget.View) widget.Column {
		return widget.Column{Style: widget.Style{AlignItems: widget.AlignStart, FillWidth: true, Gap: 5}, Children: children}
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

func (n *nativeStatus) update(target string, s workspaceStatus) {
	link := statusLink(target, s.Route)
	publishStatusWidget(s, link)
	if !widget.ActivitiesEnabled() {
		return
	}
	content := widget.ActivityContent{Title: cmp.Or(s.Title, "Dex sessions"), Status: "Working", Symbol: "bolt.fill", URL: link}
	if s.Working == 0 {
		content.Status = "Done"
		if s.Attention > 0 {
			content.Status = "Needs attention"
		}
		n.end(&content, widget.DismissDefault)
		return
	}
	if s.Working > 1 {
		content.Status = fmt.Sprintf("%d working", s.Working)
	}
	if n.activity != nil {
		if err := n.activity.Update(content); err != nil {
			slog.Warn("update Dex Live Activity", "err", err)
		}
		return
	}
	activity, err := widget.StartActivity(statusActivityKind, content)
	if err != nil {
		slog.Warn("start Dex Live Activity", "err", err)
		return
	}
	n.activity = activity
}

func (n *nativeStatus) end(final *widget.ActivityContent, dismissal widget.Dismissal) {
	if n.activity == nil {
		return
	}
	if err := n.activity.End(final, dismissal); err != nil {
		slog.Warn("end Dex Live Activity", "err", err)
	}
	n.activity = nil
}

func (n *nativeStatus) reset() {
	n.end(nil, widget.DismissNow)
	publishStatusWidget(workspaceStatus{}, statusOpenURL)
}
