// Package inapp embeds Dex. Only the desktop ACP bridge uses a network listener.
package inapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/recally-io/dex/apps/web"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/host/sysops"
	"github.com/recally-io/dex/plugins/builtin"
)

// Config selects the workspace data, version, and tool environment.
type Config struct {
	DataDir string
	Version string
	Mobile  bool
}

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
		BuiltinPlugins: builtin.Packages(),
	}
	var listener net.Listener
	if cfg.Mobile {
		config.Home = cfg.DataDir
		config.ToolEnv = map[string]string{"HOME": cfg.DataDir, "TMPDIR": os.TempDir()}
	} else {
		app.ApplyHostEnv(&config, os.Environ())
		var err error
		listener, err = new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("listen for local ACP MCP: %w", err)
		}
		config.AcpMCPURL = "http://" + listener.Addr().String() + engine.AcpMCPPath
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
				if r.URL.EscapedPath() != engine.AcpMCPPath {
					http.NotFound(w, r)
					return
				}
				rt.serve(w, r)
			}),
		}
		go func() {
			if err := rt.mcpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("serve local ACP MCP", "err", err)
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
	rt.app.Handler().ServeHTTP(w, r.WithContext(ctx))
}

func (rt *Runtime) shutdown() error {
	rt.gate.Lock()
	rt.stop()
	rt.gate.Unlock()
	// ACP tools use the grant context instead of the HTTP request context.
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
