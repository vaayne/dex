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
	"slices"
	"strings"
	"time"

	"github.com/Pi-in-Go/PiG/codemode"
	"github.com/vaayne/dex/internal/vmbudget"
)

const (
	// The package runs as a script. A top-level return must not replace the host's result.
	loadPackageScript = pluginSDK + `;(0, eval)(load("pluginScript"));` + "\n"
	callWebhook       = `return await globalThis.dexPlugin.webhook(load("request"));`
	callPoll          = `return await globalThis.dexPlugin.poll(load("request"));`

	webhookTimeout = time.Second
	// A poll page includes its upstream requests.
	pollTimeout = 30 * time.Second
)

// errAborted means that the call context ended or the host stopped during the call.
var errAborted = errors.New("JavaScript execution failed (aborted)")

type fetchFunc func(ctx context.Context, info callInfo, a fetchRequest) (fetchResponse, error)

func (s *Service) newSandbox(dataDir string, fetch fetchFunc) (*codemode.Sandbox, error) {
	opts := vmbudget.PluginOptions(dataDir)
	opts.TimeoutMs = float64(webhookTimeout.Milliseconds())
	opts.Globals = append(globals(fetch), global("dexHost.data", s.pluginData), global("dexHost.log", s.writeLog))
	return codemode.NewSandbox(opts)
}

type callContextKey struct{}

// callInfo limits the host functions of one call. A nil origins list means no network access.
type callInfo struct {
	archive     *[]feedEntry
	preview     bool
	plugin      string
	credentials map[string]string
	targets     []fetchTarget
	sign        bool
	redactor    *strings.Replacer
}

func globals(fetch fetchFunc) []codemode.Tool {
	return []codemode.Tool{
		global("dexHost.hash", hashText),
		global("dexHost.hmac", signText),
		global("dexHost.randomUUID", randomID),
		global("dexHost.randomBytes", randomBytes),
		global("dexHost.verifyHmac", func(ctx context.Context, a struct {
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
		global("dexHost.parseFeed", func(ctx context.Context, a struct{ Body, URL string }) ([]feedEntry, error) {
			entries, err := parseFeed(a.Body, a.URL)
			info, _ := ctx.Value(callContextKey{}).(callInfo)
			for i := range entries {
				entries[i].Title = info.redact(entries[i].Title)
				entries[i].Summary = info.redact(entries[i].Summary)
				entries[i].Content = info.redact(entries[i].Content)
				if info.redact(entries[i].URL) != entries[i].URL {
					entries[i].URL = ""
				}
			}
			if info.archive != nil {
				*info.archive = entries
			}
			return entries, err
		}),
		global("dexHost.sha256", func(_ context.Context, a struct{ Base64 string }) (string, error) {
			data, err := decodeBase64(a.Base64, maxBody)
			if err != nil {
				return "", err
			}
			digest := sha256.Sum256(data)
			return hex.EncodeToString(digest[:]), nil
		}),
		global("dexHost.fetch", func(ctx context.Context, a fetchRequest) (fetchResponse, error) {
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
	}
	return callInfo{
		plugin: name, credentials: secrets, targets: targets, sign: targets == nil,
		redactor: credentialRedactor(values),
	}
}

func credentialRedactor(values []string) *strings.Replacer {
	for _, value := range values {
		if encoded, err := json.Marshal(value); err == nil {
			escaped := string(encoded[1 : len(encoded)-1])
			if escaped != value {
				values = append(values, escaped)
			}
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, 2*len(values))
	for _, value := range values {
		pairs = append(pairs, value, "[secret]")
	}
	return strings.NewReplacer(pairs...)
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
