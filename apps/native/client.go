package main

import (
	"bufio"
	"bytes"
	"context"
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
)

const (
	workspaceProbeTimeout    = 4 * time.Second
	workspaceRequestTimeout  = 10 * time.Second
	workspaceTransferTimeout = 2 * time.Minute
)

var errDexAuthRequired = errors.New("remote Dex authentication is required")

type workspaceClient struct {
	origin    string
	token     string
	local     http.Handler
	transport http.RoundTripper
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
