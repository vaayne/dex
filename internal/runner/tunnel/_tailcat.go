// Package tunnel supplies the optional transport for the Runner experiment.
package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tailscale/tailcat"
)

const Enabled = true

func quiet(string, ...any) {}

func Listen(ctx context.Context, path string, handler http.Handler) (func(), error) {
	server := &tailcat.Server{Logf: quiet}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ln, err := server.Listen(startup, "tcp", ":80")
	if err != nil {
		_ = server.Close()
		return nil, errors.New("Tailcat startup failed")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		_ = server.Close()
		return nil, err
	}
	_, err = io.WriteString(f, string(server.TailcatAddr()))
	if err = errors.Join(err, f.Close()); err != nil {
		_ = server.Close()
		_ = os.Remove(path)
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("POST /machine/{id}/pair", handler)
	mux.Handle("GET /machine/{id}/connect", handler)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close(); _ = server.Close(); _ = os.Remove(path) }, nil
}

func Client(ctx context.Context, state string) (*http.Client, func(), error) {
	root, err := os.OpenRoot(state)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := root.Open("tailcat")
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, nil, errors.New("Tailcat requires a private address file")
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 {
		return nil, nil, errors.New("cannot read Tailcat address")
	}
	addr := tailcat.Addr(strings.TrimSpace(string(data)))
	if _, err := tailcat.ParseAddr(addr); err != nil {
		return nil, nil, errors.New("invalid Tailcat address")
	}
	c := tailcat.NewClient(addr)
	c.Logf = quiet
	// The HTTP transport detaches request cancellation from its dial context.
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		conn, err := c.DialTCPPort(ctx, 80)
		if err != nil {
			return nil, errors.New("Tailcat connection failed")
		}
		return conn, nil
	}}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, func() { tr.CloseIdleConnections(); _ = c.Close() }, nil
}
