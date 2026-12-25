package runner

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

type tunnelIdentity struct {
	Key    key.NodePrivate
	PSK    tailcat.PresharedKey
	Region *tailcfg.DERPRegion
}

type tunnel struct {
	mu     sync.Mutex
	server *tailcat.Server
	http   *http.Server
	closed bool
}

type tunnelPeer struct{}

func (rt *Runners) UsesTailcat(ctx context.Context, id string) (bool, error) {
	row, err := rt.q.GetRunner(ctx, id)
	if err != nil {
		return false, err
	}
	if row.Kind != string(KindRunner) {
		return false, ErrRunnerCredential
	}
	cfg, err := machineConfig(row.Config)
	return cfg == tailcatConfig, err
}

// StartTailcat restores the listener at startup. Only explicit enrollment can create an identity.
func (rt *Runners) StartTailcat(ctx context.Context, routes http.Handler, create bool) (string, error) {
	t := &rt.tunnel
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return "", http.ErrServerClosed
	}
	// Upstream can print the PSK when it encodes an address in debug mode.
	if os.Getenv("TS_DEBUG_ADDR") != "" {
		return "", errors.New("disable Tailcat address debugging")
	}
	if t.server != nil {
		return string(t.server.TailcatAddr()), nil
	}
	raw, err := rt.q.TailcatIdentity(ctx)
	var id tunnelIdentity
	fresh := errors.Is(err, sql.ErrNoRows)
	switch {
	case fresh:
		if !create {
			return "", nil
		}
		id.Key = key.NewNode()
		id.PSK = tailcat.NewPresharedKey()
	case err != nil:
		return "", err
	case json.Unmarshal([]byte(raw), &id) != nil || id.Key.IsZero() || id.PSK.IsZero() || id.Region == nil:
		return "", errors.New("invalid Tailcat identity")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	s := &tailcat.Server{Key: id.Key, PresharedKey: id.PSK, Region: id.Region, Logf: func(string, ...any) {}}
	ln, err := s.Listen(ctx, "tcp", ":80")
	if err != nil {
		_ = s.Close()
		return "", errors.New("cannot start Tailcat listener. Check DERP connectivity")
	}
	addr := s.TailcatAddr()
	if fresh {
		ci, err := tailcat.ParseAddr(addr)
		if err != nil || len(ci.Region) != 1 {
			_ = s.Close()
			return "", errors.New("missing Tailcat relay")
		}
		id.Region = ci.Region[0]
		data, err := json.Marshal(id)
		if err == nil {
			err = rt.q.SaveTailcatIdentity(ctx, string(data))
		}
		if err != nil {
			_ = s.Close()
			return "", err
		}
	}
	srv := &http.Server{Handler: routes, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		k, _ := s.PeerKey(c.RemoteAddr())
		return context.WithValue(ctx, tunnelPeer{}, k)
	}}
	t.server = s
	t.http = srv
	go func() { _ = srv.Serve(ln) }()
	return string(addr), nil
}

func (t *tunnel) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.server != nil {
		_ = t.http.Close()
		_ = t.server.Close()
	}
}

func (rt *Runners) TailcatPath(id string) string {
	rt.mu.Lock()
	peer := rt.sessions[id].peer
	rt.mu.Unlock()
	if peer.IsZero() {
		return ""
	}
	t := &rt.tunnel
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed && t.server != nil {
		if p := t.server.Status().Peer[peer]; p != nil {
			if p.CurAddr != "" {
				return "direct"
			}
			if p.Relay != "" {
				return "derp"
			}
		}
	}
	return ""
}
