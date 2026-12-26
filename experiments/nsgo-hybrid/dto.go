package main

import "encoding/json/jsontext"

// Minimal DTOs keep the Wasm client free of server-only transitive imports
// (internal/api and internal/engine pull in sqlite, tailscale, and gvisor).

type BotActivity struct {
	AutomationFailed   bool `json:"automationFailed"`
	ActiveSessions     int  `json:"activeSessions"`
	RunningChannels    int  `json:"runningChannels"`
	EnabledAutomations int  `json:"enabledAutomations"`
}

type BotDTO struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Provider string       `json:"provider"`
	ModelID  string       `json:"modelId"`
	Activity *BotActivity `json:"activity,omitempty"`
}

type BotsResponse struct {
	Bots []BotDTO `json:"bots"`
}

type SessionDTO struct {
	ID       int64  `json:"id"`
	Channel  string `json:"channel"`
	Main     bool   `json:"main"`
	Title    string `json:"title"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	BotID    string `json:"botId,omitempty"`
}

type SessionsResponse struct {
	Sessions []SessionDTO `json:"sessions"`
}

type MessageInputDTO struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type TaskDTO struct {
	ID                   string `json:"id"`
	Key                  string `json:"key"`
	Number               int    `json:"number"`
	Title                string `json:"title"`
	Status               string `json:"status"`
	AssigneeBotID        string `json:"assigneeBotId"`
	Blocked              bool   `json:"blocked"`
	BlockerCount         int    `json:"blockerCount"`
	ResponsibleSessionID int64  `json:"responsibleSessionId,omitempty"`
	AttentionReason      string `json:"attentionReason,omitempty"`
	UpdatedAt            int64  `json:"updatedAt"`
}

type TasksResponse struct {
	Tasks []TaskDTO `json:"tasks"`
}

type BoardAttentionDTO struct {
	Sessions      []jsontext.Value `json:"sessions"`
	Automations   []jsontext.Value `json:"automations"`
	Results       []jsontext.Value `json:"results"`
	TaskAttention []jsontext.Value `json:"taskAttention,omitempty"`
}

func (a *BoardAttentionDTO) Count() int {
	if a == nil {
		return 0
	}
	return len(a.Sessions) + len(a.Automations) + len(a.Results) + len(a.TaskAttention)
}

// TranscriptItem preserves the exact JSON object from Dex's session SSE stream
// so React's <Transcript /> receives every field untouched.
type TranscriptItem struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Queued bool           `json:"queued,omitempty"`
	Text   string         `json:"text,omitempty"`
	Raw    jsontext.Value `json:"-"`
}

type TranscriptEvent struct {
	Type      string           `json:"type"`
	Items     []jsontext.Value `json:"items,omitempty"`
	Item      jsontext.Value   `json:"item,omitempty"`
	ID        string           `json:"id,omitempty"`
	Text      string           `json:"text,omitempty"`
	Running   bool             `json:"running,omitempty"`
	RunTarget string           `json:"runTarget,omitempty"`
}
