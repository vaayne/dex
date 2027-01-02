package main

import (
	"encoding/json/v2"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/apps/native/locales"
)

const (
	savedWorkspacesKey  = "dex.workspaces"
	lastSharedOriginKey = "dex.last-shared-origin"
	maxSavedWorkspaces  = 20
)

func loadSavedWorkspaces(store core.Storage, mac bool, current string) []string {
	var rawList []string
	if raw, ok := store.GetItem(savedWorkspacesKey); ok && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &rawList)
	}
	out := make([]string, 0, len(rawList)+1)
	add := func(candidate string) {
		if candidate == "" || candidate == localWorkspaceTarget {
			return
		}
		origin, ok := webview.CanonicalOrigin(candidate, mac)
		if !ok || origin != candidate || slices.Contains(out, origin) {
			return
		}
		if len(out) < maxSavedWorkspaces {
			out = append(out, origin)
		}
	}
	if current != "" && current != localWorkspaceTarget {
		add(current)
	}
	for _, item := range rawList {
		add(item)
	}
	return out
}

func saveWorkspaces(store core.Storage, origins []string) error {
	if len(origins) == 0 {
		store.RemoveItem(savedWorkspacesKey)
		return nil
	}
	data, err := json.Marshal(origins)
	if err != nil {
		return err
	}
	return store.SetItem(savedWorkspacesKey, string(data))
}

func rememberWorkspace(origins []string, origin string) []string {
	if origin == "" || origin == localWorkspaceTarget {
		return origins
	}
	out := make([]string, 0, min(len(origins)+1, maxSavedWorkspaces))
	out = append(out, origin)
	for _, existing := range origins {
		if existing == origin || existing == "" || existing == localWorkspaceTarget {
			continue
		}
		if len(out) >= maxSavedWorkspaces {
			break
		}
		out = append(out, existing)
	}
	return out
}

func removeWorkspaceOrigin(origins []string, origin string) []string {
	if origin == "" || len(origins) == 0 {
		return origins
	}
	out := make([]string, 0, len(origins))
	for _, existing := range origins {
		if existing != origin {
			out = append(out, existing)
		}
	}
	return out
}

func workspaceShortLabel(origin string) string {
	u, err := url.Parse(origin)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return origin
}

// nativeShellState is the sanitized state snapshot sent to DexShellWebView.
// Stored credentials MUST NEVER appear in this struct.
type nativeShellState struct {
	Surface         string   `json:"surface"`
	Phase           string   `json:"phase"`
	Mac             bool     `json:"mac"`
	CurrentTarget   string   `json:"currentTarget"`
	AttemptTarget   string   `json:"attemptTarget"`
	SavedWorkspaces []string `json:"savedWorkspaces"`
	NeedTokenTarget string   `json:"needTokenTarget"`
	StatusText      string   `json:"statusText"`
	IsError         bool     `json:"isError"`
	CanRetry        bool     `json:"canRetry"`
	CanReturn       bool     `json:"canReturn"`
	Busy            bool     `json:"busy"`
	AddingServer    bool     `json:"addingServer"`
	DefaultAddress  string   `json:"defaultAddress"`
	NoticeTitle     string   `json:"noticeTitle,omitempty"`
	NoticeDetail    string   `json:"noticeDetail,omitempty"`
	Appearance      string   `json:"appearance,omitempty"`
}

type nativeShellMessage struct {
	Op      string `json:"op"`
	Address string `json:"address"`
	Token   string `json:"token"`
	Target  string `json:"target"`
	Show    bool   `json:"show"`
}

func phaseName(p connectionPhase) string {
	switch p {
	case checkingServer:
		return "checking"
	case clearingSignIn:
		return "clearing"
	case offline:
		return "offline"
	case online:
		return "online"
	default:
		return "edit"
	}
}

func savedListWithLocal(saved []string) []string {
	out := make([]string, 0, len(saved)+1)
	out = append(out, localWorkspaceTarget)
	for _, target := range saved {
		if target != "" && target != localWorkspaceTarget && !slices.Contains(out, target) {
			out = append(out, target)
		}
	}
	return out
}

