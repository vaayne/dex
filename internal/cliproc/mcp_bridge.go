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
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	CLIMCPBridge          = "cli-mcp-bridge"
	CLIMCPBridgeAckHeader = "X-Dex-MCP-Bridge-Ack"
	CLIMCPTokenPrefix     = "dex_at_"
	CLIMCPMessageLimit    = 4 << 20
)

// RunCLIMCPCommand accepts either the legacy environment or a private file for this launch.
func RunCLIMCPCommand(ctx context.Context, in io.Reader, out io.Writer, args []string) error {
	if len(args) == 0 {
		return RunCLIMCPBridgeWithStderr(ctx, in, out, os.Stderr, os.Getenv("DEX_MCP_URL"), os.Getenv("DEX_MCP_TOKEN"))
	}
	invalid := errors.New("invalid Dex MCP bridge configuration")
	if len(args) != 4 || args[0] != "--url" || args[2] != "--token-file" || !filepath.IsAbs(args[3]) {
		return invalid
	}
	u, err := url.Parse(args[1])
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return invalid
	}
	info, err := os.Lstat(args[3])
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return invalid
	}
	data, err := os.ReadFile(args[3])
	if err != nil {
		return invalid
	}
	err = RunCLIMCPBridgeWithStderr(ctx, in, out, os.Stderr, u.String(), string(data))
	// Keep the transport error without the launch URL.
	if request, ok := errors.AsType[*url.Error](err); ok {
		return request.Err
	}
	return err
}

// RunCLIMCPBridge relays stdio MCP messages to the HTTP endpoint for this turn.
func RunCLIMCPBridge(ctx context.Context, in io.Reader, out io.Writer, endpoint, token string) error {
	return RunCLIMCPBridgeWithStderr(ctx, in, out, nil, endpoint, token)
}

