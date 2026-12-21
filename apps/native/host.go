package main

import (
	"cmp"
	"errors"
	"net/url"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/internal/webview"
)

// workspaceHost holds OS events until the active workspace has an authenticated Shell.
// The root scope owns it. File reads post their results back to that scope.
type workspaceHost struct {
	target      string
	generation  uint64
	send        func(string, any)
	ready       bool
	onContext   func(ready bool)
	route       string
	shares      []sharedDraft
	onShare     func()
	status      *nativeStatus
	nativeStore *workspaceStore
	pane        *webview.HostController
	navigate    func(string) bool
	oauthID     uint64
	oauthCancel func()
}

func (h *workspaceHost) switchTarget(target string) {
	if h.target == target {
		return
	}
	h.reset()
	h.status.reset()
	*h = workspaceHost{
		target: target, generation: h.generation + 1,
	}
}

func (h *workspaceHost) openRoute(route string) {
	if h.navigate != nil && h.navigate(route) {
		return
	}
	if validStatusRoute(route) {
		h.route = route
		h.deliver()
	}
}

func (h *workspaceHost) setReady(ready bool) {
	h.ready = ready
	if h.onContext != nil {
		h.onContext(ready)
	}
	h.deliver()
}

func (h *workspaceHost) reset() {
	h.cancelOAuth()
	h.setReady(false)
}

func (h *workspaceHost) queueShare(generation uint64, draft sharedDraft) {
	if generation != h.generation || (draft.Text == "" && len(draft.Files) == 0) {
		return
	}
	h.shares = append(h.shares, draft)
	if h.onShare != nil {
		h.onShare()
		return
	}
	h.deliver()
}

func (h *workspaceHost) deliver() {
	if h.onShare != nil || h.pane != nil || !h.ready || h.send == nil {
		return
	}
	if h.route != "" {
		h.send("dex-native-navigate", h.route)
		h.route = ""
	}
	for _, draft := range h.shares {
		h.send("dex-native-share", draft)
	}
	h.shares = nil
}

type hostMessage struct {
	Model         *navigationModel `json:"model,omitempty"`
	Quota         *quotaSummary    `json:"quota,omitempty"`
	Open          bool             `json:"open"`
	Op            string           `json:"op"`
	Embedded      bool             `json:"embedded"`
	Value         string           `json:"value"`
	Kind          string           `json:"kind"`
	BotID         string           `json:"botId"`
	SessionSeg    string           `json:"sessionSeg"`
	ItemID        string           `json:"itemId"`
	Title         string           `json:"title"`
	Main          *bool            `json:"main"`
	Channel       string           `json:"channel"`
	AutomationID  string           `json:"automationId"`
	ParentID      int64            `json:"parentId"`
	ParentBotID   string           `json:"parentBotId"`
	ParentBotName string           `json:"parentBotName"`
	ParentTitle   string           `json:"parentTitle"`
	ParentMain    *bool            `json:"parentMain"`
	TaskKey       string           `json:"taskKey"`
	TaskTitle     string           `json:"taskTitle"`
	Body          string           `json:"body"`
	Count         int              `json:"count"`
	Name          string           `json:"name"`
	ArtifactID    string           `json:"artifactId"`
	Version       int              `json:"version"`
	Route         string           `json:"route"`
	URL           string           `json:"url"`
	Nonce         string           `json:"nonce"`
	// embeddedDesktop reports the pane's Runner desktop entry for the header.
	DesktopAvailable  *bool  `json:"available,omitempty"`
	DesktopRunnerName string `json:"runnerName,omitempty"`
}

func (h *workspaceHost) setBadge(cx *core.Scope, notices *nativeNotifications, count int) {
	count = max(count, 0)
	notices.badge = count
	cx.SetBadge(count)
}

const (
	oauthScheme       = "dex-workspace"
	oauthCallbackPath = "/mcp/oauth/callback"
)

type nativeOAuthResult struct {
	Nonce  string `json:"nonce"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func (h *workspaceHost) cancelOAuth() {
	h.oauthID++
	cancel := h.oauthCancel
	h.oauthCancel = nil
	if cancel != nil {
		cancel()
	}
}

func (h *workspaceHost) startOAuth(cx *core.Scope, local *localWorkspace, msg hostMessage) {
	if msg.Nonce == "" || h.send == nil {
		return
	}
	origin := h.target
	if origin == localWorkspaceTarget && local != nil {
		origin = local.oauthOrigin()
	}
	if !h.ready || !validOAuthStart(msg.URL, origin) {
		h.send("dex-native-oauth-result", nativeOAuthResult{Nonce: msg.Nonce, Status: "error", Error: "Invalid MCP authorization request."})
		return
	}

	// Take ownership before cancellation calls the previous session's completion function.
	previous := h.oauthCancel
	h.oauthID++
	id, generation := h.oauthID, h.generation
	h.oauthCancel = nil
	if previous != nil {
		previous()
	}
	completed := false
	cancel := cx.AuthSession(func(string) string { return msg.URL }, core.AuthSessionOptions{
		Scheme: oauthScheme, Path: oauthCallbackPath, Timeout: 10 * time.Minute,
	}, func(callback string, err error) {
		completed = true
		if h.oauthID == id {
			h.oauthCancel = nil
		}
		if h.generation == generation && h.send != nil {
			h.send("dex-native-oauth-result", readOAuthResult(msg.Nonce, callback, err))
		}
	})
	if !completed && h.oauthID == id {
		h.oauthCancel = cancel
	}
}

func validOAuthStart(raw, origin string) bool {
	// CanonicalOrigin compares hosts and default ports as the WebView does.
	want, ok := webview.CanonicalOrigin(origin, true)
	if !ok {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.EscapedPath() != "/mcp/oauth/start" {
		return false
	}
	got, ok := webview.CanonicalOrigin(u.Scheme+"://"+u.Host, true)
	q, err := url.ParseQuery(u.RawQuery)
	return ok && want == got && err == nil && len(q["ticket"]) == 1 && q.Get("ticket") != ""
}

func readOAuthResult(nonce, callback string, err error) nativeOAuthResult {
	result := nativeOAuthResult{Nonce: nonce, Status: "error"}
	if err != nil {
		switch {
		case errors.Is(err, core.AuthCancelled):
			result.Status = "cancelled"
		case errors.Is(err, core.AuthTimeout):
			result.Error = "Authorization timed out."
		default:
			result.Error = "Could not open browser authorization."
		}
		return result
	}

	// Apple can return any URL with the scheme. Check the entire callback here.
	u, parseErr := url.Parse(callback)
	if parseErr == nil && u.Scheme == oauthScheme && u.Host == "" && u.User == nil && u.Opaque == "" && u.Fragment == "" && u.EscapedPath() == oauthCallbackPath {
		q, err := url.ParseQuery(u.RawQuery)
		if err == nil && len(q["nonce"]) == 1 && q.Get("nonce") == nonce && len(q["status"]) == 1 {
			switch q.Get("status") {
			case "ok", "cancelled":
				result.Status = q.Get("status")
				return result
			case "error":
				result.Error = cmp.Or(q.Get("error"), "MCP authorization failed; return to Integrations and try again")
				return result
			}
		}
	}
	result.Error = "MCP authorization did not complete; return to Integrations and try again"
	return result
}
