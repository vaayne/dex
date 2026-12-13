package acpproc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	AcpMCPBridge       = "acp-mcp-bridge"
	AcpMCPTokenPrefix  = "dex_at_"
	AcpMCPMessageLimit = 4 << 20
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
	lines.Buffer(make([]byte, 4096), AcpMCPMessageLimit)
	var version string
	for lines.Scan() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(lines.Bytes()))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		method, metaVersion, name, named := requestHeaders(lines.Bytes())
		if metaVersion != "" {
			// MCP 2026-07-28 requests (such as the server/discover probe of Codex and
			// Antigravity) carry their own version, and the header must match it.
			req.Header.Set("MCP-Protocol-Version", metaVersion)
		} else if version != "" {
			req.Header.Set("MCP-Protocol-Version", version)
		}
		if method != "" {
			// Required from MCP 2026-07-28. Older versions ignore it.
			req.Header.Set("Mcp-Method", method)
		}
		if named {
			// Required from MCP 2026-07-28 for tools/call, prompts/get and resources/read.
			// The bridge does not send Mcp-Param-* headers: no Dex tool declares
			// x-mcp-header. Add them if a Dex tool starts to declare one.
			req.Header.Set("Mcp-Name", headerValue(name))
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
		case http.StatusBadRequest:
			// Forward JSON-RPC errors (such as pre-initialize probe rejections like server/discover)
			// so stdio clients can fall back to initialize instead of losing the bridge.
			if compact, ok := jsonRPCErrorLine(body); ok {
				if _, err := fmt.Fprintf(out, "%s\n", compact); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("MCP bridge request returned HTTP %d", resp.StatusCode)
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

func jsonRPCErrorLine(body []byte) ([]byte, bool) {
	var msg struct {
		JSONRPC string         `json:"jsonrpc"`
		Error   jsontext.Value `json:"error"`
	}
	if err := json.Unmarshal(body, &msg); err != nil || msg.JSONRPC != "2.0" || msg.Error.Kind() != '{' {
		return nil, false
	}
	compact := jsontext.Value(bytes.Clone(body))
	if err := compact.Compact(); err != nil {
		return nil, false
	}
	return []byte(compact), true
}

// requestHeaders reads the values that the Streamable HTTP transport repeats in headers.
// named reports whether the method requires an Mcp-Name header.
// A message that is not a JSON-RPC object, such as a batch, returns empty values.
func requestHeaders(line []byte) (method, metaVersion, name string, named bool) {
	var msg struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
			URI  string `json:"uri"`
			Meta struct {
				ProtocolVersion string `json:"io.modelcontextprotocol/protocolVersion"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return "", "", "", false
	}
	switch msg.Method {
	case "tools/call", "prompts/get":
		name, named = msg.Params.Name, true
	case "resources/read":
		name, named = msg.Params.URI, true
	}
	return msg.Method, msg.Params.Meta.ProtocolVersion, name, named
}

// headerValue encodes a value as =?base64?...?= when it cannot travel as a plain
// header value: it has leading or trailing whitespace, a byte outside 0x20-0x7E,
// or it already looks like an encoded value.
func headerValue(v string) string {
	encode := v != strings.Trim(v, " \t") || strings.HasPrefix(v, "=?base64?") && strings.HasSuffix(v, "?=")
	for i := 0; !encode && i < len(v); i++ {
		encode = v[i] < 0x20 || v[i] > 0x7e
	}
	if !encode {
		return v
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
}
