package main

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type routeKind uint8

const (
	routeBots routeKind = iota
	routeChat
	routeSessions
	routeBoard
	routeTask
	routeSettingsIndex
	routeWeb
)

type nativeRoute struct {
	kind      routeKind
	botID     string
	sessionID int64
	taskKey   string
	webPath   string
}

const (
	artifactsPath   = "/artifacts"
	automationsPath = "/automations"
)

var settingsPages = []string{"general", "providers", "runners", "secrets", "plugins", "about"}
var botWebPages = []string{"bot", "integrations", "channels", "automations", "secrets"}

func parseNativeRoute(raw string) (nativeRoute, bool) {
	u, err := url.ParseRequestURI(raw)
	if err != nil || !strings.HasPrefix(raw, "/") || u.IsAbs() || u.Host != "" || strings.Contains(raw, "#") || u.EscapedPath() != u.Path {
		return nativeRoute{}, false
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), "/")
	artifacts := func() (nativeRoute, bool) {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return nativeRoute{}, false
		}
		return workspaceWebRoute(artifactsURL(q)), true
	}
	web := func() (nativeRoute, bool) { return nativeRoute{kind: routeWeb, webPath: raw}, true }
	switch parts[0] {
	case "bots":
		if len(parts) == 1 {
			return nativeRoute{kind: routeBots}, true
		}
	case "sessions":
		bot := u.Query().Get("bot")
		if len(parts) == 1 && (bot == "" || notificationSegment(bot)) {
			return nativeRoute{kind: routeSessions, botID: bot}, true
		}
	case "automations":
		bot := u.Query().Get("bot")
		if len(parts) == 1 && (bot == "" || notificationSegment(bot)) {
			return web()
		}
	case "artifacts":
		if len(parts) == 1 {
			return artifacts()
		}
	case "integrations":
		if len(parts) == 1 {
			return web()
		}
	case "settings":
		if len(parts) == 1 {
			return nativeRoute{kind: routeSettingsIndex}, true
		}
		if len(parts) == 2 && slices.Contains(settingsPages, parts[1]) {
			return web()
		}
	case "board":
		if len(parts) == 1 {
			bot := u.Query().Get("bot")
			if bot == "" || notificationSegment(bot) {
				return nativeRoute{kind: routeBoard, botID: bot}, true
			}
		}
		if len(parts) == 2 && notificationSegment(parts[1]) {
			return nativeRoute{kind: routeTask, taskKey: parts[1]}, true
		}
	case "b":
		if len(parts) < 2 || !notificationSegment(parts[1]) {
			break
		}
		r := nativeRoute{kind: routeChat, botID: parts[1]}
		switch len(parts) {
		case 2:
			return r, true
		case 3:
			if parts[2] == "artifacts" {
				return artifacts()
			}
			if parts[2] == "automations" {
				return workspaceWebRoute(automationsPath + "?bot=" + url.QueryEscape(parts[1])), true
			}
			if parts[2] == "sessions" {
				r.kind = routeSessions
				return r, true
			}
			if slices.Contains(botWebPages, parts[2]) {
				return web()
			}
		case 4:
			if parts[2] == "s" {
				id, err := strconv.ParseInt(parts[3], 10, 64)
				if err == nil && id > 0 && strconv.FormatInt(id, 10) == parts[3] {
					r.sessionID = id
					return r, true
				}
			}
			if (parts[2] == "channels" || parts[2] == "automations") && notificationSegment(parts[3]) {
				return web()
			}
		}
	}
	return nativeRoute{}, false
}

func (r nativeRoute) isWeb() bool {
	switch r.kind {
	case routeChat, routeBoard, routeTask, routeWeb:
		return true
	case routeBots, routeSessions, routeSettingsIndex:
		return false
	}
	return false
}

func (r nativeRoute) path() string {
	switch r.kind {
	case routeBots:
		return "/bots"
	case routeChat:
		if r.botID == "" {
			return ""
		}
		base := "/b/" + r.botID
		if r.sessionID > 0 {
			return base + "/s/" + strconv.FormatInt(r.sessionID, 10)
		}
		return base
	case routeSessions:
		if r.botID != "" {
			return "/sessions?bot=" + url.QueryEscape(r.botID)
		}
		return "/sessions"
	case routeBoard:
		if r.botID != "" {
			return "/board?bot=" + url.QueryEscape(r.botID)
		}
		return "/board"
	case routeTask:
		return "/board/" + r.taskKey
	case routeSettingsIndex:
		return "/settings"
	case routeWeb:
		return r.webPath
	}
	return ""
}

func workspaceWebRoute(path string) nativeRoute { return nativeRoute{kind: routeWeb, webPath: path} }

func (r nativeRoute) isArtifacts() bool {
	path, _, _ := strings.Cut(r.webPath, "?")
	return r.kind == routeWeb && path == artifactsPath
}

func (r nativeRoute) isAutomations() bool {
	path, _, _ := strings.Cut(r.webPath, "?")
	return r.kind == routeWeb && path == automationsPath
}

func artifactsURL(q url.Values) string {
	if encoded := q.Encode(); encoded != "" {
		return artifactsPath + "?" + encoded
	}
	return artifactsPath
}

// updateListParent preserves the originating Chat while the Owner changes filters or versions.
// An explicit global destination is a fresh entry, even when the selected route is unchanged.
func updateListParent(parent, previous, next nativeRoute, globalEntry bool) nativeRoute {
	switch {
	case globalEntry || (!next.isArtifacts() && !next.isAutomations()):
		return nativeRoute{kind: routeBots}
	case previous.kind == routeChat:
		return previous
	case previous.isArtifacts() && next.isArtifacts(), previous.isAutomations() && next.isAutomations():
		return parent
	}
	// A Bot shortcut or restored link has no originating Chat.
	_, query, _ := strings.Cut(next.webPath, "?")
	q, _ := url.ParseQuery(query)
	if bot := q.Get("bot"); notificationSegment(bot) {
		return nativeRoute{kind: routeChat, botID: bot}
	}
	return nativeRoute{kind: routeBots}
}
