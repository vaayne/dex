//go:build !js

package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

func TestUserOpensNotificationOnlyInItsWorkspace(t *testing.T) {
	t.Parallel()
	const target = "https://dex.example"
	var opened string
	host := workspaceHost{target: target, send: func(name string, detail any) {
		if name != "dex-native-navigate" {
			t.Fatalf("unexpected event %q", name)
		}
		opened = detail.(string)
	}}
	foreign := formatNotificationID("local", "notice", "default", "12", "item-1")
	host.openNotification(foreign)
	host.setReady(true)
	if opened != "" {
		t.Fatalf("opened %q from a different workspace", opened)
	}
	host.setReady(false)
	id := formatNotificationID(target, "ask", "default", "main", "question-1")
	host.openNotification(id)
	if opened != "" {
		t.Fatalf("opened %q before sign-in", opened)
	}
	host.setReady(true)
	if opened != "/b/default" {
		t.Fatalf("opened %q, want Main", opened)
	}
	host.openNotification(formatNotificationID(target, "notice", "my-bot", "23", "item-2"))
	if opened != "/b/my-bot/s/23" {
		t.Fatalf("opened %q, want the session", opened)
	}
}

func TestUserAllowsNotificationsOnTheFirstNotice(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{target: "local"}
		var notices nativeNotifications
		return core.View{Children: []core.Node{
			ui.Button{Text: "Count", OnPress: func() { host.setBadge(cx, &notices, 2) }},
			ui.Button{Text: "Notify", OnPress: func() {
				notices.show(cx, host.target, hostMessage{Kind: "ask", BotID: "default", SessionSeg: "main", ItemID: "question", Title: "Question", Body: "Please answer"})
			}},
			ui.Button{Text: "Clear", OnPress: func() { host.setBadge(cx, &notices, -3) }},
		}}
	})
	app.Press("role:button Count")
	if app.NotificationPermission != core.NotificationsNotAsked || len(app.Notifications) != 0 || app.Badge != 2 {
		t.Fatal("setting a badge asked for permission or showed a notification")
	}
	app.Press("role:button Notify")
	want := formatNotificationID("local", "ask", "default", "main", "question")
	if app.NotificationPermission != core.NotificationsGranted || len(app.Notifications) != 1 || app.Notifications[0].ID != want {
		t.Fatalf("permission=%v notifications=%v; want granted and %q", app.NotificationPermission, app.Notifications, want)
	}
	app.Press("role:button Clear")
	if app.Badge != 0 {
		t.Fatalf("badge = %d, want 0", app.Badge)
	}
}

func TestUserOpensSessionFromNotifyUserNotification(t *testing.T) {
	t.Parallel()
	var opened string
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		host := workspaceHost{target: "local", ready: true, send: func(name string, detail any) {
			if name != "dex-native-navigate" {
				t.Fatalf("unexpected event %q", name)
			}
			opened = detail.(string)
		}}
		cx.OnNotificationPress(host.openNotification)
		var notices nativeNotifications
		return ui.Button{Text: "Notify", OnPress: func() {
			notices.show(cx, host.target, hostMessage{Kind: "notice", BotID: "default", SessionSeg: "23", ItemID: "notify:default/42", Title: "Dex", Body: "Task complete"})
		}}
	})

	app.Press("role:button Notify")
	if len(app.Notifications) != 1 || app.Notifications[0].Body != "Task complete" {
		t.Fatalf("shown notifications = %v, want the notify_user message", app.Notifications)
	}
	app.PressNotification(app.Notifications[0].ID)
	if opened != "/b/default/s/23" {
		t.Fatalf("opened %q, want the session", opened)
	}
}

func TestUserSeesOneNotificationForEachNoticeID(t *testing.T) {
	t.Parallel()
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		var notices nativeNotifications
		show := func(body string) {
			notices.show(cx, "local", hostMessage{
				Kind: "notice", BotID: "default", SessionSeg: "main", ItemID: "notify:default/42",
				Title: "Dex", Body: body,
			})
		}
		return core.View{Children: []core.Node{
			ui.Button{Text: "First", OnPress: func() { show("First delivery") }},
			ui.Button{Text: "Repeat", OnPress: func() { show("Repeat delivery") }},
			ui.Button{Text: "Reset", OnPress: notices.clearPending},
		}}
	})
	app.Press("role:button First")
	app.Press("role:button Repeat")
	if len(app.Notifications) != 1 || app.Notifications[0].Body != "First delivery" {
		t.Fatalf("the duplicate changed the notice: %+v", app.Notifications)
	}
	app.Press("role:button Reset")
	app.Press("role:button Repeat")
	if len(app.Notifications) != 1 || app.Notifications[0].Body != "Repeat delivery" {
		t.Fatalf("the reset kept the old notice ID: %+v", app.Notifications)
	}
}

func TestUserCannotOpenMalformedNotificationRoutes(t *testing.T) {
	t.Parallel()
	for _, id := range []string{
		"dex:unknown:ask:default:main:item", "dex:babababa:unknown:default:main:item",
		"dex:babababa:ask:..:main:item", "dex:babababa:ask:bad/bot:main:item",
		"dex:babababa:ask:default:-1:item", "dex:babababa:ask:default:01:item",
		"dex:zzzzzzzz:notice:default:23:notify:default/42",
		"dex:BABABABA:notice:default:23:notify:default/42",
		"dex:babababa:notice:bad/bot:23:notify:default/42",
		"dex:babababa:notice:default:0:notify:default/42",
		"dex:babababa:ask:default:main:", "dex:babababa:notice:default:23:notify:\n",
	} {
		if _, route, ok := parseNotificationID(id); ok {
			t.Errorf("parsed %q as %q", id, route)
		}
	}
}
