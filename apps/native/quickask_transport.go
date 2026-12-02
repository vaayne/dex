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
	"net/http/httptest"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
)

const quickAskRequestTimeout = 4 * time.Second

var quickAskClient = http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

var errQuickAskRunChanged = errors.New("the run target changed")

type quickAskAPI struct {
	origin string
	local  http.Handler
}

func (a quickAskAPI) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.origin+path, body)
	if err == nil && a.local != nil {
		req.Host = "local.dex.internal"
		req.RequestURI = req.URL.RequestURI()
	}
	return req, err
}

func quickAskStatusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized:
		return errDexAuthRequired
	default:
		return fmt.Errorf("unexpected HTTP status %d", status)
	}
}

func (a quickAskAPI) json(ctx context.Context, method, path string, input *api.MessageInput, output any) error {
	ctx, cancel := context.WithTimeout(ctx, quickAskRequestTimeout)
	defer cancel()
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := a.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var response *http.Response
	if a.local != nil {
		w := httptest.NewRecorder()
		a.local.ServeHTTP(w, req)
		response = w.Result()
	} else {
		response, err = quickAskClient.Do(req)
		if err != nil {
			return err
		}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusConflict && method == http.MethodPost && input == nil {
		return errQuickAskRunChanged
	}
	if err := quickAskStatusError(response.StatusCode); err != nil {
		return err
	}
	if output == nil {
		_, err := io.Copy(io.Discard, response.Body)
		return err
	}
	return json.UnmarshalRead(response.Body, output)
}

func (a quickAskAPI) events(ctx context.Context, path string, receive func(engine.Event)) error {
	req, err := a.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	var response *http.Response
	if a.local != nil {
		response, err = localQuickAskStream(req, a.local)
	} else {
		response, err = quickAskClient.Do(req)
	}
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if err := quickAskStatusError(response.StatusCode); err != nil {
		return err
	}
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if contentType != "text/event-stream" {
		return errors.New("expected an event stream")
	}
	return readQuickAskEvents(response.Body, receive)
}

func readQuickAskEvents(body io.Reader, receive func(engine.Event)) error {
	reader := bufio.NewReader(body)
	var data strings.Builder
	seenSnapshot := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(value, " "))
		} else if line == "" && data.Len() > 0 {
			var e engine.Event
			if err := json.Unmarshal([]byte(data.String()), &e); err != nil {
				return err
			}
			data.Reset()
			if e.Type == "snapshot" {
				seenSnapshot = true
			}
			if !seenSnapshot {
				return errors.New("event arrived before snapshot")
			}
			receive(e)
		}
	}
}

// Closing the reader interrupts a blocked Flush, so workspace shutdown can
// wait for ServeHTTP without waiting for the panel to read the stream.
func localQuickAskStream(req *http.Request, handler http.Handler) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	r, pipe := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = r.CloseWithError(ctx.Err()) })
	headers := make(chan *http.Response, 1)
	w := &quickAskStreamWriter{header: make(http.Header), pipe: pipe, headers: headers}
	go func() {
		defer pipe.Close()
		handler.ServeHTTP(w, req.WithContext(ctx))
		w.Flush()
	}()
	select {
	case resp := <-headers:
		resp.Body = quickAskStreamBody{PipeReader: r, cleanup: func() { cancel(); stop() }}
		return resp, nil
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}

type quickAskStreamBody struct {
	*io.PipeReader
	cleanup func()
}

func (b quickAskStreamBody) Close() error {
	b.cleanup()
	return b.PipeReader.Close()
}

type quickAskStreamWriter struct {
	header  http.Header
	pipe    *io.PipeWriter
	headers chan *http.Response
	sent    bool
	body    bytes.Buffer
}

func (w *quickAskStreamWriter) Header() http.Header { return w.header }

func (w *quickAskStreamWriter) WriteHeader(status int) {
	if !w.sent {
		w.sent = true
		w.headers <- &http.Response{StatusCode: status, Header: w.header.Clone()}
	}
}

func (w *quickAskStreamWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

func (w *quickAskStreamWriter) Flush() { _ = w.FlushError() }

func (w *quickAskStreamWriter) FlushError() error {
	w.WriteHeader(http.StatusOK)
	_, err := w.body.WriteTo(w.pipe)
	return err
}
