package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/uiconfig"
)

type routeKind uint8

const (
	routeChat routeKind = iota
	routeBots
	routeTaskDetail
	routeSettingsIndex
	routeSettingsGeneral
	routeSettingsProviders
	routeSettingsRunners
	routeSettingsPrompts
	routeSettingsAbout
	routeWebPassthrough
)

type appRoute struct {
	kind       routeKind
	botID      string
	sessionID  int64 // 0 means Main session for botID
	taskKey    string
	rawPath    string // preserved for routeWebPassthrough (including query/fragment)
	isEventSes bool
}

func (r appRoute) isWebSurface() bool {
	return r.kind == routeChat || r.kind == routeTaskDetail || r.kind == routeWebPassthrough
}

func (r appRoute) isBoardSurface() bool {
	if r.kind != routeWebPassthrough {
		return false
	}
	base, _, _ := strings.Cut(r.rawPath, "?")
	base, _, _ = strings.Cut(base, "#")
	return base == "/board"
}

func (r appRoute) isIntegrationsSurface() bool {
	if r.kind != routeWebPassthrough {
		return false
	}
	base, _, _ := strings.Cut(r.rawPath, "?")
	base, _, _ = strings.Cut(base, "#")
	return base == "/integrations"
}

func (r appRoute) isSettingsRoute() bool {
	switch r.kind {
	case routeSettingsIndex, routeSettingsGeneral, routeSettingsProviders, routeSettingsRunners, routeSettingsPrompts, routeSettingsAbout:
		return true
	case routeWebPassthrough:
		return strings.HasPrefix(r.rawPath, "/settings/")
	case routeChat, routeBots, routeTaskDetail:
		return false
	}
	return false
}

// isMobileTabRoot reports whether the route is one of the 4 mobile bottom-bar
// roots: Bots (/bots), Board (/board), Integrations (/integrations), or
// Settings (/settings). All other routes hide the bottom tab bar and show a
// back control in the header.
func isMobileTabRoot(r appRoute) bool {
	return r.kind == routeBots || r.isBoardSurface() || r.isIntegrationsSurface() || r.kind == routeSettingsIndex
}

func parseRoute(raw string) appRoute {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/" {
		return appRoute{kind: routeChat}
	}
	candidate := trimmed
	if u, err := url.Parse(trimmed); err == nil && (u.Scheme != "" || u.Host != "") {
		candidate = u.Path
		if u.RawQuery != "" {
			candidate += "?" + u.RawQuery
		}
		if u.Fragment != "" {
			candidate += "#" + u.Fragment
		}
	}
	if candidate == "" || candidate == "/" {
		return appRoute{kind: routeChat}
	}

	match, ok := uiconfig.Manifest().Resolve(candidate)
	if !ok {
		return appRoute{kind: routeWebPassthrough, rawPath: candidate}
	}

	switch match.Spec.ID {
	case "bots":
		return appRoute{kind: routeBots}
	case "settings-index":
		return appRoute{kind: routeSettingsIndex}
	case "settings-general":
		return appRoute{kind: routeSettingsGeneral}
	case "settings-providers":
		return appRoute{kind: routeSettingsProviders}
	case "settings-runners":
		if _, rawQ, ok := strings.Cut(match.Path, "?"); ok {
			if q, err := url.ParseQuery(rawQ); err == nil && strings.TrimSpace(q.Get("desktop")) != "" {
				return appRoute{kind: routeWebPassthrough, rawPath: match.Path}
			}
		}
		return appRoute{kind: routeSettingsRunners}
	case "settings-prompts":
		return appRoute{kind: routeSettingsPrompts}
	case "settings-about":
		return appRoute{kind: routeSettingsAbout}
	case "bot-main":
		return appRoute{kind: routeChat, botID: unescapeSegment(match.Params["botId"])}
	case "bot-session", "bot-event-session":
		sid, _ := strconv.ParseInt(match.Params["sessionId"], 10, 64)
		return appRoute{
			kind:       routeChat,
			botID:      unescapeSegment(match.Params["botId"]),
			sessionID:  sid,
			isEventSes: match.Spec.ID == "bot-event-session",
		}
	case "task-detail":
		return appRoute{kind: routeTaskDetail, taskKey: unescapeSegment(match.Params["taskKey"])}
	default:
		return appRoute{
			kind:    routeWebPassthrough,
			botID:   unescapeSegment(match.Params["botId"]),
			rawPath: match.Path,
		}
	}
}

func unescapeSegment(seg string) string {
	if seg == "" {
		return ""
	}
	decoded, err := url.PathUnescape(seg)
	if err != nil || decoded == "" {
		return seg
	}
	return decoded
}

func formatRoute(r appRoute) string {
	switch r.kind {
	case routeBots:
		return "/bots"
	case routeSettingsIndex:
		return "/settings"
	case routeSettingsGeneral:
		return "/settings/general"
	case routeSettingsProviders:
		return "/settings/providers"
	case routeSettingsRunners:
		return "/settings/runners"
	case routeSettingsPrompts:
		return "/settings/prompts"
	case routeSettingsAbout:
		return "/settings/about"
	case routeTaskDetail:
		if r.taskKey == "" {
			return "/board"
		}
		return "/board/" + url.PathEscape(r.taskKey)
	case routeWebPassthrough:
		if r.rawPath == "" {
			return uiconfig.Manifest().DefaultPath
		}
		return r.rawPath
	case routeChat:
		if r.botID == "" {
			return "/"
		}
		base := "/b/" + url.PathEscape(r.botID)
		if r.sessionID > 0 {
			if r.isEventSes {
				return fmt.Sprintf("%s/event/%d", base, r.sessionID)
			}
			return fmt.Sprintf("%s/s/%d", base, r.sessionID)
		}
		return base
	default:
		return "/"
	}
}
