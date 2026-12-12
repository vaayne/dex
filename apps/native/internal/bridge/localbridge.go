// Package bridge dispatches local WebView requests to the in-process Dex handler.
package bridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/recally-io/dex/apps/web"
)

const (
	// AppleOrigin is the local workspace origin in WebKit.
	AppleOrigin = "dex-local://workspace"
	// LocalHost is the synthetic HTTP host for local workspace requests.
	LocalHost          = "local.dex.internal"
	localAndroidOrigin = "https://" + LocalHost
)

// The Web preview sets this only on local requests. The bridge consumes it
// before calling the workspace API; ordinary downloads do not have this cap.
const artifactPreviewLimitHeader = "X-Dex-Artifact-Preview-Limit"

//go:embed localbridge.js
var localBridgeJS string

var localScriptHash = sync.OnceValue(func() string {
	hash := sha256.Sum256([]byte(localBridgeJS))
	return "'sha256-" + base64.StdEncoding.EncodeToString(hash[:]) + "'"
})

// Bridge serves requests from one local WebView.
type Bridge struct {
	handler http.Handler
	mu      sync.Mutex
	streams map[string]*localStream
}

// New makes a bridge for the local workspace handler.
func New(handler http.Handler) *Bridge { return &Bridge{handler: handler} }

// Script returns the local workspace shim for WebKit to inject at document start.
func Script() string { return localBridgeJS }

type localStream struct{ cancel context.CancelFunc }

type localRequest struct {
	Method string      `json:"method"`
	URL    string      `json:"url"`
	Header http.Header `json:"headers"`
	Body   []byte      `json:"body"`
}

// Response contains the status, headers, and body of a local request.
type Response struct {
	Status  int         `json:"status,omitzero"`
	Headers http.Header `json:"headers,omitempty"`
	Body    []byte      `json:"body,omitempty"`
	Error   string      `json:"error,omitempty"`
}

func (b *Bridge) serveStatic(ctx context.Context, method, rawURL string, headers http.Header) (Response, error) {
	if method != http.MethodGet && method != http.MethodHead {
		return Response{Status: http.StatusMethodNotAllowed}, nil
	}
	req, err := localHTTP(ctx, localRequest{Method: method, URL: rawURL, Header: headers}, false)
	if err != nil {
		return Response{}, err
	}
	apiPath := req.URL.Path == "/api" || strings.HasPrefix(req.URL.Path, "/api/")
	response := b.serve(req, localWriter{blockHTML: apiPath})
	spa := response.Headers.Get(web.SPAIndexHeader) == "1"
	response.Headers.Del(web.SPAIndexHeader)
	if !isHTML(response.Headers) {
		return response, nil
	}
	if !spa || response.Status != http.StatusOK || sandboxed(response.Headers) {
		return response, nil
	}
	for _, prefix := range []string{"/assets", "/hooks", "/machine", "/mcp"} {
		if req.URL.Path == prefix || strings.HasPrefix(req.URL.Path, prefix+"/") {
			return response, nil
		}
	}
	// Android's Java interface is visible to frames. Its workspace must not load any.
	const directives = "; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; script-src 'self'"
	policy := "frame-src 'none'" + directives
	address, _, _ := strings.Cut(rawURL, "?")
	switch {
	case address == AppleOrigin || strings.HasPrefix(address, AppleOrigin+"/"):
		policy = "frame-src dex-artifact:" + directives
	case address == localAndroidOrigin || strings.HasPrefix(address, localAndroidOrigin+"/"):
		policy += " " + localScriptHash()
		if method == http.MethodGet {
			if before, after, found := bytes.Cut(response.Body, []byte("<head>")); found {
				response.Body = bytes.Join([][]byte{before, []byte("<head><script>"), []byte(localBridgeJS), []byte("</script>"), after}, nil)
				response.Headers.Del("Content-Length")
			}
		}
	}
	response.Headers.Set("Content-Security-Policy", policy)
	return response, nil
}

// A sandbox may be in any directive of any policy. Never replace such policies.
func sandboxed(headers http.Header) bool {
	for _, header := range headers.Values("Content-Security-Policy") {
		for policy := range strings.SplitSeq(header, ",") {
			for directive := range strings.SplitSeq(policy, ";") {
				name := strings.TrimLeftFunc(directive, unicode.IsSpace)
				if split := strings.IndexFunc(name, unicode.IsSpace); split >= 0 {
					name = name[:split]
				}
				if strings.EqualFold(name, "sandbox") {
					return true
				}
			}
		}
	}
	return false
}

