package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/vaayne/dex/harness/env"
)

type programPipe struct {
	*io.PipeReader
	child *Process
	ctx   context.Context
}

func (p *programPipe) Close() error {
	_ = p.PipeReader.Close()
	return p.child.Close()
}
func (p *programPipe) Write(b []byte) (int, error) {
	if err := p.child.Write(p.ctx, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// HTTPTransport sends requests from the daemon machine. Hosts must authorize
// this capability and configure redirect policy on their http.Client.
type HTTPTransport struct{ conn *Connection }

func (t *HTTPTransport) Close() error { return t.conn.Close() }

func (e *Environment) OpenHTTP(ctx context.Context, variables map[string]string) (*HTTPTransport, error) {
	exe, _ := e.conn.info["exe"].(string)
	if exe == "" || !e.conn.supports("process") {
		return nil, env.NewFileError(env.FileErrorNotSupported, "daemon cannot launch pi-env http", "", nil)
	}
	c, err := Connect(ctx, func(ctx context.Context, token string) (io.ReadWriteCloser, error) {
		reader, writer := io.Pipe()
		child, err := e.OpenProcess(ctx, ProcessOptions{Argv: []string{exe, "http", "--token", token}, Env: variables, OnOutput: func(r Reply) {
			if r.Fields["stream"] != "stderr" {
				_, _ = writer.Write(r.Payload)
			}
		}})
		if err != nil {
			_ = reader.Close()
			_ = writer.Close()
			return nil, err
		}
		go func() { _, err := child.Wait(); _ = writer.CloseWithError(err) }()
		return &programPipe{reader, child, ctx}, nil
	})
	if err != nil {
		return nil, err
	}
	return &HTTPTransport{c}, nil
}

type responseBody struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (b *responseBody) Close() error { b.cancel(); return b.PipeReader.Close() }

func (t *HTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var payload []byte
	if req.Body != nil {
		defer req.Body.Close()
		const limit = maxFrame - 64*1024
		b, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
		if err != nil {
			return nil, err
		}
		if len(b) > limit {
			return nil, errors.New("pi-env HTTP request body too large")
		}
		payload = b
	}
	headers := [][2]string{}
	for k, values := range req.Header {
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Transfer-Encoding") {
			continue
		}
		for _, v := range values {
			headers = append(headers, [2]string{k, v})
		}
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	ctx, cancel := context.WithCancel(req.Context())
	reader, writer := io.Pipe()
	body := &responseBody{reader, cancel}
	unblock := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
	ready := make(chan *http.Response, 1)
	done := make(chan error, 1)
	go func() {
		defer unblock()
		defer cancel()
		var head bool
		var credit int
		var grants sync.WaitGroup
		_, err := t.conn.Request(ctx, "http", Object{"url": req.URL.String(), "method": method, "headers": headers}, payload, func(r Reply) {
			switch r.Fields["kind"] {
			case "head":
				status, _ := r.Fields["status"].(float64)
				if head || status < 200 || status > 599 {
					cancel()
					return
				}
				head = true
				h := http.Header{}
				pairs, _ := r.Fields["headers"].([]any)
				for _, pair := range pairs {
					if p, ok := pair.([]any); ok && len(p) == 2 {
						h.Add(fmt.Sprint(p[0]), fmt.Sprint(p[1]))
					}
				}
				length, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
				if err != nil {
					length = -1
				}
				ready <- &http.Response{Request: req, StatusCode: int(status), Status: fmt.Sprintf("%d %s", int(status), http.StatusText(int(status))), Header: h, Body: body, ContentLength: length}
			case "body":
				if !head {
					cancel()
					return
				}
				n, err := writer.Write(r.Payload)
				if err != nil {
					cancel()
					return
				}
				credit += n
				if credit >= 256<<10 {
					grant := Object{"target": r.RequestID, "bytes": credit}
					credit = 0
					grants.Go(func() { _, _ = t.conn.Request(ctx, "httpCredit", grant, nil, nil) })
				}
			}
		})
		if !head {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			done <- err
		}
		_ = writer.CloseWithError(err)
		cancel()
		grants.Wait()
	}()
	select {
	case response := <-ready:
		return response, nil
	case err := <-done:
		_ = body.Close()
		return nil, err
	}
}