func appearanceName(value core.Appearance) string {
	for _, opt := range appearances {
		if opt.value == value {
			return opt.key
		}
	}
	return "system"
}

type workspaceSwitcherProps struct {
	open            *core.Signal[bool]
	addingServer    *core.Signal[bool]
	storeOwner      *core.Signal[string]
	savedWorkspaces *core.Signal[[]string]
	attempt         *core.Signal[string]
	draft           *core.Signal[string]
	needToken       *core.Signal[string]
	appearance      *core.Signal[core.Appearance]
	mac             bool
	status          func() string
	isError         func() bool
	canRetry        func() bool
	busy            func() bool
	onSelectLocal   func()
	onSelectRemote  func(origin string)
	onSubmitRemote  func(address, token string)
	onRetry         func()
	onForget        func(origin string)
	onClearMessage  func()
	onClearToken    func()
}

func workspaceSwitcherDialog(cx *core.Scope, p workspaceSwitcherProps) core.Node {
	buildState := func() string {
		state := nativeShellState{
			Surface:         "switcher",
			Phase:           "online",
			Mac:             p.mac,
			CurrentTarget:   p.storeOwner.Get(),
			AttemptTarget:   p.attempt.Get(),
			SavedWorkspaces: savedListWithLocal(p.savedWorkspaces.Get()),
			NeedTokenTarget: p.needToken.Get(),
			StatusText:      p.status(),
			IsError:         p.isError(),
			CanRetry:        p.canRetry(),
			CanReturn:       false,
			Busy:            p.busy(),
			AddingServer:    p.addingServer.Get(),
			DefaultAddress:  p.draft.Get(),
			Appearance:      appearanceName(p.appearance.Get()),
		}
		return webview.MarshalShellState(state)
	}
	handle := func(raw string) {
		var msg nativeShellMessage
		if json.Unmarshal([]byte(raw), &msg) != nil {
			return
		}
		switch msg.Op {
		case "closeSwitcher":
			if !p.busy() {
				p.open.Set(false)
			}
		case "showAddServer":
			if !p.busy() {
				p.onClearMessage()
				p.onClearToken()
				p.addingServer.Set(msg.Show)
			}
		case "selectWorkspace":
			if p.busy() {
				return
			}
			if msg.Target == localWorkspaceTarget {
				p.onSelectLocal()
			} else if origin, ok := webview.CanonicalOrigin(msg.Target, p.mac); ok && origin == msg.Target {
				p.onSelectRemote(origin)
			}
		case "forgetWorkspace":
			if p.busy() {
				return
			}
			if msg.Target != "" && msg.Target != localWorkspaceTarget {
				if origin, ok := webview.CanonicalOrigin(msg.Target, p.mac); ok && origin == msg.Target {
					p.onForget(origin)
				}
			}
		case "connect":
			if !p.busy() {
				p.onSubmitRemote(msg.Address, msg.Token)
			}
		case "retry":
			if !p.busy() {
				p.onRetry()
			}
		}
	}
	return nativeDialog{
		Open: p.open.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !p.busy() {
				p.open.Set(false)
			}
		},
		Bare:   true,
		Label:  locales.SwitchWorkspace(cx),
		TestID: "workspace-switcher-dialog",
		StyleFunc: func() core.Style {
			env := cx.Env()
			window, safe := env.Window(), env.SafeArea()
			if ui.Touch(cx) {
				return core.Style{
					Height:     core.Pt(max(0, min(560, window.Height-safe.Top-16))),
					Padding:    core.Edges{Left: safe.Left, Right: safe.Right, Bottom: safe.Bottom},
					Background: cx.Palette().Background,
				}
			}
			return core.Style{Width: core.Pt(460), Height: core.Pt(480), Background: cx.Palette().Background}
		},
		Children: []core.Node{
			webview.ShellView(cx, "workspace-switcher-shell", buildState, handle),
		},
	}
}
