package main

import (
	"encoding/json"
	"errors"
)

type HostCapabilities struct {
	Platform   string `json:"platform"`
	CanOpenURL bool   `json:"canOpenURL"`
	CanShare   bool   `json:"canShare"`
	CanHaptic  bool   `json:"canHaptic"`
}

type NavigationContract struct {
	Route     string `json:"route"`
	Overlay   string `json:"overlay,omitempty"`
	CanGoBack bool   `json:"canGoBack"`
}

type ActionID string

const (
	ActionOpenBoard    ActionID = "navigation.open_board"
	ActionOpenTask     ActionID = "navigation.open_task"
	ActionCloseOverlay ActionID = "navigation.close_overlay"
	ActionOpenURL      ActionID = "host.open_url"
	ActionBack         ActionID = "navigation.back"
)

type ShellAdapter interface {
	Capabilities() HostCapabilities
	Execute(ActionID, NavigationContract) (NavigationContract, error)
}

type POCShellAdapter struct{ capabilities HostCapabilities }

func NewPOCShellAdapter(capabilities HostCapabilities) *POCShellAdapter {
	return &POCShellAdapter{capabilities: capabilities}
}
func (a *POCShellAdapter) Capabilities() HostCapabilities { return a.capabilities }

func (a *POCShellAdapter) Execute(action ActionID, state NavigationContract) (NavigationContract, error) {
	switch action {
	case ActionOpenBoard:
		state.Route, state.Overlay, state.CanGoBack = "/board", "", true
	case ActionOpenTask:
		state.Route, state.Overlay, state.CanGoBack = "/board/task-1", "", true
	case ActionCloseOverlay:
		if state.Overlay == "" {
			return NavigationContract{}, errors.New("overlay is not open")
		}
		state.Overlay, state.CanGoBack = "", true
	case ActionOpenURL:
		if !a.capabilities.CanOpenURL {
			return NavigationContract{}, errors.New("host capability canOpenURL is unavailable")
		}
	case ActionBack:
		if state.Overlay != "" {
			state.Overlay, state.CanGoBack = "", true
		} else {
			state.Route, state.CanGoBack = "/bots", false
		}
	default:
		return NavigationContract{}, errors.New("unknown action id")
	}
	return state, nil
}

func roundTripContract(v any, out any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
