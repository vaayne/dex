package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type routeKind uint8

const (
	routeChat routeKind = iota
	routeBoard
	routeTaskDetail
	routeSettings
)

type appRoute struct {
	kind      routeKind
	botID     string
	sessionID int64 // 0 means Main session for botID
	taskKey   string
}

func (r appRoute) isWebSurface() bool {
	return r.kind == routeChat || r.kind == routeTaskDetail
}

func parseRoute(raw string) appRoute {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/" {
		return appRoute{kind: routeChat}
	}
	path := trimmed
	if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
		path = u.Path
	}
	if path == "/board" || strings.HasPrefix(path, "/board/") {
		return appRoute{kind: routeBoard}
	}
	if path == "/settings" || strings.HasPrefix(path, "/settings/") {
		return appRoute{kind: routeSettings}
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "tasks" && parts[1] != "" {
		key, err := url.PathUnescape(parts[1])
		if err != nil || key == "" {
			key = parts[1]
		}
		return appRoute{kind: routeTaskDetail, taskKey: key}
	}
	if len(parts) >= 2 && parts[0] == "b" && parts[1] != "" {
		botID, err := url.PathUnescape(parts[1])
		if err != nil || botID == "" {
			botID = parts[1]
		}
		if len(parts) >= 3 && parts[2] == "bot" {
			return appRoute{kind: routeSettings, botID: botID}
		}
		if len(parts) >= 4 && parts[2] == "s" {
			if sid, err := strconv.ParseInt(parts[3], 10, 64); err == nil && sid > 0 {
				return appRoute{kind: routeChat, botID: botID, sessionID: sid}
			}
		}
		return appRoute{kind: routeChat, botID: botID}
	}
	return appRoute{kind: routeChat}
}

func formatRoute(r appRoute) string {
	switch r.kind {
	case routeBoard:
		return "/board"
	case routeSettings:
		return "/settings"
	case routeTaskDetail:
		if r.taskKey == "" {
			return "/board"
		}
		return "/tasks/" + url.PathEscape(r.taskKey)
	case routeChat:
		if r.botID == "" {
			return "/"
		}
		base := "/b/" + url.PathEscape(r.botID)
		if r.sessionID > 0 {
			return fmt.Sprintf("%s/s/%d", base, r.sessionID)
		}
		return base
	default:
		return "/"
	}
}
