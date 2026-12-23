package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json" // PiG uses the original RawMessage type at its VM boundary.
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Pi-in-Go/PiG/codemode"
	"github.com/vaayne/dex/internal/vmbudget"
)

const (
	// The package runs as a script. A top-level return must not replace the host's result.
	loadPackageScript = `;(0, eval)(load("pluginScript"));` + "\n"
	checkHandlers     = `const p = globalThis.dexPlugin; const t = p?.tools;
const names = (o) => o !== null && typeof o === "object" ? Object.keys(o).filter((k) => typeof o[k] === "function") : [];
return { webhook: typeof p?.webhook === "function", poll: typeof p?.poll === "function", tools: names(t), legacyHooks: p?.hooks !== undefined };`
	callWebhook = `return await globalThis.dexPlugin.webhook(load("request"));`
	callPoll    = `return await globalThis.dexPlugin.poll(load("request"));`

	webhookTimeout = time.Second
	// A poll page includes its upstream requests.
	pollTimeout = 30 * time.Second
)

// errAborted means that the call context ended or the host stopped during the call.
var errAborted = errors.New("JavaScript execution failed (aborted)")

type fetchFunc func(ctx context.Context, info callInfo, a fetchRequest) (fetchResponse, error)

func newSandbox(dataDir string, fetch fetchFunc) (*codemode.Sandbox, error) {
	opts := vmbudget.PluginOptions(dataDir)
	opts.TimeoutMs = float64(webhookTimeout.Milliseconds())
	opts.Globals = globals(fetch)
	return codemode.NewSandbox(opts)
}

type callContextKey struct{}

// callInfo limits the host functions of one call. A nil origins list means no network access.
type callInfo struct {
	plugin      string
	credentials map[string]string
	targets     []fetchTarget
	sign        bool
	redactor    *strings.Replacer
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
		global("dex.verifyHmac", func(ctx context.Context, a struct {
			Credential string
			Base64     string
			Signature  string
		}) (bool, error) {
			info, _ := ctx.Value(callContextKey{}).(callInfo)
			key := info.credentials[a.Credential]
			if !info.sign || key == "" {
				return false, nil
			}
			data, err := decodeBase64(a.Base64, maxBody)
			if err != nil {
				return false, err
			}
			return matchesHMAC(key, a.Signature, data), nil
		}),
		global("dex.parseFeed", func(ctx context.Context, a struct{ Body, URL string }) ([]feedEntry, error) {
			entries, err := parseFeed(a.Body, a.URL)
			info, _ := ctx.Value(callContextKey{}).(callInfo)
			for i := range entries {
				entries[i].Title = info.redact(entries[i].Title)
				entries[i].Summary = info.redact(entries[i].Summary)
				if info.redact(entries[i].URL) != entries[i].URL {
					entries[i].URL = ""
				}
			}
			return entries, err
		}),
		global("dex.sha256", func(_ context.Context, a struct{ Base64 string }) (string, error) {
			data, err := decodeBase64(a.Base64, maxBody)
			if err != nil {
				return "", err
			}
			digest := sha256.Sum256(data)
			return hex.EncodeToString(digest[:]), nil
		}),
		global("dex.log", func(ctx context.Context, a struct{ Message string }) (bool, error) {
			info, ok := ctx.Value(callContextKey{}).(callInfo)
			if !ok || len(a.Message) > 512 || !allowLog() {
				return false, nil
			}
			a.Message = info.redact(a.Message)
			slog.InfoContext(ctx, "plugin log", "plugin", info.plugin, "message", a.Message)
			return true, nil
		}),
		global("dex.fetch", func(ctx context.Context, a fetchRequest) (fetchResponse, error) {
			info, _ := ctx.Value(callContextKey{}).(callInfo)
			return fetch(ctx, info, a)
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
	if !vmbudget.PluginAvailable() {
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
		info, _ := ctx.Value(callContextKey{}).(callInfo)
		if len(result.Value) > maxResult {
			return nil, errors.New("JavaScript result exceeds the size limit")
		}
		if info.containsCredential(string(result.Value)) {
			return nil, errors.New("JavaScript result contains a credential")
		}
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

func callContext(ctx context.Context, name string, secrets map[string]string, targets []fetchTarget) context.Context {
	return context.WithValue(ctx, callContextKey{}, newCallInfo(name, secrets, targets))
}

func newCallInfo(name string, secrets map[string]string, targets []fetchTarget) callInfo {
	var values []string
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		values = append(values, secret)
		if escaped, err := json.Marshal(secret); err == nil && string(escaped[1:len(escaped)-1]) != secret {
			values = append(values, string(escaped[1:len(escaped)-1]))
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	var replacements []string
	for _, value := range values {
		replacements = append(replacements, value, "[secret]")
	}
	return callInfo{
		plugin: name, credentials: secrets, targets: targets, sign: targets == nil,
		redactor: strings.NewReplacer(replacements...),
	}
}

func (info callInfo) redact(value string) string {
	if info.redactor == nil {
		return value
	}
	return info.redactor.Replace(value)
}

// containsCredential also checks decoded JSON strings because an upstream can escape a reflected value.
func (info callInfo) containsCredential(value string) bool {
	if info.redact(value) != value {
		return true
	}
	if len(info.credentials) == 0 || !strings.Contains(value, "\\") {
		return false
	}
	decoder := jsontext.NewDecoder(strings.NewReader(value))
	for {
		token, err := decoder.ReadToken()
		if err != nil {
			return false
		}
		if token.Kind() == '"' && info.redact(token.String()) != token.String() {
			return true
		}
	}
}

func credentialHandles(secrets map[string]string) map[string]string {
	handles := make(map[string]string, len(secrets))
	for name, value := range secrets {
		if value != "" {
			handles[name] = name
		}
	}
	return handles
}
