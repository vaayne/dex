//go:build !js

package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"
)

func apiOrigin() string {
	return cmp.Or(strings.TrimSpace(os.Getenv("DEX_API_URL")), "http://127.0.0.1:19587")
}

func loadTimingsSummary() string { return "" }

func (c *apiClient) streamSSE(ctx context.Context, path string, onEvent func(event string, data []byte)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New(resp.Status)
	}
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if ct != "text/event-stream" {
		return errors.New("expected text/event-stream")
	}

	reader := bufio.NewReader(resp.Body)
	var eventName string
	var buf []byte
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if len(buf) > 0 {
				onEvent(eventName, buf[:len(buf)-1])
			}
			eventName, buf = "", nil
			continue
		}
		field, val, _ := strings.Cut(line, ":")
		val = strings.TrimPrefix(val, " ")
		switch field {
		case "event":
			eventName = val
		case "data":
			buf = append(append(buf, val...), '\n')
		}
	}
}

func (c *apiClient) StreamTranscript(ctx context.Context, botID string, sessionID int64, onEvent func(kind string, raw []byte), onError func(error)) {
	go func() {
		delay := time.Second
		for ctx.Err() == nil {
			err := c.streamSSE(ctx, sessionAPIPath(botID, sessionID)+"/events", func(kind string, raw []byte) {
				delay = time.Second
				onEvent(kind, raw)
			})
			if ctx.Err() != nil {
				return
			}
			if onError != nil && err != nil {
				onError(err)
			}
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			delay = min(10*time.Second, delay*2)
		}
	}()
}

func (c *apiClient) StreamChanges(ctx context.Context, onReady func(), onInvalidate func()) {
	go func() {
		delay := time.Second
		for ctx.Err() == nil {
			err := c.streamSSE(ctx, "/api/events/stream", func(kind string, _ []byte) {
				delay = time.Second
				switch kind {
				case "ready":
					onReady()
				case "invalidate":
					onInvalidate()
				}
			})
			if ctx.Err() != nil {
				return
			}
			_ = err
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			delay = min(10*time.Second, delay*2)
		}
	}()
}
