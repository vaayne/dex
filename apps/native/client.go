package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/apitypes"
	"github.com/vaayne/dex/internal/bloub"
)

const (
	workspaceProbeTimeout    = 4 * time.Second
	workspaceRequestTimeout  = 10 * time.Second
	workspaceTransferTimeout = 2 * time.Minute
)

var errDexAuthRequired = errors.New("remote Dex authentication is required")

type workspaceClient struct {
	origin           string
	token            string
	local            http.Handler
	transport        http.RoundTripper
	surfaceSupported bool
}

func (a *workspaceClient) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("API path must start with a slash")
	}
	origin := a.origin
	if a.local != nil {
		origin = localRequestOrigin()
	}
	//nolint:gosec // G704: CanonicalOrigin validates the workspace origin. API paths are origin-relative and redirects are disabled.
	req, err := http.NewRequestWithContext(ctx, method, origin+path, body)
	if err != nil {
		return nil, err
	}
	if a.local != nil {
		req.RequestURI = req.URL.RequestURI()
	}
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	return req, nil
}

func (a *workspaceClient) send(req *http.Request, stream bool) (*http.Response, error) {
	if a.local != nil {
		return sendLocalWorkspace(req, a.local, stream)
	}
	client := http.Client{Transport: a.transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return client.Do(req) //nolint:gosec // G704: CanonicalOrigin validates the workspace origin and redirects are disabled.
}

type workspaceConflictError struct {
	Status int
	Body   []byte
}

func (e *workspaceConflictError) Error() string {
	return fmt.Sprintf("request returned HTTP %d", e.Status)
}

func workspaceStatusError(resp *http.Response) error {
	switch status := resp.StatusCode; {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized:
		return errDexAuthRequired
	case status == http.StatusConflict:
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		conflict := &workspaceConflictError{Status: status, Body: body}
		if err != nil {
			return errors.Join(conflict, err)
		}
		return conflict
	default:
		return fmt.Errorf("request returned HTTP %d", status)
	}
}

func (a *workspaceClient) doJSON(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, workspaceRequestTimeout)
	defer cancel()
	return a.readJSON(ctx, method, path, "application/json", body, output)
}

