package main

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/internal/api"
)

func workspaceTag(target string) string {
	hash := sha256.Sum256([]byte("dex/workspace/" + target))
	return hex.EncodeToString(hash[:4])
}

func formatNotificationID(target, kind, botID, sessionSeg, itemID string) string {
	return strings.Join([]string{"dex", workspaceTag(target), kind, botID, sessionSeg, itemID}, ":")
}

func notificationSegment(value string) bool {
	return value != "" && !strings.ContainsFunc(value, func(c rune) bool {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			return false
		default:
			return true
		}
	})
}

func parseNotificationID(id string) (tag, route string, ok bool) {
	// The last field is an opaque item ID, such as notify:default/42.
	parts := strings.SplitN(id, ":", 6)
	if len(parts) != 6 || parts[0] != "dex" || len(parts[1]) != 8 || (parts[2] != "ask" && parts[2] != "notice") ||
		!notificationSegment(parts[3]) || parts[5] == "" || strings.ContainsFunc(parts[5], func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", "", false
	}
	if _, err := hex.DecodeString(parts[1]); err != nil || strings.ToLower(parts[1]) != parts[1] {
		return "", "", false
	}
	route = "/b/" + parts[3]
	if seg := parts[4]; seg != "main" {
		n, err := strconv.ParseInt(seg, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != seg {
			return "", "", false
		}
		route += "/s/" + seg
	}
	return parts[1], route, true
}

func (h *workspaceHost) openNotification(id string) {
	if tag, route, ok := parseNotificationID(id); ok && h.target != "" && tag == workspaceTag(h.target) {
		h.openRoute(route)
	}
}

type nativeNotifications struct {
	requested  bool
	pending    []core.Notification // Non-nil while the first permission request is outstanding.
	badge      int
	generation uint64
}

func (n *nativeNotifications) clearPending() {
	n.generation++
	if n.pending != nil {
		n.pending = n.pending[:0]
	}
}

func (n *nativeNotifications) showLiveChat(cx *core.Scope, target string, route nativeRoute, known, entries []api.TimelineNotification) {
	if window := cx.CurrentWindow(); cx.Env().Lifecycle() == core.LifecycleActive && (window == nil || window.Visible()) {
		return
	}
	segment := "main"
	if route.sessionID > 0 {
		segment = strconv.FormatInt(route.sessionID, 10)
	}
	for _, entry := range entries {
		if !slices.ContainsFunc(known, func(previous api.TimelineNotification) bool { return previous.Id == entry.Id }) {
			n.show(cx, target, hostMessage{Kind: "notice", BotID: route.botID, SessionSeg: segment, ItemID: entry.Id, Title: "Dex", Body: entry.Text})
		}
	}
}

func (n *nativeNotifications) show(cx *core.Scope, target string, msg hostMessage) {
	id := formatNotificationID(target, msg.Kind, msg.BotID, msg.SessionSeg, msg.ItemID)
	if _, _, ok := parseNotificationID(id); !ok || msg.Title == "" {
		return
	}
	notice := core.Notification{ID: id, Title: msg.Title, Body: msg.Body}
	if n.pending != nil {
		n.pending = append(n.pending, notice)
		return
	}
	if !n.requested {
		n.requested = true
		n.pending = []core.Notification{notice}
		cx.RequestNotificationPermission(func(permission core.NotificationPermission) {
			pending := n.pending
			n.pending = nil
			if permission == core.NotificationsGranted {
				cx.SetBadge(n.badge)
				for _, notice := range pending {
					_ = cx.ShowNotification(notice, nil)
				}
			}
		})
		return
	}
	// The user can change permission in the system settings.
	generation := n.generation
	cx.NotificationPermission(func(permission core.NotificationPermission) {
		if permission == core.NotificationsGranted && generation == n.generation {
			_ = cx.ShowNotification(notice, nil)
		}
	})
}
