package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type apiClient struct {
	origin string
}

func newAPIClient() *apiClient {
	return &apiClient{origin: strings.TrimRight(apiOrigin(), "/")}
}

func botAPIPath(botID string) string {
	return "/api/bots/" + url.PathEscape(botID)
}

func sessionAPIPath(botID string, id int64) string {
	return botAPIPath(botID) + "/sessions/" + strconv.FormatInt(id, 10)
}

func (c *apiClient) doJSON(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if len(msg) > 0 {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if output == nil {
		_, err := io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.UnmarshalRead(resp.Body, output)
}

func (c *apiClient) ListBots(ctx context.Context) ([]BotDTO, error) {
	var out BotsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/api/bots", nil, &out); err != nil {
		return nil, err
	}
	return out.Bots, nil
}

func (c *apiClient) GetMainSession(ctx context.Context, botID string) (SessionDTO, error) {
	var out SessionDTO
	if err := c.doJSON(ctx, http.MethodGet, botAPIPath(botID)+"/sessions/main", nil, &out); err != nil {
		return SessionDTO{}, err
	}
	if out.ID <= 0 {
		return SessionDTO{}, errors.New("invalid main session ID")
	}
	return out, nil
}

func (c *apiClient) ListSessions(ctx context.Context, botID string) ([]SessionDTO, error) {
	var out SessionsResponse
	if err := c.doJSON(ctx, http.MethodGet, botAPIPath(botID)+"/sessions", nil, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func (c *apiClient) CreateSession(ctx context.Context, botID string) (SessionDTO, error) {
	var out SessionDTO
	if err := c.doJSON(ctx, http.MethodPost, botAPIPath(botID)+"/sessions", nil, &out); err != nil {
		return SessionDTO{}, err
	}
	if out.ID <= 0 {
		return SessionDTO{}, errors.New("invalid created session ID")
	}
	return out, nil
}

func (c *apiClient) SendMessage(ctx context.Context, botID string, sessionID int64, input MessageInputDTO) error {
	return c.doJSON(ctx, http.MethodPost, sessionAPIPath(botID, sessionID)+"/messages", input, nil)
}

func (c *apiClient) AbortSession(ctx context.Context, botID string, sessionID int64, runTarget string) error {
	path := sessionAPIPath(botID, sessionID) + "/abort"
	if runTarget != "" {
		path += "?runTarget=" + url.QueryEscape(runTarget)
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

func (c *apiClient) ListTasks(ctx context.Context) ([]TaskDTO, error) {
	var out TasksResponse
	if err := c.doJSON(ctx, http.MethodGet, "/api/tasks?includeClosed=true", nil, &out); err != nil {
		return nil, err
	}
	return out.Tasks, nil
}

func (c *apiClient) GetBoardAttention(ctx context.Context) (BoardAttentionDTO, error) {
	var out BoardAttentionDTO
	if err := c.doJSON(ctx, http.MethodGet, "/api/board/attention", nil, &out); err != nil {
		return BoardAttentionDTO{}, err
	}
	return out, nil
}
