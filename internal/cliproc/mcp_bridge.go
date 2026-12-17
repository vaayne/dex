package cliproc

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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	CLIMCPBridge       = "cli-mcp-bridge"
	CLIMCPTokenBytes   = 32
	CLIMCPTokenPrefix  = "dex_at_"
	CLIMCPMessageLimit = 4 << 20
)

// RunCLIMCPCommand accepts either the legacy environment or a private file for this launch.
func RunCLIMCPCommand(ctx context.Context, in io.Reader, out io.Writer, args []string) error {
	endpoint, token := os.Getenv("DEX_MCP_URL"), os.Getenv("DEX_MCP_TOKEN")
	if len(args) == 0 {
		return RunCLIMCPBridge(ctx, in, out, endpoint, token)
	}
	invalid := errors.New("invalid Dex MCP bridge configuration")
	if endpoint != "" || token != "" || len(args) != 4 || args[0] != "--url" || args[2] != "--token-file" || !filepath.IsAbs(args[3]) {
		return invalid
	}
	u, err := url.Parse(args[1])
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return invalid
	}
	info, err := os.Lstat(args[3])
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != int64(len(CLIMCPTokenPrefix)+base64.RawURLEncoding.EncodedLen(CLIMCPTokenBytes)) {
		return invalid
	}
	data, err := os.ReadFile(args[3])
	if err != nil || !bytes.HasPrefix(data, []byte(CLIMCPTokenPrefix)) {
		return invalid
	}
	secret, err := base64.RawURLEncoding.DecodeString(string(data[len(CLIMCPTokenPrefix):]))
	if err != nil || len(secret) != CLIMCPTokenBytes {
		return invalid
	}
	if err := RunCLIMCPBridge(ctx, in, out, u.String(), string(data)); err != nil {
		return errors.New("the Dex MCP bridge failed")
	}
	return nil
}

// RunCLIMCPBridge relays stdio MCP messages to the HTTP endpoint for this turn.
func RunCLIMCPBridge(ctx context.Context, in io.Reader, out io.Writer, endpoint, token string) error {
	if endpoint == "" || !strings.HasPrefix(token, CLIMCPTokenPrefix) {
		return errors.New("the Dex MCP bridge requires a URL and a turn token")
	}
	// Do not send the grant to a proxy or follow a redirect to a different endpoint.
	transport := new(http.Transport)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards version, firstErr and writes to out
		version  string
		firstErr error
	)
	// fail records the first fatal error and cancels the other requests.
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
	}
	// write sends one reply line. Lines never interleave, and none is written after a fatal error.
	write := func(line []byte) {
		mu.Lock()
		defer mu.Unlock()
		if firstErr != nil {
			return
		}
		if _, err := fmt.Fprintf(out, "%s\n", line); err != nil {
			firstErr = err
			cancel()
		}
	}
	// Each message runs on its own goroutine, so a slow tool call does not delay other calls.
	send := func(line []byte) {
		defer wg.Done()
		//nolint:gosec // G704: the trusted CLI launcher selects the endpoint before any MCP input.
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
			fail(err)
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		method, metaVersion, name, named := requestHeaders(line)
		mu.Lock()
		known := version
		mu.Unlock()
		if metaVersion != "" {
			// MCP 2026-07-28 requests (such as the server/discover probe of Codex and
			// Antigravity) carry their own version, and the header must match it.
			req.Header.Set("MCP-Protocol-Version", metaVersion)
		} else if known != "" {
			req.Header.Set("MCP-Protocol-Version", known)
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
		//nolint:gosec // G704: only the launch endpoint is used. Redirects and proxies are disabled.
		resp, err := client.Do(req)
		if err != nil {
			fail(err)
			return
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			fail(err)
			return
		}
		switch resp.StatusCode {
		case http.StatusAccepted, http.StatusNoContent:
			// A notification has no JSON-RPC reply.
			return
		case http.StatusOK:
		case http.StatusBadRequest:
			// Forward JSON-RPC errors (such as pre-initialize probe rejections like server/discover)
			// so stdio clients can fall back to initialize instead of losing the bridge.
			if compact, ok := jsonRPCErrorLine(body); ok {
				write(compact)
				return
			}
			fail(fmt.Errorf("MCP bridge request returned HTTP %d", resp.StatusCode))
			return
		default:
			fail(fmt.Errorf("MCP bridge request returned HTTP %d", resp.StatusCode))
			return
		}
		// MCP clients wait for the initialize reply before they send other requests,
		// so the version is set before any request that needs it.
		mu.Lock()
		needVersion := version == ""
		mu.Unlock()
		if needVersion {
			var init struct {
				Result struct {
					ProtocolVersion string `json:"protocolVersion"`
				} `json:"result"`
			}
			if err := json.Unmarshal(body, &init); err != nil {
				fail(fmt.Errorf("read Dex MCP initialization: %w", err))
				return
			}
			mu.Lock()
			if version == "" {
				version = init.Result.ProtocolVersion
			}
			mu.Unlock()
		}
		write(bytes.TrimSpace(body))
	}

	// Read stdin on its own goroutine so that a fatal error ends the bridge
	// while the read is blocked. The goroutine ends with the process.
	scanned := make(chan error, 1)
	go func() {
		lines := bufio.NewScanner(in)
		lines.Buffer(make([]byte, 4096), CLIMCPMessageLimit)
		for lines.Scan() && ctx.Err() == nil {
			wg.Add(1)
			go send(bytes.Clone(lines.Bytes()))
		}
		scanned <- lines.Err()
	}()
	var scanErr error
	select {
	case scanErr = <-scanned:
		// At EOF, wait for in-flight requests and write their replies.
		wg.Wait()
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	if firstErr != nil {
		return firstErr
	}
	if scanErr != nil {
		return scanErr
	}
	return ctx.Err()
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
