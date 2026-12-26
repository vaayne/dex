// Package inapp embeds Dex. The desktop CLI bridge and local OAuth use separate loopback listeners.
package inapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/apps/native/internal/bridge"
	"github.com/vaayne/dex/apps/web"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/host/sysops"
	"github.com/vaayne/dex/internal/pluginhost"
)

// Config selects the workspace data, version, and tool environment.
type Config struct {
	DataDir string
	Version string
	Mobile  bool
	// LabHome keeps the desktop CLI bridge but disables host environment capture.
	LabHome string
}

const oauthRelayTTL = 11 * time.Minute

// Runtime runs the workspace services. Call Close when the workspace is no longer in use.
type Runtime struct {
	app         *app.App
	mcpListener net.Listener
	mcpServer   *http.Server
	lifetime    context.Context
	stop        context.CancelFunc
	gate        sync.Mutex
	requests    sync.WaitGroup
	close       func() error

	oauthMu       sync.Mutex
	oauthAddr     string
	oauthServer   *http.Server
	oauthListener net.Listener
	oauthTimer    *time.Timer
}

// Start starts the services and embeds the API and web UI in the caller's process.
// The handler has no sign-in. Do not expose it to a network.
func Start(ctx context.Context, cfg Config) (*Runtime, error) {
	config := app.Config{
		RequireToken:   false,
		Token:          "",
		DataDir:        cfg.DataDir,
		Version:        cfg.Version,
		WebHandler:     web.Handler(),
		Logs:           sysops.NewLogBuffer(0),
		BuiltinPlugins: pluginhost.DefaultBuiltins(),
	}
	var listener net.Listener
	if cfg.Mobile {
		config.Home = cfg.DataDir
		config.ToolEnv = map[string]string{"HOME": cfg.DataDir, "TMPDIR": os.TempDir()}
	} else {
		if cfg.LabHome == "" {
			app.ApplyHostEnv(&config, os.Environ())
		} else {
			config.Home = cfg.LabHome
			config.FakeModel = true
			config.ToolEnv = map[string]string{
				"HOME": cfg.LabHome, "PATH": "/usr/bin:/bin", "TMPDIR": cfg.LabHome,
				"CODEX_HOME": cfg.LabHome + "/.codex", "CLAUDE_CONFIG_DIR": cfg.LabHome + "/.claude", "PI_CODING_AGENT_DIR": cfg.LabHome + "/.pi/agent",
			}
		}
		var err error
		listener, err = new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("listen for local CLI MCP: %w", err)
		}
		config.CLIMCPURL = "http://" + listener.Addr().String() + engine.CLIMCPPath
	}
	a, err := app.Start(ctx, config)
	if err != nil {
		if listener != nil {
			_ = listener.Close()
		}
		return nil, err
	}
	lifetime, stop := context.WithCancel(context.WithoutCancel(ctx))
	rt := &Runtime{app: a, mcpListener: listener, lifetime: lifetime, stop: stop}
	if listener != nil {
		rt.mcpServer = &http.Server{
			Addr:              listener.Addr().String(),
			ReadHeaderTimeout: 5 * time.Second,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The rest of the unauthenticated workspace API stays in process.
				if r.URL.EscapedPath() != engine.CLIMCPPath {
					http.NotFound(w, r)
					return
				}
				rt.serve(w, r)
			}),
		}
		go func() {
			if err := rt.mcpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("serve local CLI MCP", "err", err)
			}
		}()
	}
	rt.close = sync.OnceValue(rt.shutdown)
	return rt, nil
}

// Handler serves the local API and embedded web UI directly.
func (rt *Runtime) Handler() http.Handler { return http.HandlerFunc(rt.serve) }

func (rt *Runtime) serve(w http.ResponseWriter, r *http.Request) {
	rt.gate.Lock()
	if rt.lifetime.Err() != nil {
		rt.gate.Unlock()
		http.Error(w, "workspace is closed", http.StatusServiceUnavailable)
		return
	}
	rt.requests.Add(1)
	rt.gate.Unlock()
	defer rt.requests.Done()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(rt.lifetime, cancel) //nolint:contextcheck // Also cancel requests when the runtime closes.
	defer stop()
	if r.Method == http.MethodPost && r.Host == bridge.LocalHost && r.Header.Get("Origin") == "" && isMCPOAuthStartPath(r.URL.Path) {
		addr, err := rt.ensureOAuthRelay()
		if err != nil {
			http.Error(w, "could not start local OAuth relay", http.StatusInternalServerError)
			return
		}
		r = r.Clone(ctx)
		r.Host = addr
		r.Header.Set("Origin", "http://"+addr)
	} else {
		r = r.WithContext(ctx)
	}
	rt.app.Handler().ServeHTTP(w, r)
}

