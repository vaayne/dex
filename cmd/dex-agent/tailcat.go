package main

import (
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"

	"time"

	"github.com/tailscale/tailcat"
)

// The reserved name cannot resolve if a caller forgets the tunnel transport.
func (d device) endpoint(action string, tail ...string) (string, error) {
	if d.Tailcat == "" {
		return endpoint(d.Origin, d.RunnerID, action, tail...)
	}
	if d.Origin != "" {
		return "", errors.New("select only one machine transport")
	}
	return machineURL(&url.URL{Scheme: "http", Host: "tailcat.invalid"}, d.RunnerID, action, tail...)
}

type machineLink struct {
	client *http.Client
	tunnel *tailcat.Client
	bridge *http.Server
}

func (d device) link() (*machineLink, error) {
	if d.Tailcat == "" {
		return &machineLink{}, nil
	}
	a := tailcat.Addr(d.Tailcat)
	info, err := tailcat.ParseAddr(a)
	if err != nil || info.PresharedKey.IsZero() || len(info.Region) != 1 {
		return nil, errors.New("invalid Tailcat enrollment address")
	}
	if d.NodeKey == nil || d.NodeKey.IsZero() {
		return nil, errors.New("missing Tailcat node key")
	}
	// Reuse one peer identity across fresh handshakes so Dex can retire old connections.
	c := tailcat.NewClient(a)
	c.Key = *d.NodeKey
	c.Logf = func(string, ...any) {}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		if addr != "tailcat.invalid:80" {
			return nil, errors.New("invalid tunnel destination")
		}
		conn, err := c.DialTCPPort(ctx, 80)
		if err != nil {
			return nil, errors.New("cannot connect through Tailcat. Check DERP reachability")
		}
		return conn, nil
	}}
	return &machineLink{tunnel: c, client: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (l *machineLink) close(parent context.Context) {
	if l.bridge != nil {
		_ = l.bridge.Close()
	}
	if l.tunnel != nil {
		l.client.CloseIdleConnections()
		// Once connected, allow the in-process TCP stack to deliver the final FIN.
		if l.bridge != nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 500*time.Millisecond)
			_ = l.tunnel.DrainTCP(ctx)
			cancel()
		}
		_ = l.tunnel.Close()
	}
}

// CLI processes have no machine credentials. Forward only this Runner's MCP
// endpoint and let Dex verify the original turn token.
func (l *machineLink) mcp(ctx context.Context, target string) (string, error) {
	if l.tunnel == nil {
		return target, nil
	}
	u, err := url.Parse(target)
	if err != nil {
		return "", err
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != u.Path || r.Header.Get("Origin") != "" {
			http.NotFound(w, r)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target, r.Body)
		if err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		for _, name := range []string{"Authorization", "Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Mcp-Method", "Mcp-Name"} {
			req.Header[name] = r.Header.Values(name)
		}
		res, err := l.client.Do(req)
		if err != nil {
			http.Error(w, "Tailcat unavailable", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		maps.Copy(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	})}
	l.bridge = srv
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String() + u.Path, nil
}
