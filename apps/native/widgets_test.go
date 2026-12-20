package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/widget"
)

func TestUserSeesWorkspaceStatusAndActivity(t *testing.T) {
	// The widget test host is process-wide.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return core.View{} }, nsgotest.Widgets(true), nsgotest.LiveActivities(true))
	prior, err := widget.StartActivity("dex_task", widget.ActivityContent{Title: "Before relaunch"})
	if err != nil {
		t.Fatal(err)
	}
	const target = "https://dex.example"
	host := workspaceHost{target: target, status: startNativeStatus()}
	if got := app.LiveActivities(); len(got) != 1 || got[0].End != nil {
		t.Fatalf("launch ended the activity: %+v", got)
	}

	host.status.update(target, workspaceStatus{Working: 2, Attention: 1, Title: "Build docs", Route: "/b/default/s/42"})
	entries := app.Widgets()["dex_status"]
	if len(entries) != 1 || len(entries[0].Families) != 4 || entries[0].URL != statusLink(target, "/b/default/s/42") {
		t.Fatalf("widget entry = %+v", entries)
	}
	got := app.LiveActivities()
	if len(got) != 1 || got[0].Activity.ID() != prior.ID() || len(got[0].Changes) != 2 {
		t.Fatalf("activity was not adopted: %+v", got)
	}
	if content := got[0].Changes[1].Content; content.Title != "Build docs" || content.Status != "2 working" || !content.Timer.IsZero() || content.URL != entries[0].URL {
		t.Fatalf("activity content = %+v", content)
	}

	host.status.update(target, workspaceStatus{Working: 0, Attention: 1, Title: "", Route: "/board"})
	if end := app.LiveActivities()[0].End; end == nil || end.Dismissal != widget.DismissDefault {
		t.Fatalf("completion = %+v", end)
	}
	host.status.update(target, workspaceStatus{Working: 1, Attention: 0, Title: "Build again", Route: "/b/default"})
	host.switchTarget("https://other.example")
	records := app.LiveActivities()
	if len(records) != 2 {
		t.Fatalf("expected a new activity: %+v", records)
	}
	for _, record := range records {
		if record.Activity.ID() != prior.ID() && (record.End == nil || record.End.Dismissal != widget.DismissNow) {
			t.Fatalf("workspace switch kept activity: %+v", record)
		}
	}
	if entries := app.Widgets()["dex_status"]; len(entries) != 1 || entries[0].URL != "dex-workspace://open" {
		t.Fatalf("workspace switch kept widget route: %+v", entries)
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