func isMCPOAuthStartPath(path string) bool {
	if rest, ok := strings.CutPrefix(path, "/api/bots/"); ok {
		id, tail, ok := strings.Cut(rest, "/")
		if !ok || id == "" {
			return false
		}
		path = "/api/" + tail
	}
	rest, ok := strings.CutPrefix(path, "/api/integrations/mcp/")
	if !ok {
		return false
	}
	name, action, ok := strings.Cut(rest, "/")
	return ok && name != "" && action == "oauth"
}

func (rt *Runtime) ensureOAuthRelay() (string, error) {
	rt.oauthMu.Lock()
	defer rt.oauthMu.Unlock()
	if err := rt.lifetime.Err(); err != nil {
		return "", err
	}
	if rt.oauthServer == nil {
		listener, err := new(net.ListenConfig).Listen(rt.lifetime, "tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		srv := &http.Server{
			Addr:              listener.Addr().String(),
			ReadHeaderTimeout: 5 * time.Second,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.EscapedPath()
				if r.Method != http.MethodGet || (path != "/mcp/oauth/start" && path != "/mcp/oauth/callback") {
					http.NotFound(w, r)
					return
				}
				rt.oauthMu.Lock()
				if rt.oauthListener == listener {
					rt.touchOAuthRelayLocked()
				}
				rt.oauthMu.Unlock()
				rt.serve(w, r)
			}),
		}
		rt.oauthAddr, rt.oauthServer, rt.oauthListener = srv.Addr, srv, listener
		go func() {
			if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("serve local OAuth relay", "err", err)
			}
		}()
	}
	rt.touchOAuthRelayLocked()
	return rt.oauthAddr, nil
}

func (rt *Runtime) touchOAuthRelayLocked() {
	if rt.oauthTimer != nil {
		rt.oauthTimer.Stop()
	}
	// A timer that already fired must not close a relay that just received a request.
	var timer *time.Timer
	timer = time.AfterFunc(oauthRelayTTL, func() {
		rt.oauthMu.Lock()
		defer rt.oauthMu.Unlock()
		if rt.oauthTimer == timer {
			rt.stopOAuthRelayLocked()
		}
	})
	rt.oauthTimer = timer
}

// OAuthOrigin returns the active local OAuth relay origin, if any.
func (rt *Runtime) OAuthOrigin() string {
	rt.oauthMu.Lock()
	defer rt.oauthMu.Unlock()
	if rt.oauthAddr == "" {
		return ""
	}
	return "http://" + rt.oauthAddr
}

func (rt *Runtime) stopOAuthRelay() {
	rt.oauthMu.Lock()
	defer rt.oauthMu.Unlock()
	rt.stopOAuthRelayLocked()
}

func (rt *Runtime) stopOAuthRelayLocked() {
	if rt.oauthServer == nil {
		return
	}
	rt.oauthTimer.Stop()
	_ = rt.oauthServer.Close()
	// Close the socket even if Serve has not started yet.
	_ = rt.oauthListener.Close()
	rt.oauthAddr, rt.oauthServer, rt.oauthListener, rt.oauthTimer = "", nil, nil, nil
}

func (rt *Runtime) shutdown() error {
	rt.gate.Lock()
	rt.stop()
	rt.gate.Unlock()
	rt.stopOAuthRelay()
	// CLI tools use the grant context instead of the HTTP request context.
	rt.app.Cancel()
	var err error
	if rt.mcpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = rt.mcpServer.Shutdown(ctx)
		cancel()
		// Close also covers a shutdown that raced the Serve goroutine's start.
		_ = rt.mcpListener.Close()
		if err != nil {
			err = errors.Join(err, rt.mcpServer.Close())
		}
	}
	rt.requests.Wait()
	return errors.Join(err, rt.app.Close())
}

// Close stops the services and releases the workspace data.
func (rt *Runtime) Close() error { return rt.close() }
