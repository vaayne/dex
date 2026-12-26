package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

func (c *apiClient) doJSON(ctx context.Context, method, path string, output any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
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
	if err := c.doJSON(ctx, http.MethodGet, "/api/bots", &out); err != nil {
		return nil, err
	}
	return out.Bots, nil
}

func (c *apiClient) GetMainSession(ctx context.Context, botID string) (SessionDTO, error) {
	var out SessionDTO
	if err := c.doJSON(ctx, http.MethodGet, botAPIPath(botID)+"/sessions/main", &out); err != nil {
		return SessionDTO{}, err
	}
	if out.ID <= 0 {
		return SessionDTO{}, errors.New("invalid main session ID")
	}
	return out, nil
}

func (c *apiClient) ListSessions(ctx context.Context, botID string) ([]SessionDTO, error) {
	var out SessionsResponse
	if err := c.doJSON(ctx, http.MethodGet, botAPIPath(botID)+"/sessions", &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func (c *apiClient) CreateSession(ctx context.Context, botID string) (SessionDTO, error) {
	var out SessionDTO
	if err := c.doJSON(ctx, http.MethodPost, botAPIPath(botID)+"/sessions", &out); err != nil {
		return SessionDTO{}, err
	}
	if out.ID <= 0 {
		return SessionDTO{}, errors.New("invalid created session ID")
	}
	return out, nil
}

func (c *apiClient) ListTasks(ctx context.Context) ([]TaskDTO, error) {
	var out TasksResponse
	if err := c.doJSON(ctx, http.MethodGet, "/api/tasks?includeClosed=true", &out); err != nil {
		return nil, err
	}
	return out.Tasks, nil
}

func (c *apiClient) GetBoardAttention(ctx context.Context) (BoardAttentionDTO, error) {
	var out BoardAttentionDTO
	if err := c.doJSON(ctx, http.MethodGet, "/api/board/attention", &out); err != nil {
		return BoardAttentionDTO{}, err
	}
	return out, nil
}
