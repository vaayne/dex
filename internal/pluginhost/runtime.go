package pluginhost

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	jsonv1 "encoding/json" //nolint:depguard // PiG uses the original RawMessage type at its VM boundary.
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/codemode"
	"github.com/recally-io/dex/internal/vmbudget"
)

const (
	// The package runs as a script. A top-level return must not replace the host's result.
	loadPackageScript = `;(0, eval)(load("pluginScript"));` + "\n"
	checkHandlers     = `const p = globalThis.dexPlugin; const t = p?.tools; const h = p?.hooks;
const names = (o) => o !== null && typeof o === "object" ? Object.keys(o).filter((k) => typeof o[k] === "function") : [];
return { webhook: typeof p?.webhook === "function", poll: typeof p?.poll === "function", tools: names(t), hooks: names(h) };`
	callWebhook = `return await globalThis.dexPlugin.webhook(load("request"));`
	callPoll    = `return await globalThis.dexPlugin.poll(load("request"));`

	webhookTimeout = time.Second
	// A poll page includes its upstream requests.
	pollTimeout = 30 * time.Second
)

// errAborted means that the call context ended or the host stopped during the call.
var errAborted = errors.New("JavaScript execution failed (aborted)")

type fetchFunc func(ctx context.Context, origins []string, a fetchRequest) (fetchResponse, error)

func newSandbox(dataDir string, fetch fetchFunc) (*codemode.Sandbox, error) {
	opts := vmbudget.Options(dataDir)
	opts.TimeoutMs = float64(webhookTimeout.Milliseconds())
	opts.Globals = globals(fetch)
	return codemode.NewSandbox(opts)
}

type callContextKey struct{}

// callInfo limits the host functions of one call. A nil origins list means no network access.
type callInfo struct {
	plugin  string
	secrets []string
	origins []string
}

func globals(fetch fetchFunc) []codemode.Tool {
	var mu sync.Mutex
	var lastLog time.Time
	allowLog := func() bool {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(lastLog) < 250*time.Millisecond {
			return false
		}
		lastLog = time.Now()
		return true
	}
	return []codemode.Tool{
		global("dex.hmacSha256", func(_ context.Context, a struct {
			Key    *string
			Base64 string
		}) (string, error) {
			if a.Key == nil {
				return "", errors.New("key is required")
			}
			data, err := decodeBase64(a.Base64, maxBody)
			if err != nil {
				return "", err
			}
			mac := hmac.New(sha256.New, []byte(*a.Key))
			_, _ = mac.Write(data)
			return hex.EncodeToString(mac.Sum(nil)), nil
		}),
		global("dex.sha256", func(_ context.Context, a struct{ Base64 string }) (string, error) {
			data, err := decodeBase64(a.Base64, maxBody)
			if err != nil {
				return "", err
			}
			digest := sha256.Sum256(data)
			return hex.EncodeToString(digest[:]), nil
		}),
		global("dex.timingSafeEqual", func(_ context.Context, a struct{ A, B *string }) (bool, error) {
			if a.A == nil || a.B == nil {
				return false, errors.New("a and b are required")
			}
			return subtle.ConstantTimeCompare([]byte(*a.A), []byte(*a.B)) == 1, nil
		}),
		global("dex.log", func(ctx context.Context, a struct{ Message string }) (bool, error) {
			info, ok := ctx.Value(callContextKey{}).(callInfo)
			if !ok || len(a.Message) > 512 || !allowLog() {
				return false, nil
			}
			for _, secret := range info.secrets {
				if secret != "" {
					a.Message = strings.ReplaceAll(a.Message, secret, "[secret]")
				}
			}
			slog.InfoContext(ctx, "plugin log", "plugin", info.plugin, "message", a.Message)
			return true, nil
		}),
		global("dex.fetch", func(ctx context.Context, a fetchRequest) (fetchResponse, error) {
			info, _ := ctx.Value(callContextKey{}).(callInfo)
			return fetch(ctx, info.origins, a)
		}),
	}
}

func global[A, R any](name string, f func(context.Context, A) (R, error)) codemode.Tool {
	return codemode.Tool{Name: name, Execute: func(ctx context.Context, raw jsonv1.RawMessage) (jsonv1.RawMessage, error) {
		var args *A
		if err := json.Unmarshal(raw, &args, json.RejectUnknownMembers(true), json.MatchCaseInsensitiveNames(true)); err != nil || args == nil {
			return nil, errors.New("expected one argument object")
		}
		value, err := f(ctx, *args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(value)
	}}
}

func (s *Service) execute(ctx context.Context, script []byte, invocation string, input []byte, timeout time.Duration) (jsonv1.RawMessage, error) {
	if !vmbudget.Available() {
		return nil, vmbudget.ErrFull
	}
	program, err := json.Marshal(string(script))
	if err != nil {
		return nil, err
	}
	result, err := s.sandbox.Execute(ctx, loadPackageScript+invocation, codemode.ExecuteOptions{
		TimeoutMs: float64(timeout.Milliseconds()),
		Store:     map[string]jsonv1.RawMessage{"pluginScript": program, "request": input},
	})
	if err != nil {
		return nil, err
	}
	if result.OK {
		return result.Value, nil
	}
	if result.Error.Kind == codemode.ErrorSandbox && result.Error.Message == vmbudget.ErrFull.Error() {
		return nil, vmbudget.ErrFull
	}
	if result.Error.Kind == codemode.ErrorAborted {
		return nil, errAborted
	}
	// A script error can contain a request or a secret. Keep only the runtime class.
	return nil, fmt.Errorf("JavaScript execution failed (%s)", result.Error.Kind)
}

func callContext(ctx context.Context, name string, secrets map[string]string, origins []string) context.Context {
	values := slices.Collect(maps.Values(secrets))
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	return context.WithValue(ctx, callContextKey{}, callInfo{plugin: name, secrets: values, origins: origins})
}
