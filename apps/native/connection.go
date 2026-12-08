package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/recally-io/dex/apps/native/internal/inapp"
)

const macDefaultOrigin = "http://127.0.0.1:8787"

// The lock also lets root cleanup wait for a startup that has not yet posted
// its result to the UI. All other starts and stops run off the UI goroutine.
type localWorkspace struct {
	mu      sync.Mutex
	runtime *inapp.Runtime
	dataDir string
}

func (w *localWorkspace) start(ctx context.Context, appDir, version string, mac bool) (*inapp.Runtime, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.runtime != nil {
		return w.runtime, nil
	}
	dir, err := localDataDir(appDir, mac)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	runtime, err := inapp.Start(ctx, inapp.Config{DataDir: dir, Version: version, Mobile: !mac})
	if err != nil {
		return nil, err
	}
	w.runtime = runtime
	w.dataDir = dir
	return runtime, nil
}

func localDataDir(appDir string, mac bool) (string, error) {
	if mac {
		if dir := os.Getenv("DEX_DATA_DIR"); dir != "" {
			return dir, nil
		}
	}
	if appDir == "" {
		return "", errors.New("app data directory is not available")
	}
	return filepath.Join(appDir, "dex"), nil
}

func (w *localWorkspace) oauthOrigin() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runtime == nil {
		return ""
	}
	return w.runtime.OAuthOrigin()
}

func (w *localWorkspace) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runtime == nil {
		return nil
	}
	runtime := w.runtime
	w.runtime = nil
	w.dataDir = ""
	return runtime.Close()
}

var errDexAuthRequired = errors.New("remote Dex authentication is required")

type probeResult struct {
	authRequired bool
	err          error
}

func probeDex(ctx context.Context, origin string, mac bool, transport http.RoundTripper) probeResult {
	client := workspaceClient{origin: origin, transport: transport}
	status, err := healthStatus(ctx, &client)
	if err != nil {
		return probeResult{err: err}
	}
	switch status {
	case http.StatusUnauthorized:
		return probeResult{authRequired: true}
	case http.StatusOK:
		u, err := url.Parse(origin)
		if err == nil && mac && u.Hostname() == "127.0.0.1" {
			return probeResult{}
		}
		return probeResult{err: errDexAuthRequired}
	default:
		return probeResult{err: healthStatusError(status)}
	}
}

func healthStatus(ctx context.Context, client *workspaceClient) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, workspaceRequestTimeout)
	defer cancel()
	req, err := client.request(ctx, http.MethodGet, "/api/health", nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.send(req, false)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

func healthStatusError(status int) error {
	return fmt.Errorf("health check for Dex returned HTTP %d", status)
}

func probeErrorSummary(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "connection timed out"
	}
	if ue, ok := errors.AsType[*url.Error](err); ok && ue.Err != nil {
		err = ue.Err
	}
	return strings.TrimSpace(err.Error())
}