func (a *workspaceClient) readJSON(ctx context.Context, method, path, contentType string, body io.Reader, output any) error {
	req, err := a.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", contentType)
	resp, err := a.send(req, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := workspaceStatusError(resp); err != nil {
		return err
	}
	if output == nil {
		_, err := io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.UnmarshalRead(resp.Body, output)
}

func botPath(botID string) string { return "/api/bots/" + url.PathEscape(botID) }

func sessionPath(botID string, id int64) string {
	return botPath(botID) + "/sessions/" + strconv.FormatInt(id, 10)
}

func botIDValue(b apitypes.Bot) string {
	if b.Id == nil {
		return ""
	}
	return *b.Id
}

func botAvatarValue(b apitypes.Bot) string {
	if b.Avatar == nil {
		return ""
	}
	return *b.Avatar
}

type botsListResponse struct {
	Bots []apitypes.Bot `json:"bots"`
}

type heldEventsResponse struct {
	Events []apitypes.HeldEvent `json:"events"`
	Total  int64                `json:"total"`
}

func (a *workspaceClient) ListBots(ctx context.Context) ([]apitypes.Bot, error) {
	var out botsListResponse
	err := a.doJSON(ctx, http.MethodGet, "/api/bots", nil, &out)
	return out.Bots, err
}

func (a *workspaceClient) GetSettings(ctx context.Context) (*apitypes.Settings, error) {
	out := new(apitypes.Settings)
	return out, a.doJSON(ctx, http.MethodGet, "/api/settings", nil, out)
}

func (a *workspaceClient) ListModels(ctx context.Context) ([]apitypes.Model, error) {
	var out apitypes.ModelList
	err := a.doJSON(ctx, http.MethodGet, "/api/models", nil, &out)
	return out.Models, err
}

func (a *workspaceClient) GetBot(ctx context.Context, botID string) (*apitypes.Bot, error) {
	out := new(apitypes.Bot)
	return out, a.doJSON(ctx, http.MethodGet, botPath(botID), nil, out)
}

func (a *workspaceClient) CreateBot(ctx context.Context, input apitypes.CreateBotInput) (*apitypes.Bot, error) {
	out := new(apitypes.Bot)
	return out, a.doJSON(ctx, http.MethodPost, "/api/bots", input, out)
}

// updateBotWire mirrors apitypes.BotInput with omitzero on jsontext.Value fields
// so an empty ContextWindow or Workdir is omitted (keeping the saved override)
// instead of marshaling as JSON null (which clears the saved contextWindow).
type updateBotWire struct {
	Avatar           *string                 `json:"avatar,omitempty"`
	ContextWindow    jsontext.Value          `json:"contextWindow,omitzero"`
	FallbackModelID  *string                 `json:"fallbackModelId,omitempty"`
	FallbackProvider *string                 `json:"fallbackProvider,omitempty"`
	Instructions     *string                 `json:"instructions,omitempty"`
	MainInstructions *string                 `json:"mainInstructions,omitempty"`
	ModelID          string                  `json:"modelId"`
	Name             string                  `json:"name"`
	Provider         string                  `json:"provider"`
	ThinkingLevel    *apitypes.ThinkingLevel `json:"thinkingLevel,omitempty"`
	WorkInstructions *string                 `json:"workInstructions,omitempty"`
	Workdir          jsontext.Value          `json:"workdir,omitzero"`
}

func (a *workspaceClient) UpdateBot(ctx context.Context, botID string, input apitypes.BotInput) (*apitypes.Bot, error) {
	wire := updateBotWire{
		Avatar:           input.Avatar,
		ContextWindow:    input.ContextWindow,
		FallbackModelID:  input.FallbackModelId,
		FallbackProvider: input.FallbackProvider,
		Instructions:     input.Instructions,
		MainInstructions: input.MainInstructions,
		ModelID:          input.ModelId,
		Name:             input.Name,
		Provider:         input.Provider,
		ThinkingLevel:    input.ThinkingLevel,
		WorkInstructions: input.WorkInstructions,
		Workdir:          input.Workdir,
	}
	out := new(apitypes.Bot)
	return out, a.doJSON(ctx, http.MethodPut, botPath(botID), wire, out)
}

func (a *workspaceClient) SetContextWindow(ctx context.Context, value *int64) error {
	body := struct {
		ContextWindow *int64 `json:"contextWindow"`
	}{ContextWindow: value}
	return a.doJSON(ctx, http.MethodPut, "/api/settings/context-window", body, nil)
}

func (a *workspaceClient) MarkSessionSeen(ctx context.Context, botID string, sessionID int64) error {
	return a.doJSON(ctx, http.MethodPost, sessionPath(botID, sessionID)+"/seen", nil, nil)
}

func (a *workspaceClient) GetProviderQuota(ctx context.Context, providerID string) (*apitypes.ProviderQuota, error) {
	out := new(apitypes.ProviderQuota)
	path := "/api/settings/providers/" + url.PathEscape(providerID) + "/quota"
	return out, a.doJSON(ctx, http.MethodGet, path, nil, out)
}

// GetBotAvatarImage returns nil data when the cached ETag still matches.
func (a *workspaceClient) GetBotAvatarImage(ctx context.Context, botID, etag string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, workspaceProbeTimeout)
	defer cancel()
	req, err := a.request(ctx, http.MethodGet, botPath(botID)+"/avatar-image", nil)
	if err != nil {
		return nil, "", err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	var resp *http.Response
	if a.local != nil {
		resp, err = sendLocalDirect(req, a.local)
	} else {
		resp, err = a.send(req, false)
	}
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		if etag == "" {
			return nil, "", errors.New("avatar response has no cached image")
		}
		return nil, etag, nil
	case http.StatusOK:
		data, err := io.ReadAll(io.LimitReader(resp.Body, bloub.AvatarMaxSize+1))
		if err != nil {
			return nil, "", err
		}
		if _, err := bloub.AvatarImageType(data); err != nil {
			return nil, "", err
		}
		return data, resp.Header.Get("ETag"), nil
	default:
		if err := workspaceStatusError(resp); err != nil {
			return nil, "", err
		}
		return nil, "", fmt.Errorf("avatar request returned HTTP %d", resp.StatusCode)
	}
}

func (a *workspaceClient) GetBoardAttention(ctx context.Context) (*apitypes.BoardAttention, error) {
	out := new(apitypes.BoardAttention)
	return out, a.doJSON(ctx, http.MethodGet, "/api/board/attention", nil, out)
}

func (a *workspaceClient) ListHeldEvents(ctx context.Context) (*heldEventsResponse, error) {
	out := new(heldEventsResponse)
	return out, a.doJSON(ctx, http.MethodGet, "/api/events/held", nil, out)
}

func (a *workspaceClient) GetMainSession(ctx context.Context, botID string) (apitypes.Session, error) {
	var out apitypes.Session
	err := a.doJSON(ctx, http.MethodGet, botPath(botID)+"/sessions/main", nil, &out)
	return out, err
}

func (a *workspaceClient) SendMessage(ctx context.Context, botID string, id int64, input apitypes.MessageInput) error {
	return a.doJSON(ctx, http.MethodPost, sessionPath(botID, id)+"/messages", input, nil)
}

func (a *workspaceClient) AbortSession(ctx context.Context, botID string, id int64, runTarget string) error {
	return a.doJSON(ctx, http.MethodPost, sessionPath(botID, id)+"/abort?runTarget="+url.QueryEscape(runTarget), nil, nil)
}

func (a *workspaceClient) ListSessions(ctx context.Context, botID string) ([]apitypes.Session, error) {
	var out apitypes.SessionList
	err := a.doJSON(ctx, http.MethodGet, botPath(botID)+"/sessions", nil, &out)
	return out.Sessions, err
}

func (a *workspaceClient) CreateSession(ctx context.Context, botID string) (apitypes.Session, error) {
	var out apitypes.Session
	err := a.doJSON(ctx, http.MethodPost, botPath(botID)+"/sessions", struct{}{}, &out)
	return out, err
}

func (a *workspaceClient) ListTasks(ctx context.Context) ([]apitypes.TaskSummary, error) {
	var out apitypes.TaskList
	err := a.doJSON(ctx, http.MethodGet, "/api/tasks", nil, &out)
	return out.Tasks, err
}

func (a *workspaceClient) ListPrompts(ctx context.Context) ([]apitypes.PromptSummary, error) {
	var out apitypes.PromptList
	err := a.doJSON(ctx, http.MethodGet, "/api/settings/prompts", nil, &out)
	return out.Prompts, err
}

func (a *workspaceClient) GetPrompt(ctx context.Context, promptID string) (*apitypes.Prompt, error) {
	var out apitypes.Prompt
	err := a.doJSON(ctx, http.MethodGet, "/api/settings/prompts/"+url.PathEscape(promptID), nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) CreatePrompt(ctx context.Context, input apitypes.PromptInput) (*apitypes.Prompt, error) {
	var out apitypes.Prompt
	err := a.doJSON(ctx, http.MethodPost, "/api/settings/prompts", input, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) UpdatePrompt(ctx context.Context, promptID string, input apitypes.PromptUpdate) error {
	return a.doJSON(ctx, http.MethodPut, "/api/settings/prompts/"+url.PathEscape(promptID), input, nil)
}

func (a *workspaceClient) DeletePrompt(ctx context.Context, promptID string) error {
	return a.doJSON(ctx, http.MethodDelete, "/api/settings/prompts/"+url.PathEscape(promptID), nil, nil)
}

func (a *workspaceClient) GetHealth(ctx context.Context) (*apitypes.Health, error) {
	var out apitypes.Health
	err := a.doJSON(ctx, http.MethodGet, "/api/health", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) GetSystemStatus(ctx context.Context) (*apitypes.SystemStatus, error) {
	var out apitypes.SystemStatus
	err := a.doJSON(ctx, http.MethodGet, "/api/system/status", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) GetSystemLogs(ctx context.Context, limit int) (*apitypes.SystemLogs, error) {
	path := "/api/system/logs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var out apitypes.SystemLogs
	err := a.doJSON(ctx, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) UpdateSystemSettings(ctx context.Context, channel apitypes.SystemUpdateChannel) (*apitypes.SystemStatus, error) {
	var out apitypes.SystemStatus
	err := a.doJSON(ctx, http.MethodPut, "/api/system/settings", apitypes.UpdateSystemSettingsJSONBody{UpdateChannel: channel}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) CheckSystemUpdate(ctx context.Context) (*apitypes.SystemStatus, error) {
	var out apitypes.SystemStatus
	err := a.doJSON(ctx, http.MethodPost, "/api/system/check-update", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) UpgradeSystem(ctx context.Context, version *string, force bool) (*apitypes.SystemStatus, error) {
	var out apitypes.SystemStatus
	body := apitypes.UpgradeSystemJSONBody{Version: version}
	if force {
		body.Force = &force
	}
	err := a.doJSON(ctx, http.MethodPost, "/api/system/upgrade", body, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) RestartSystem(ctx context.Context, force bool) (*apitypes.SystemStatus, error) {
	var out apitypes.SystemStatus
	body := apitypes.RestartSystemJSONBody{}
	if force {
		body.Force = &force
	}
	err := a.doJSON(ctx, http.MethodPost, "/api/system/restart", body, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) CancelSystemOperation(ctx context.Context) (*apitypes.SystemStatus, error) {
	var out apitypes.SystemStatus
	err := a.doJSON(ctx, http.MethodPost, "/api/system/cancel", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) BackupSystemDatabase(ctx context.Context) (*apitypes.SystemBackup, error) {
	var out apitypes.SystemBackup
	err := a.doJSON(ctx, http.MethodPost, "/api/system/backup", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) ListRunners(ctx context.Context) ([]apitypes.Runner, error) {
	var out apitypes.RunnerList
	err := a.doJSON(ctx, http.MethodGet, "/api/settings/runners", nil, &out)
	return out.Runners, err
}

func (a *workspaceClient) ListModelsExcludingProvider(ctx context.Context, excludeProvider string) ([]apitypes.Model, error) {
	path := "/api/models"
	if excludeProvider != "" {
		path += "?excludeProvider=" + url.QueryEscape(excludeProvider)
	}
	var out apitypes.ModelList
	err := a.doJSON(ctx, http.MethodGet, path, nil, &out)
	return out.Models, err
}

func (a *workspaceClient) SetProvider(ctx context.Context, providerID string, input apitypes.ProviderInput) (*apitypes.Provider, error) {
	var out apitypes.Provider
	err := a.doJSON(ctx, http.MethodPut, "/api/settings/providers/"+url.PathEscape(providerID), input, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) DeleteProvider(ctx context.Context, providerID string) error {
	return a.doJSON(ctx, http.MethodDelete, "/api/settings/providers/"+url.PathEscape(providerID), nil, nil)
}

func (a *workspaceClient) ListProviderModels(ctx context.Context, input apitypes.ProviderModelsInput) ([]apitypes.ProviderModel, error) {
	var out apitypes.ProviderModelList
	err := a.doJSON(ctx, http.MethodPost, "/api/settings/provider-models", input, &out)
	return out.Models, err
}

func (a *workspaceClient) SetProviderGroups(ctx context.Context, groups []apitypes.ProviderGroup) error {
	return a.doJSON(ctx, http.MethodPut, "/api/settings/provider-groups", groups, nil)
}

type runnerPairingCode struct {
	Code            string `json:"code"`
	TailcatAddress  string `json:"tailcatAddress,omitempty"`
	InstallerTag    string `json:"installerTag,omitempty"`
	InstallerSHA256 string `json:"installerSHA256,omitempty"`
}

func (a *workspaceClient) CreateRunner(ctx context.Context, input apitypes.RunnerInput) (*apitypes.Runner, error) {
	var out apitypes.Runner
	err := a.doJSON(ctx, http.MethodPost, "/api/settings/runners", input, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) UpdateRunner(ctx context.Context, runnerID string, input apitypes.RunnerInput) (*apitypes.Runner, error) {
	var out apitypes.Runner
	err := a.doJSON(ctx, http.MethodPut, "/api/settings/runners/"+url.PathEscape(runnerID), input, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) DeleteRunner(ctx context.Context, runnerID string) error {
	return a.doJSON(ctx, http.MethodDelete, "/api/settings/runners/"+url.PathEscape(runnerID), nil, nil)
}

func (a *workspaceClient) TestRunner(ctx context.Context, runnerID string) (*apitypes.RunnerTestResult, error) {
	var out apitypes.RunnerTestResult
	err := a.doJSON(ctx, http.MethodPost, "/api/settings/runners/"+url.PathEscape(runnerID)+"/test", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) ProbeRunner(ctx context.Context, input apitypes.RunnerProbeInput) (*apitypes.RunnerTestResult, error) {
	var out apitypes.RunnerTestResult
	err := a.doJSON(ctx, http.MethodPost, "/api/settings/runners/probe", input, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) DiscoverSSHConfig(ctx context.Context) (*apitypes.SshConfigDiscovery, error) {
	var out apitypes.SshConfigDiscovery
	err := a.doJSON(ctx, http.MethodGet, "/api/settings/runners/ssh-config", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) IssueRunnerCode(ctx context.Context, runnerID string) (*runnerPairingCode, error) {
	var out runnerPairingCode
	err := a.doJSON(ctx, http.MethodPost, "/api/settings/runners/"+url.PathEscape(runnerID)+"/pairing", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) RevokeRunner(ctx context.Context, runnerID string) error {
	return a.doJSON(ctx, http.MethodDelete, "/api/settings/runners/"+url.PathEscape(runnerID)+"/pairing", nil, nil)
}

func (a *workspaceClient) ForgetRunnerHostKey(ctx context.Context, runnerID string) error {
	return a.doJSON(ctx, http.MethodPost, "/api/settings/runners/"+url.PathEscape(runnerID)+"/forget-host-key", nil, nil)
}

func (a *workspaceClient) GetPreviewSettings(ctx context.Context) (*apitypes.PreviewSettings, error) {
	var out apitypes.PreviewSettings
	err := a.doJSON(ctx, http.MethodGet, "/api/settings/preview", nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) SetPreviewSettings(ctx context.Context, domain string) (*apitypes.PreviewSettings, error) {
	var out apitypes.PreviewSettings
	err := a.doJSON(ctx, http.MethodPut, "/api/settings/preview", apitypes.PreviewSettings{Domain: domain}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *workspaceClient) streamSession(ctx context.Context, path string, onEvent func(string, []byte)) error {
	req, err := a.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := a.send(req, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := workspaceStatusError(resp); err != nil {
		return err
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if contentType != "text/event-stream" {
		return errors.New("expected a Dex event stream")
	}

	// Transcript snapshots can be larger than bufio.Scanner's default limit.
	reader := bufio.NewReader(resp.Body)
	var event string
	var data []byte
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if len(data) > 0 {
				onEvent(event, data[:len(data)-1])
			}
			event, data = "", nil
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			data = append(append(data, value...), '\n')
		}
	}
}

func (a *workspaceClient) streamChanges(ctx context.Context, onReady func(), onInvalidate func([]string), onAuthExpired func(), onDisconnect ...func()) {
	const initialDelay = time.Second
	delay := initialDelay
	for ctx.Err() == nil {
		err := a.streamSession(ctx, "/api/events/stream", func(kind string, data []byte) {
			switch kind {
			case "ready":
				delay = initialDelay
				onReady()
			case "invalidate":
				var value struct {
					Topics []string `json:"topics"`
				}
				if json.Unmarshal(data, &value) == nil {
					onInvalidate(value.Topics)
				}
			}
		})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errDexAuthRequired) {
			onAuthExpired()
			return
		}
		for _, disconnect := range onDisconnect {
			disconnect()
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(15*time.Second, delay*2)
	}
}