// RunCLIMCPBridgeWithStderr relays stdio MCP messages to the HTTP endpoint and writes
// safe, token-free diagnostics to errOut when non-nil.
func RunCLIMCPBridgeWithStderr(ctx context.Context, in io.Reader, out, errOut io.Writer, endpoint, token string) error {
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
		wg          sync.WaitGroup
		mu          sync.Mutex // guards version, initialized, firstErr, and writes to out/errOut
		version     string
		initialized bool
		firstErr    error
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
	write := func(line []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		if firstErr != nil {
			return false
		}
		if _, err := fmt.Fprintf(out, "%s\n", line); err != nil {
			firstErr = err
			cancel()
			return false
		}
		return true
	}
	logDiag := func(phase, kind string, status int, method, reason string) {
		if errOut == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		safeMethod := safeMethodLabel(method)
		if reason != "" {
			_, _ = fmt.Fprintf(errOut, "dex cli-mcp-bridge: phase=%s kind=%s status=%d method=%s reason=%s\n",
				phase, kind, status, safeMethod, reason)
			return
		}
		_, _ = fmt.Fprintf(errOut, "dex cli-mcp-bridge: phase=%s kind=%s status=%d method=%s\n",
			phase, kind, status, safeMethod)
	}
	// Each message runs on its own goroutine, so a slow tool call does not delay other calls.
	send := func(line []byte) {
		reqMeta := parseRequestMeta(line)
		isInitMethod := reqMeta.method == "initialize" || reqMeta.method == "server/discover"
		mu.Lock()
		known := version
		wasInitialized := initialized
		mu.Unlock()
		phase := "request"
		if isInitMethod || !wasInitialized {
			phase = "initialization"
		}
		handleFailure := func(kind string, status int, cause error) {
			var safeMsg, reason string
			var wrapped error
			switch kind {
			case "empty_response":
				safeMsg = fmt.Sprintf("Dex MCP bridge %s returned empty HTTP %d response", phase, status)
				wrapped = errors.New(safeMsg)
			case "invalid_json":
				safeMsg = fmt.Sprintf("Dex MCP bridge %s returned invalid JSON-RPC HTTP %d response", phase, status)
				wrapped = errors.New(safeMsg)
			case "http_status":
				safeMsg = fmt.Sprintf("Dex MCP bridge %s returned HTTP %d", phase, status)
				wrapped = errors.New(safeMsg)
			default:
				var safeWrap error
				reason, safeWrap = classifyTransportError(cause)
				safeMsg = fmt.Sprintf("Dex MCP bridge %s transport error", phase)
				if safeWrap != nil {
					wrapped = fmt.Errorf("%s: %w", safeMsg, safeWrap)
				} else {
					wrapped = fmt.Errorf("%s (%s)", safeMsg, reason)
				}
			}
			logDiag(phase, kind, status, reqMeta.method, reason)
			// After initialization succeeds, return a JSON-RPC error for this request without
			// replaying it or killing the bridge, so the warm CLI recovers when the link returns.
			mu.Lock()
			alive := initialized
			mu.Unlock()
			if alive && !isInitMethod {
				if ctx.Err() != nil {
					return
				}
				if reqMeta.hasID {
					if reply, err := marshalJSONRPCError(reqMeta.id, safeMsg); err == nil {
						write(reply)
					}
				}
				return
			}
			fail(wrapped)
		}

		//nolint:gosec // G704: the trusted CLI launcher selects the endpoint before any MCP input.
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
			handleFailure("transport_error", 0, err)
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		if reqMeta.metaVersion != "" {
			// MCP 2026-07-28 requests (such as the server/discover probe of Codex and
			// Antigravity) carry their own version, and the header must match it.
			req.Header.Set("MCP-Protocol-Version", reqMeta.metaVersion)
		} else if known != "" {
			req.Header.Set("MCP-Protocol-Version", known)
		}
		if reqMeta.method != "" {
			// Required from MCP 2026-07-28. Older versions ignore it.
			req.Header.Set("Mcp-Method", reqMeta.method)
		}
		if reqMeta.named {
			// Required from MCP 2026-07-28 for tools/call, prompts/get and resources/read.
			// The bridge does not send Mcp-Param-* headers: no Dex tool declares
			// x-mcp-header. Add them if a Dex tool starts to declare one.
			req.Header.Set("Mcp-Name", headerValue(reqMeta.name))
		}
		//nolint:gosec // G704: only the launch endpoint is used. Redirects and proxies are disabled.
		resp, err := client.Do(req)
		if err != nil {
			handleFailure("transport_error", 0, err)
			return
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			handleFailure("transport_error", 0, err)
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
			handleFailure("http_status", resp.StatusCode, nil)
			return
		default:
			handleFailure("http_status", resp.StatusCode, nil)
			return
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 {
			handleFailure("empty_response", resp.StatusCode, nil)
			return
		}
		var envelope struct {
			JSONRPC string         `json:"jsonrpc"`
			ID      jsontext.Value `json:"id"`
			Result  jsontext.Value `json:"result"`
			Error   jsontext.Value `json:"error"`
		}
		if err := json.Unmarshal(trimmed, &envelope); err != nil || envelope.JSONRPC != "2.0" {
			handleFailure("invalid_json", resp.StatusCode, nil)
			return
		}
		hasResult := len(envelope.Result) > 0 && string(envelope.Result) != "null"
		hasError := len(envelope.Error) > 0 && string(envelope.Error) != "null"
		if (len(envelope.Result) > 0 && len(envelope.Error) > 0) || (!hasResult && !hasError) || (reqMeta.hasID && !jsonIDEqual(reqMeta.id, envelope.ID)) {
			handleFailure("invalid_json", resp.StatusCode, nil)
			return
		}
		shouldAck := false
		if hasResult {
			var initResult struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(envelope.Result, &initResult)
			mu.Lock()
			initialized = true
			if version == "" && initResult.ProtocolVersion != "" {
				version = initResult.ProtocolVersion
			}
			mu.Unlock()
			if reqMeta.method == "tools/list" && reqMeta.hasID && hasUsableToolsList(envelope.Result) {
				shouldAck = true
			}
		}
		compact := jsontext.Value(trimmed)
		if compact.Compact() == nil {
			trimmed = compact
		}
		if write(trimmed) && shouldAck {
			sendBridgeAck(ctx, client, endpoint, token)
		}
	}

	// Read stdin on its own goroutine so that a fatal error ends the bridge
	// while the read is blocked. The goroutine ends with the process.
	scanned := make(chan error, 1)
	go func() {
		lines := bufio.NewScanner(in)
		lines.Buffer(make([]byte, 4096), CLIMCPMessageLimit)
		for lines.Scan() && ctx.Err() == nil {
			line := bytes.Clone(lines.Bytes())
			wg.Go(func() { send(line) })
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

type bridgeRequestMeta struct {
	id          jsontext.Value
	hasID       bool
	method      string
	metaVersion string
	name        string
	named       bool
}

// safeMethodLabel restricts logged method names to a fixed allowlist so untrusted
// stdin payloads can never be echoed to stderr.
func safeMethodLabel(method string) string {
	switch method {
	case "initialize", "server/discover", "notifications/initialized",
		"tools/list", "tools/call", "prompts/get", "resources/read":
		return method
	case "":
		return "unknown"
	default:
		return "other"
	}
}

// classifyTransportError maps transport failures to fixed safe categories and only
// preserves typed/sentinel errors that cannot echo untrusted HTTP lines, URLs, or bodies.
func classifyTransportError(cause error) (reason string, safeWrap error) {
	if request, ok := errors.AsType[*url.Error](cause); ok {
		cause = request.Err
	}
	switch {
	case cause == nil:
		return "transport_failed", nil
	case errors.Is(cause, context.Canceled):
		return "canceled", context.Canceled
	case errors.Is(cause, context.DeadlineExceeded):
		return "timeout", context.DeadlineExceeded
	case errors.Is(cause, http.ErrUseLastResponse):
		return "redirect_blocked", nil
	case errors.Is(cause, io.EOF), errors.Is(cause, io.ErrUnexpectedEOF):
		return "eof", io.EOF
	}
	if opErr, ok := errors.AsType[*net.OpError](cause); ok {
		switch opErr.Op {
		case "dial":
			return "connect_failed", opErr
		case "read":
			return "read_failed", opErr
		case "write":
			return "write_failed", opErr
		default:
			return "net_error", opErr
		}
	}
	return "protocol_or_transport_error", nil
}

func marshalJSONRPCError(id jsontext.Value, message string) ([]byte, error) {
	type errBody struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	type errReply struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      jsontext.Value `json:"id"`
		Error   errBody        `json:"error"`
	}
	return json.Marshal(errReply{
		JSONRPC: "2.0",
		ID:      id,
		Error:   errBody{Code: -32000, Message: message},
	})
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

// parseRequestMeta reads the values that the Streamable HTTP transport repeats in headers,
// plus the JSON-RPC request ID for safe post-initialization error replies.
// A message that is not a JSON-RPC object, such as a batch, returns empty values.
func parseRequestMeta(line []byte) bridgeRequestMeta {
	var msg struct {
		ID     jsontext.Value `json:"id"`
		Method string         `json:"method"`
		Params struct {
			Name string `json:"name"`
			URI  string `json:"uri"`
			Meta struct {
				ProtocolVersion string `json:"io.modelcontextprotocol/protocolVersion"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return bridgeRequestMeta{}
	}
	meta := bridgeRequestMeta{
		method:      msg.Method,
		metaVersion: msg.Params.Meta.ProtocolVersion,
	}
	if len(msg.ID) > 0 && string(msg.ID) != "null" {
		meta.id = msg.ID
		meta.hasID = true
	}
	switch msg.Method {
	case "tools/call", "prompts/get":
		meta.name, meta.named = msg.Params.Name, true
	case "resources/read":
		meta.name, meta.named = msg.Params.URI, true
	}
	return meta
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

// sendBridgeAck tells Dex that the client side of the bridge received a valid
// tools/list JSON-RPC result and wrote it to stdout (not swallowed by a reverse proxy).
// Failure is non-fatal: Dex simply falls back to evicting the warm handle at turn end.
func sendBridgeAck(ctx context.Context, client *http.Client, endpoint, token string) {
	ackCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	//nolint:gosec // G704: only the trusted launch endpoint is used. Redirects and proxies are disabled.
	req, err := http.NewRequestWithContext(ackCtx, http.MethodPost, endpoint, strings.NewReader("{}"))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(CLIMCPBridgeAckHeader, "tools/list")
	//nolint:gosec // G704: only the trusted launch endpoint is used. Redirects and proxies are disabled.
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func jsonIDEqual(a, b jsontext.Value) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	kind := a.Kind()
	if kind != b.Kind() {
		return false
	}
	if kind == '"' {
		var sa, sb string
		return json.Unmarshal(a, &sa) == nil && json.Unmarshal(b, &sb) == nil && sa == sb
	}
	if kind == '0' {
		return jsonNumberEqual(string(bytes.TrimSpace(a)), string(bytes.TrimSpace(b)))
	}
	return false
}

func jsonNumberEqual(a, b string) bool {
	if ia, errA := strconv.ParseInt(a, 10, 64); errA == nil {
		if ib, errB := strconv.ParseInt(b, 10, 64); errB == nil {
			return ia == ib
		}
	}
	if ia, okA := new(big.Int).SetString(a, 10); okA {
		if ib, okB := new(big.Int).SetString(b, 10); okB {
			return ia.Cmp(ib) == 0
		}
	}
	if !safeJSONRatInput(a) || !safeJSONRatInput(b) {
		return a == b
	}
	ra, okA := new(big.Rat).SetString(a)
	rb, okB := new(big.Rat).SetString(b)
	return okA && okB && ra.Cmp(rb) == 0
}

func safeJSONRatInput(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exp, err := strconv.ParseInt(s[i+1:], 10, 64)
		if err != nil || exp < -1000 || exp > 1000 {
			return false
		}
	}
	return true
}

func hasUsableToolsList(raw jsontext.Value) bool {
	var list struct {
		Tools []jsontext.Value `json:"tools"`
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Tools) == 0 {
		return false
	}
	for _, item := range list.Tools {
		if item.Kind() != '{' {
			return false
		}
		var tool struct {
			Name        string         `json:"name"`
			InputSchema jsontext.Value `json:"inputSchema"`
		}
		if err := json.Unmarshal(item, &tool); err != nil {
			return false
		}
		if strings.TrimSpace(tool.Name) == "" || tool.InputSchema.Kind() != '{' {
			return false
		}
	}
	return true
}
