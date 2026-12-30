package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"uuid"

	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/bot"
)

const (
	workspaceProbeTimeout    = 4 * time.Second
	workspaceRequestTimeout  = 10 * time.Second
	workspaceTransferTimeout = 2 * time.Minute
)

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
		origin = "https://" + bridge.LocalHost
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
		if stream {
			return localWorkspaceStream(req, a.local, false)
		}
		w := httptest.NewRecorder()
		a.local.ServeHTTP(w, req)
		return w.Result(), nil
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

func (a *workspaceClient) ListBots(ctx context.Context) ([]api.Bot, error) {
	var out api.ListBots200JSONResponse
	err := a.doJSON(ctx, http.MethodGet, "/api/bots", nil, &out)
	return out.Bots, err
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
		resp, err = localWorkspaceStream(req, a.local, true)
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
		data, err := io.ReadAll(io.LimitReader(resp.Body, bot.AvatarMaxSize+1))
		if err != nil {
			return nil, "", err
		}
		if _, err := bot.AvatarImageType(data); err != nil {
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

func (a *workspaceClient) GetBoardAttention(ctx context.Context) (*api.BoardAttention, error) {
	out := new(api.BoardAttention)
	path := "/api/board/attention"
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		path += "?mainPreviews=true"
	}
	return out, a.doJSON(ctx, http.MethodGet, path, nil, out)
}

func (a *workspaceClient) ListHeldEvents(ctx context.Context) (*api.ListHeldEvents200JSONResponse, error) {
	out := new(api.ListHeldEvents200JSONResponse)
	return out, a.doJSON(ctx, http.MethodGet, "/api/events/held", nil, out)
}

func (a *workspaceClient) GetMainSession(ctx context.Context, botID string) (api.Session, error) {
	var out api.Session
	err := a.doJSON(ctx, http.MethodGet, botPath(botID)+"/sessions/main", nil, &out)
	return out, err
}

func (a *workspaceClient) SendMessage(ctx context.Context, botID string, id int64, input api.MessageInput) error {
	return a.doJSON(ctx, http.MethodPost, sessionPath(botID, id)+"/messages", input, nil)
}

func (a *workspaceClient) AbortSession(ctx context.Context, botID string, id int64, runTarget string) error {
	return a.doJSON(ctx, http.MethodPost, sessionPath(botID, id)+"/abort?runTarget="+url.QueryEscape(runTarget), nil, nil)
}

func validArtifactName(name string) bool {
	return strings.TrimSpace(name) != "" && name != "." && name != ".." && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\") && !strings.ContainsFunc(name, unicode.IsControl)
}

// validArtifactVersion accepts a canonical Artifact ID and a Version number.
func validArtifactVersion(id string, version int) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id && version > 0
}

// DownloadArtifact downloads the bytes of one fixed Version, or, with an empty artifactID, of the
// old link of an upgraded file name. It returns the bytes, the type, and the file name.
func (a *workspaceClient) DownloadArtifact(ctx context.Context, botID, artifactID string, version int, legacyName string) ([]byte, string, string, error) {
	return a.DownloadArtifactLimited(ctx, botID, artifactID, version, legacyName, artifact.MaxSize)
}

// DownloadArtifactLimited rejects redirects, partial responses, and any bytes beyond maxBytes.
func (a *workspaceClient) DownloadArtifactLimited(ctx context.Context, botID, artifactID string, version int, legacyName string, maxBytes int64) ([]byte, string, string, error) {
	if maxBytes <= 0 || maxBytes > artifact.MaxSize {
		return nil, "", "", errors.New("invalid Artifact download limit")
	}
	var path string
	switch {
	case artifactID != "" && validArtifactVersion(artifactID, version):
		path = artifact.VersionURL(artifactID, version)
	case artifactID == "" && notificationSegment(botID) && validArtifactName(legacyName):
		path = botPath(botID) + "/artifacts/" + url.PathEscape(legacyName)
	default:
		return nil, "", "", artifact.ErrInvalidName
	}
	ctx, cancel := context.WithTimeout(ctx, workspaceTransferTimeout)
	defer cancel()
	req, err := a.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, "", "", err
	}
	var resp *http.Response
	if a.local != nil {
		resp, err = localWorkspaceStream(req, a.local, true)
	} else {
		resp, err = a.send(req, false)
	}
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	if err := workspaceStatusError(resp); err != nil {
		return nil, "", "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", "", fmt.Errorf("unexpected HTTP %d for Artifact download", resp.StatusCode)
	}
	// The in-process stream supplies headers directly rather than through net/http's parser.
	length, _ := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	if max(resp.ContentLength, length) > maxBytes {
		return nil, "", "", webview.ErrArtifactTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", "", webview.ErrArtifactTooLarge
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	name := params["filename"]
	if !validArtifactName(name) {
		name = cmp.Or(legacyName, "artifact")
	}
	return data, contentType, name, nil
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

// Closing the reader interrupts a blocked Flush, so workspace shutdown can
// wait for ServeHTTP without waiting for the panel to read the stream.
func localWorkspaceStream(req *http.Request, handler http.Handler, direct bool) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	r, pipe := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = r.CloseWithError(ctx.Err()) })
	headers := make(chan *http.Response, 1)
	w := &workspaceStreamWriter{header: make(http.Header), pipe: pipe, headers: headers, direct: direct}
	go func() {
		defer pipe.Close()
		handler.ServeHTTP(w, req.WithContext(ctx))
		w.Flush()
	}()
	select {
	case resp := <-headers:
		resp.Body = workspaceStreamBody{PipeReader: r, cleanup: func() { cancel(); stop() }}
		return resp, nil
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}

type workspaceStreamBody struct {
	*io.PipeReader
	cleanup func()
}

func (b workspaceStreamBody) Close() error {
	b.cleanup()
	return b.PipeReader.Close()
}

type workspaceStreamWriter struct {
	header  http.Header
	pipe    *io.PipeWriter
	headers chan *http.Response
	sent    bool
	direct  bool
	body    bytes.Buffer
}

func (w *workspaceStreamWriter) Header() http.Header { return w.header }

func (w *workspaceStreamWriter) WriteHeader(status int) {
	if !w.sent {
		w.sent = true
		w.headers <- &http.Response{StatusCode: status, Header: w.header.Clone()}
	}
}

func (w *workspaceStreamWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.direct {
		return w.pipe.Write(p)
	}
	return w.body.Write(p)
}

func (w *workspaceStreamWriter) Flush() { _ = w.FlushError() }

func (w *workspaceStreamWriter) FlushError() error {
	w.WriteHeader(http.StatusOK)
	_, err := w.body.WriteTo(w.pipe)
	return err
}
