package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

type transcriptFrameMsg struct {
	Type       string           `json:"type"`
	Generation uint64           `json:"generation"`
	BotID      string           `json:"botId"`
	SessionID  int64            `json:"sessionId"`
	Items      []jsontext.Value `json:"items"`
	Running    bool             `json:"running"`
	Dark       bool             `json:"dark"`
	ChatWidth  string           `json:"chatWidth,omitempty"`
}

type transcriptThemeMsg struct {
	Type string `json:"type"`
	Dark bool   `json:"dark"`
}

type transcriptHostEvent struct {
	Type   string `json:"type"`
	Path   string `json:"path,omitempty"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action,omitempty"`
	Index  int    `json:"index,omitempty"`
}

type transcriptPaneProps struct {
	Frame      func() transcriptFrameMsg
	Dark       func() bool
	OnNavigate func(path string)
	OnExternal func(url string)
	OnShortcut func(action string)
}

func encodeTranscriptFrame(msg transcriptFrameMsg) (string, bool) {
	msg.Type = "frame"
	if msg.Items == nil {
		msg.Items = []jsontext.Value{}
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func encodeTranscriptTheme(dark bool) (string, bool) {
	raw, err := json.Marshal(transcriptThemeMsg{Type: "theme", Dark: dark})
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func dispatchTranscriptEvent(raw string, props transcriptPaneProps, onReady func()) {
	var evt transcriptHostEvent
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
