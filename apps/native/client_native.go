//go:build !js

package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"uuid"

	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/bot"
)

func localRequestOrigin() string {
	return "https://" + bridge.LocalHost
}

func sendLocalWorkspace(req *http.Request, handler http.Handler, stream bool) (*http.Response, error) {
	if stream {
		return localWorkspaceStream(req, handler, false)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w.Result(), nil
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
