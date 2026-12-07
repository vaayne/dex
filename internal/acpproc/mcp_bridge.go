package acpproc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	AcpMCPBridge      = "acp-mcp-bridge"
	AcpMCPTokenPrefix = "dex_at_"
)

// RunAcpMCPBridge relays stdio MCP messages to the HTTP endpoint for this turn.
func RunAcpMCPBridge(ctx context.Context, in io.Reader, out io.Writer, endpoint, token string) error {
	if endpoint == "" || !strings.HasPrefix(token, AcpMCPTokenPrefix) {
		return errors.New("the Dex MCP bridge requires a URL and a turn token")
	}
	// Do not send the grant to a proxy or follow a redirect to a different endpoint.
	transport := new(http.Transport)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 4096), 256<<10)
	var version string
	for lines.Scan() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(lines.Bytes()))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		if version != "" {
			req.Header.Set("MCP-Protocol-Version", version)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		switch resp.StatusCode {
		case http.StatusAccepted, http.StatusNoContent:
			// A notification has no JSON-RPC reply.
			continue
		case http.StatusOK:
		default:
			return fmt.Errorf("MCP bridge request returned HTTP %d", resp.StatusCode)
		}
		if version == "" {
			var init struct {
				Result struct {
					ProtocolVersion string `json:"protocolVersion"`
				} `json:"result"`
			}
			if err := json.Unmarshal(body, &init); err != nil {
				return fmt.Errorf("read Dex MCP initialization: %w", err)
			}
			version = init.Result.ProtocolVersion
		}
		if _, err := fmt.Fprintf(out, "%s\n", bytes.TrimSpace(body)); err != nil {
			return err
		}
	}
	return lines.Err()
}
