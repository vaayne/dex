package main

import "encoding/json/v2"

type surfaceNavigateMsg struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

type surfaceThemeMsg struct {
	Type      string `json:"type"`
	Dark      bool   `json:"dark"`
	ChatWidth string `json:"chatWidth,omitempty"`
}

type surfaceHostEvent struct {
	Type   string `json:"type"`
	Path   string `json:"path,omitempty"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action,omitempty"`
}

type webSurfaceProps struct {
	Path       func() string
	Dark       func() bool
	ChatWidth  func() string
	OnNavigate func(path string)
	OnExternal func(url string)
	OnShortcut func(action string)
}

func encodeSurfaceNavigate(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	raw, err := json.Marshal(surfaceNavigateMsg{Type: "navigate", Path: path})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func encodeSurfaceTheme(dark bool, chatWidth string) (string, bool) {
	if chatWidth != "wide" {
		chatWidth = "centered"
	}
	raw, err := json.Marshal(surfaceThemeMsg{Type: "theme", Dark: dark, ChatWidth: chatWidth})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func dispatchSurfaceEvent(raw string, props webSurfaceProps, onReady func()) {
	var evt surfaceHostEvent
	if err := json.Unmarshal([]byte(raw), &evt); err != nil {
		return
	}
	switch evt.Type {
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
	}
}
