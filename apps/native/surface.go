package main

import (
	"encoding/json/v2"
)

// surfaceEnvelope matches the DexShell/2 inbound bridge format handled by
// apps/web/src/lib/surface-bridge.ts ({ name, detail }).
type surfaceEnvelope struct {
	Name   string `json:"name"`
	Detail any    `json:"detail"`
}

// surfaceOutboundMessage matches SurfaceOutboundMessage in surface-bridge.ts.
type surfaceOutboundMessage struct {
	Op        string `json:"op"`
	Embedded  bool   `json:"embedded,omitempty"`
	Path      string `json:"path,omitempty"`
	URL       string `json:"url,omitempty"`
	Action    string `json:"action,omitempty"`
	Value     string `json:"value,omitempty"`
	CanGoBack bool   `json:"canGoBack,omitempty"`
}

type webSurfaceProps struct {
	Path           func() string
	Appearance     func() string
	ChatWidth      func() string
	OnNavigate     func(path string)
	OnExternal     func(url string)
	OnShortcut     func(action string)
	OnAppearance   func(value string)
	OnChatWidth    func(value string)
	OnAuthRequired func()
}

func encodeSurfaceNavigate(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	raw, err := json.Marshal(surfaceEnvelope{Name: "dex-native-navigate", Detail: path})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func encodeSurfaceAppearance(appearance string) (string, bool) {
	switch appearance {
	case "light", "dark", "system":
	default:
		appearance = "system"
	}
	raw, err := json.Marshal(surfaceEnvelope{Name: "dex-native-appearance", Detail: appearance})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func encodeSurfaceChatWidth(chatWidth string) (string, bool) {
	if chatWidth != "wide" {
		chatWidth = "centered"
	}
	raw, err := json.Marshal(surfaceEnvelope{Name: "dex-native-chat-width", Detail: chatWidth})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func dispatchSurfaceEvent(raw string, props webSurfaceProps, onReady func()) {
	var evt surfaceOutboundMessage
	if err := json.Unmarshal([]byte(raw), &evt); err != nil {
		return
	}
	switch evt.Op {
	case "ready":
		if onReady != nil {
			onReady()
		}
	case "navigate":
		if props.OnNavigate != nil && evt.Path != "" {
			props.OnNavigate(evt.Path)
		}
	case "openExternal":
		if props.OnExternal != nil && evt.URL != "" {
			props.OnExternal(evt.URL)
		}
	case "shortcut":
		if props.OnShortcut != nil && evt.Action != "" {
			props.OnShortcut(evt.Action)
		}
	case "appearance":
		if props.OnAppearance != nil && evt.Value != "" {
			props.OnAppearance(evt.Value)
		}
	case "chatWidth":
		if props.OnChatWidth != nil && evt.Value != "" {
			props.OnChatWidth(evt.Value)
		}
	case "authRequired":
		if props.OnAuthRequired != nil {
			props.OnAuthRequired()
		}
	}
}