func (b *Bridge) fetch(ctx context.Context, input localRequest) (Response, error) {
	switch input.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return Response{Status: http.StatusMethodNotAllowed}, nil
	}
	req, err := localHTTP(ctx, input, true)
	if err != nil {
		return Response{}, err
	}
	var w localWriter
	if raw := req.Header.Get(artifactPreviewLimitHeader); raw != "" {
		req.Header.Del(artifactPreviewLimitHeader)
		limit, ok := parseArtifactPreviewLimit(raw)
		if !ok || req.Method != http.MethodGet {
			return Response{Status: http.StatusBadRequest}, nil
		}
		w.previewLimit = limit
	}
	return b.serve(req, w), nil
}

func parseArtifactPreviewLimit(raw string) (int, bool) {
	limit, err := strconv.Atoi(raw)
	return limit, err == nil && (limit == 512<<10 || limit == 5<<20)
}

func localHTTP(ctx context.Context, input localRequest, apiOnly bool) (*http.Request, error) {
	u, err := url.Parse(input.URL)
	if err != nil || u.User != nil || u.Opaque != "" || u.Fragment != "" || strings.HasPrefix(input.URL, "//") {
		return nil, errors.New("invalid local workspace URL")
	}
	relative := u.Scheme == "" && u.Host == ""
	origin := u.Scheme + "://" + u.Host
	if !relative && origin != AppleOrigin && origin != localAndroidOrigin {
		return nil, errors.New("invalid local workspace URL")
	}
	if u.Path == "" && u.Host != "" {
		u.Path = "/"
	}
	if !strings.HasPrefix(u.Path, "/") || strings.Contains(u.Path, "//") || (apiOnly && !strings.HasPrefix(u.EscapedPath(), "/api/")) {
		return nil, errors.New("invalid local workspace path")
	}
	for segment := range strings.SplitSeq(u.Path, "/") {
		if segment == "." || segment == ".." {
			return nil, errors.New("invalid local workspace path")
		}
	}
	// The native view checks the caller and the URL before reaching this point.
	// This is not an HTTP peer. Do not carry browser cross-origin metadata to
	// the synthetic request or change the server's cross-origin middleware.
	req, err := http.NewRequestWithContext(ctx, input.Method, u.RequestURI(), bytes.NewReader(input.Body))
	if err != nil {
		return nil, err
	}
	req.Host = LocalHost
	req.RequestURI = u.RequestURI()
	for key, values := range input.Header {
		switch http.CanonicalHeaderKey(key) {
		case "Origin", "Sec-Fetch-Site", "Host", "Content-Length":
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	return req, nil
}

func (b *Bridge) serve(req *http.Request, w localWriter) Response {
	w.header = make(http.Header)
	b.handler.ServeHTTP(&w, req)
	w.WriteHeader(http.StatusOK)
	var body []byte
	if req.Method != http.MethodHead {
		body = w.body.Bytes()
	}
	return Response{Status: w.status, Headers: w.sent, Body: body}
}

// openSSE delivers each flush before the handler returns.
// onEnd runs when the handler has returned, including after closeSSE.
func (b *Bridge) openSSE(ctx context.Context, id, rawURL, lastEventID string, onChunk func([]byte), onEnd func(error)) error {
	ctx, cancel := context.WithCancel(ctx)
	req, err := localHTTP(ctx, localRequest{Method: http.MethodGet, URL: rawURL, Header: http.Header{
		"Accept": {"text/event-stream"}, "Last-Event-ID": {lastEventID},
	}}, true)
	if err != nil {
		cancel()
		return err
	}
	stream := &localStream{cancel: cancel}
	b.mu.Lock()
	if b.streams[id] != nil {
		b.mu.Unlock()
		cancel()
		return errors.New("local event stream already open")
	}
	if b.streams == nil {
		b.streams = make(map[string]*localStream)
	}
	b.streams[id] = stream
	b.mu.Unlock()
	go func() {
		defer cancel()
		w := &localStreamWriter{header: make(http.Header), ctx: ctx, send: onChunk}
		b.handler.ServeHTTP(w, req)
		if ctx.Err() == nil {
			w.Flush()
		}
		b.mu.Lock()
		delete(b.streams, id)
		b.mu.Unlock()
		onEnd(w.err)
	}()
	return nil
}

func (b *Bridge) closeSSE(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if stream := b.streams[id]; stream != nil {
		stream.cancel()
	}
}

func isHTML(headers http.Header) bool {
	mediaType, _, _ := strings.Cut(headers.Get("Content-Type"), ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "text/html")
}

var errLocalResponseBodyRejected = errors.New("local response body rejected")

type localWriter struct {
	header, sent http.Header
	status       int
	body         bytes.Buffer
	blockHTML    bool
	previewLimit int
	rejectBody   bool
}

func (w *localWriter) Header() http.Header { return w.header }

func (w *localWriter) WriteHeader(status int) {
	if w.status != 0 || status < 200 {
		return
	}
	w.status, w.sent = status, w.header.Clone()
	switch {
	case w.blockHTML && isHTML(w.sent):
		// API HTML must never become a local workspace document.
		w.reject(http.StatusForbidden)
	case w.previewLimit != 0:
		length, _ := strconv.ParseInt(w.sent.Get("Content-Length"), 10, 64)
		switch {
		case status != http.StatusOK || !isHTML(w.sent):
			w.reject(status)
		case length > int64(w.previewLimit):
			w.reject(http.StatusRequestEntityTooLarge)
		}
	}
}

func (w *localWriter) reject(status int) {
	w.status, w.rejectBody = status, true
	w.sent.Del("Content-Length")
	w.sent.Del("Content-Disposition")
	w.body = bytes.Buffer{}
}

func (w *localWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		if _, ok := w.header["Content-Type"]; !ok && len(p) > 0 {
			w.header.Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	if !w.rejectBody && w.previewLimit != 0 && len(p) > w.previewLimit-w.body.Len() {
		w.reject(http.StatusRequestEntityTooLarge)
	}
	if w.rejectBody {
		return 0, errLocalResponseBodyRejected
	}
	return w.body.Write(p)
}

type localStreamWriter struct {
	localWriter
	ctx    context.Context
	send   func([]byte)
	opened bool
	err    error
}

func (w *localStreamWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.localWriter.Write(p)
}

func (w *localStreamWriter) Flush() { _ = w.FlushError() }

func (w *localStreamWriter) FlushError() error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if !w.opened {
		w.WriteHeader(http.StatusOK)
		kind, _, _ := mime.ParseMediaType(w.sent.Get("Content-Type"))
		if w.status != http.StatusOK || kind != "text/event-stream" {
			w.err = fmt.Errorf("local event stream: status %d, content type %q", w.status, kind)
			return w.err
		}
	} else if w.body.Len() == 0 {
		return nil
	}
	w.opened = true
	w.send(bytes.Clone(w.body.Bytes()))
	w.body.Reset()
	return nil
}

// localMessage is the wire format of the local WebView, not an HTTP protocol.
type localMessage struct {
	Op          string `json:"op"`
	ID          string `json:"id"`
	LastEventID string `json:"lastEventId"`
	localRequest
}

// EncodeStaticRequest encodes a WebKit scheme request as a bridge message.
func EncodeStaticRequest(id, method, rawURL string, headers http.Header) ([]byte, error) {
	return json.Marshal(localMessage{Op: "static", ID: id, Method: method, URL: rawURL, Header: headers})
}

// HandleMessage dispatches a request. It can call send from another goroutine.
// Set static only for requests from the native scheme handler.
func (b *Bridge) HandleMessage(ctx context.Context, raw string, static bool, send func(string, any)) {
	var msg localMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil || msg.ID == "" || static != (msg.Op == "static") {
		return
	}
	switch msg.Op {
	case "fetch":
		go func() {
			response, err := b.fetch(ctx, msg.localRequest)
			if err != nil {
				response.Error = err.Error()
			}
			send("eval", localJSEvent("fetch", msg.ID, response))
		}()
	case "static":
		go func() {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			response, err := b.serveStatic(ctx, msg.Method, msg.URL, msg.Header)
			if err != nil {
				response.Status = http.StatusBadRequest
			}
			result, err := json.Marshal(StaticResult{ID: msg.ID, Response: response})
			if err == nil {
				send("staticResult", string(result))
			}
		}()
	case "sseOpen":
		end := func(err error) {
			send("eval", localJSEvent("end", msg.ID, err != nil))
		}
		if err := b.openSSE(ctx, msg.ID, msg.URL, msg.LastEventID, func(chunk []byte) {
			send("eval", localJSEvent("chunk", msg.ID, chunk))
		}, end); err != nil {
			end(err)
		}
	case "sseClose":
		b.closeSSE(msg.ID)
	}
}

// StaticResult is the reply to a native scheme request.
type StaticResult struct {
	ID       string   `json:"id"`
	Response Response `json:"response"`
}

func localJSEvent(kind, id string, data any) string {
	payload, err := json.Marshal([]any{kind, id, data})
	if err != nil {
		return ""
	}
	return "window.__dexLocalReceive?.(..." + string(payload) + ")"
}
