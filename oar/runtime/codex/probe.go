package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vaayne/dex/oar/cli"
	"github.com/vaayne/dex/oar/internal/jsonx"
	oruntime "github.com/vaayne/dex/oar/runtime"
)

const codexInstallURL = "https://chatgpt.com/codex/install.sh"

// Installation reports one probed Codex installation.
type Installation struct {
	Kind    string `json:"kind"`
	Via     string `json:"via,omitempty"`
	Command string `json:"command,omitempty"`
	Version string `json:"version,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type codexVirtualCommand struct {
	name    string
	args    []string
	json    bool
	cwd     string
	timeout time.Duration
}

func parseCodexVirtualCommand(args []string) (codexVirtualCommand, error) {
	if len(args) == 0 || args[0] == "" {
		return codexVirtualCommand{}, errors.New("oar: command required")
	}
	command := codexVirtualCommand{name: args[0], timeout: 15 * time.Second}
	rest := args[1:]
	switch command.name {
	case "run":
		return command, nil
	case "installation", "install", "models":
	case "account":
		if len(rest) == 0 {
			return command, errors.New("oar: account needs status, usage or login")
		}
		command.name += " " + rest[0]
		rest = rest[1:]
		if command.name != "account status" && command.name != "account usage" && command.name != "account login" {
			return command, fmt.Errorf("oar: unsupported account command %q", rest[0])
		}
	default:
		return command, fmt.Errorf("oar: unsupported command %q", command.name)
	}
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch arg {
		case "--json":
			command.json = true
		case "--cwd":
			if i+1 >= len(rest) {
				return command, fmt.Errorf("oar: %s requires a value", arg)
			}
			i++
			command.cwd = rest[i]
		case "--timeout":
			if i+1 >= len(rest) {
				return command, fmt.Errorf("oar: %s requires a value", arg)
			}
			i++
			millis, err := strconv.Atoi(rest[i])
			if err != nil || millis <= 0 {
				return command, fmt.Errorf("oar: invalid --timeout value %q", rest[i])
			}
			command.timeout = time.Duration(millis) * time.Millisecond
		default:
			if strings.HasPrefix(arg, "-") {
				return command, fmt.Errorf("oar: unknown flag %q", arg)
			}
			command.args = append(command.args, arg)
		}
	}
	switch command.name {
	case "installation":
		if len(command.args) > 1 {
			return command, errors.New("oar: installation accepts at most one runtime")
		}
	case "install", "models", "account login":
		if len(command.args) != 1 {
			return command, fmt.Errorf("oar: %s requires one runtime", command.name)
		}
	case "account status", "account usage":
		if len(command.args) > 1 {
			return command, fmt.Errorf("oar: %s accepts at most one runtime", command.name)
		}
	}
	if len(command.args) == 1 && command.args[0] != RuntimeID {
		return command, fmt.Errorf("oar: runtime %q is not supported; only codex is supported", command.args[0])
	}
	return command, nil
}

func runCodexVirtualCommand(ctx context.Context, spec cli.Spec, command codexVirtualCommand, out, errOut io.Writer) int {
	env := spec.Env
	cwd := command.cwd
	if cwd == "" {
		cwd = spec.CWD
	}
	fail := func(err error) int {
		if err != nil {
			_, _ = io.WriteString(errOut, trimErrorDetail(err.Error())+"\n")
		}
		return 1
	}
	switch command.name {
	case "installation":
		installs := []map[string]any{}
		if len(command.args) == 0 || command.args[0] == RuntimeID {
			install := detectInstallation(ctx, env)
			row := installationRow(install)
			if install.Kind == "available" {
				row["capabilities"] = codexCapabilities()
			}
			installs = append(installs, row)
		}
		if err := writeJSONValue(out, installs); err != nil {
			return fail(err)
		}
		return 0
	case "models":
		install := detectInstallation(ctx, env)
		if install.Kind != "available" {
			row := installationRow(install)
			row["models"] = nil
			if err := writeJSONValue(out, []map[string]any{row}); err != nil {
				return fail(err)
			}
			return 0
		}
		models, err := codexListModels(ctx, install.Command, cwd, env, command.timeout)
		if err != nil {
			if codexAuthFailure(err) {
				row := map[string]any{
					"runtimeId": RuntimeID, "installation": installationObject(install),
					"models": map[string]any{"kind": "unauthenticated", "detail": trimErrorDetail(err.Error())},
				}
				if writeErr := writeJSONValue(out, []map[string]any{row}); writeErr == nil {
					return 0
				}
			}
			return fail(err)
		}
		items := make([]map[string]any, 0, len(models))
		for _, model := range models {
			item := map[string]any{"id": model.ID}
			if model.DisplayName != "" {
				item["displayName"] = model.DisplayName
			}
			if model.Default {
				item["default"] = true
			}
			if len(model.EffortLevels) > 0 {
				item["effortLevels"] = model.EffortLevels
			}
			items = append(items, item)
		}
		row := map[string]any{
			"runtimeId": RuntimeID, "installation": installationObject(install),
			"models": map[string]any{"kind": "ok", "models": items},
		}
		if err := writeJSONValue(out, []map[string]any{row}); err != nil {
			return fail(err)
		}
		return 0
	case "account status":
		install := detectInstallation(ctx, env)
		if install.Kind != "available" {
			if err := writeJSONValue(out, []map[string]any{installationRow(install)}); err != nil {
				return fail(err)
			}
			return 0
		}
		status := codexAuthStatus(ctx, install.Command, env)
		statusRow := map[string]any{"kind": status.Kind}
		if status.Detail != "" {
			statusRow["detail"] = status.Detail
		}
		row := map[string]any{"runtimeId": RuntimeID, "status": statusRow}
		if err := writeJSONValue(out, []map[string]any{row}); err != nil {
			return fail(err)
		}
		return 0
	case "account usage":
		install := detectInstallation(ctx, env)
		if install.Kind != "available" {
			if err := writeJSONValue(out, []map[string]any{installationRow(install)}); err != nil {
				return fail(err)
			}
			return 0
		}
		usage, err := codexAccountUsage(ctx, install.Command, env, command.timeout)
		if err != nil {
			return fail(err)
		}
		payload := map[string]any{"kind": usage.Kind}
		if usage.Reason != "" {
			payload["reason"] = usage.Reason
		}
		if usage.Kind == "available" {
			payload["plan"] = usage.Plan
			payload["rateLimited"] = usage.RateLimited
			windows := make([]map[string]any, 0, len(usage.Windows))
			for _, window := range usage.Windows {
				item := map[string]any{"label": window.Label, "usedRatio": window.UsedRatio}
				if window.ID != "" {
					item["id"] = window.ID
				}
				if window.ResetsAt != "" {
					item["resetsAt"] = window.ResetsAt
				}
				if window.DurationMs > 0 {
					item["durationMs"] = window.DurationMs
				}
				windows = append(windows, item)
			}
			payload["windows"] = windows
		}
		row := map[string]any{"runtimeId": RuntimeID, "accountUsage": payload}
		if err := writeJSONValue(out, []map[string]any{row}); err != nil {
			return fail(err)
		}
		return 0
	case "account login":
		return runCodexLoginCommand(ctx, spec, command, out, errOut)
	case "install":
		return runCodexInstallCommand(ctx, spec, command, out, errOut)
	}
	return fail(fmt.Errorf("oar: unsupported command %q", command.name))
}

func installationObject(install Installation) map[string]any {
	out := map[string]any{"kind": install.Kind}
	if install.Via != "" {
		out["via"] = install.Via
	}
	if install.Command != "" {
		out["command"] = install.Command
	}
	if install.Version != "" {
		out["version"] = install.Version
	}
	if install.Reason != "" {
		out["reason"] = install.Reason
	}
	return out
}

func installationRow(install Installation) map[string]any {
	return map[string]any{"runtimeId": RuntimeID, "installation": installationObject(install)}
}

func codexCapabilities() map[string]any {
	return map[string]any{
		"images":                true,
		"mcpTransports":         []string{"stdio", "http"},
		"refusedSessionOptions": map[string]string{},
	}
}

func writeJSONValue(out io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

func writeJSONLine(out io.Writer, value any) error {
	return writeJSONValue(out, value)
}

func findCodexExecutable(env []string) (string, error) {
	names := []string{"codex"}
	if runtime.GOOS == "windows" {
		names = []string{"codex.exe", "codex"}
	}
	for _, name := range names {
		if path, err := cli.LookupExecutable(name, env); err == nil {
			return path, nil
		}
	}
	home, _ := cli.EnvValue(env, "HOME")
	var candidates []string
	if home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "codex"))
		if runtime.GOOS == "darwin" {
			candidates = append(candidates,
				filepath.Join(home, "Applications", "ChatGPT.app", "Contents", "Resources", "codex"),
				filepath.Join(home, "Applications", "Codex.app", "Contents", "Resources", "codex"),
			)
		}
	}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates,
			"/Applications/ChatGPT.app/Contents/Resources/codex",
			"/Applications/Codex.app/Contents/Resources/codex",
		)
	}
	if dir, ok := cli.EnvValue(env, "CODEX_INSTALL_DIR"); ok && dir != "" {
		candidates = append(candidates, filepath.Join(dir, "codex"))
	}
	for _, candidate := range candidates {
		if isExecutableFile(candidate) {
			return candidate, nil
		}
	}
	return "", oruntime.ErrNotFound
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func detectInstallation(ctx context.Context, env []string) Installation {
	path, err := findCodexExecutable(env)
	if err != nil {
		return Installation{Kind: "not_found"}
	}
	versionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	versionOut, _, err := runCodexCommand(versionCtx, path, env, "", "--version")
	if err != nil || ctx.Err() != nil {
		if errors.Is(context.Cause(versionCtx), context.DeadlineExceeded) || context.Cause(versionCtx) != nil {
			return Installation{Kind: "unsupported", Command: path, Reason: "codex version probe failed"}
		}
		return Installation{Kind: "unsupported", Command: path, Reason: "codex is not executable"}
	}
	version := oruntime.VersionNumber(versionOut)
	if version == "" {
		return Installation{Kind: "unsupported", Command: path, Reason: "unrecognized codex executable"}
	}
	helpCtx, helpCancel := context.WithTimeout(ctx, 5*time.Second)
	defer helpCancel()
	helpOut, exit, err := runCodexCommand(helpCtx, path, env, "", "app-server", "--help")
	if err != nil || exit != 0 || !strings.Contains(helpOut, "app-server") {
		return Installation{Kind: "unsupported", Command: path, Version: version, Reason: "codex app-server is unavailable"}
	}
	return Installation{Kind: "available", Via: "executable", Command: path, Version: version}
}

func runCodexCommand(ctx context.Context, path string, env []string, cwd string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, path, args...) // #nosec G204 -- path is the resolved fixed codex executable.
	if cwd != "" {
		cmd.Dir = cwd
	}
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, nil
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return string(out), ee.ExitCode(), nil
	}
	return string(out), -1, err
}

type codexAuthStatusResult struct {
	Kind   string
	Detail string
}

func codexAuthStatus(ctx context.Context, codexPath string, env []string) codexAuthStatusResult {
	statusCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, exit, err := runCodexCommand(statusCtx, codexPath, env, "", "login", "status")
	if err != nil {
		if errors.Is(context.Cause(statusCtx), context.DeadlineExceeded) {
			return codexAuthStatusResult{Kind: "unknown", Detail: "Codex auth status timed out"}
		}
		return codexAuthStatusResult{Kind: "unknown", Detail: trimErrorDetail(err.Error())}
	}
	if exit == 0 {
		return codexAuthStatusResult{Kind: "logged_in"}
	}
	if exit == 1 && codexLoggedOutPattern.MatchString(out) {
		return codexAuthStatusResult{Kind: "logged_out"}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	detail := ""
	if n := len(lines); n > 0 {
		detail = trimErrorDetail(lines[n-1])
	}
	if detail == "" {
		detail = fmt.Sprintf("exit %d", exit)
	}
	return codexAuthStatusResult{Kind: "unknown", Detail: detail}
}

var codexLoggedOutPattern = regexp.MustCompile(`(?m)^Not logged in\b`)

func codexAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "authentication required") ||
		strings.Contains(text, "not logged in") ||
		strings.Contains(text, "login required") ||
		strings.Contains(text, "unauthorized")
}

// Model is one model entry returned by the Codex app-server.
type Model struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"displayName,omitempty"`
	Default       bool     `json:"default,omitempty"`
	EffortLevels  []string `json:"effortLevels,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
}

func codexListModels(ctx context.Context, codexPath, cwd string, env []string, timeout time.Duration) ([]Model, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	session, err := startCodexRPC(runCtx, codexPath, cwd, env, nil)
	if err != nil {
		return nil, err
	}
	graceful := false
	defer func() { session.shutdown(graceful) }()
	if err := session.initialize(runCtx, "oar-models"); err != nil {
		return nil, err
	}
	models := []Model{}
	modelIndex := map[string]int{}
	cursors := map[string]bool{}
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := session.request(runCtx, "model/list", params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Data []struct {
				Model                     string `json:"model"`
				DisplayName               string `json:"displayName"`
				Hidden                    bool   `json:"hidden"`
				IsDefault                 bool   `json:"isDefault"`
				SupportedReasoningEfforts []struct {
					ReasoningEffort string `json:"reasoningEffort"`
				} `json:"supportedReasoningEfforts"`
				DefaultReasoningEffort string `json:"defaultReasoningEffort"`
			} `json:"data"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("codex model/list returned invalid JSON: %w", err)
		}
		for _, item := range page.Data {
			id := strings.TrimSpace(item.Model)
			if id == "" || item.Hidden {
				continue
			}
			entry := Model{
				ID: id, DisplayName: strings.TrimSpace(item.DisplayName), Default: item.IsDefault,
				DefaultEffort: strings.TrimSpace(item.DefaultReasoningEffort),
			}
			seen := map[string]bool{}
			for _, effort := range item.SupportedReasoningEfforts {
				level := strings.TrimSpace(effort.ReasoningEffort)
				if level != "" && !seen[level] {
					seen[level] = true
					entry.EffortLevels = append(entry.EffortLevels, level)
				}
			}
			modelIndex[id] = len(models)
			models = append(models, entry)
		}
		next := strings.TrimSpace(page.NextCursor)
		if next == "" {
			break
		}
		if cursors[next] {
			return nil, errors.New("codex model/list repeated a pagination cursor")
		}
		cursors[next] = true
		cursor = next
	}
	configRaw, err := session.request(runCtx, "config/read", map[string]any{"cwd": cwd, "includeLayers": false})
	if err != nil {
		return nil, err
	}
	var configEnvelope struct {
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(configRaw, &configEnvelope); err != nil {
		return nil, err
	}
	configuredModel := codexString(configEnvelope.Config["model"])
	configuredEffort := codexString(configEnvelope.Config["model_reasoning_effort"])
	if configuredModel != "" {
		if index, ok := modelIndex[configuredModel]; ok {
			for i := range models {
				models[i].Default = i == index
			}
		} else {
			for i := range models {
				models[i].Default = false
			}
		}
	}
	if configuredEffort != "" {
		for i := range models {
			if !slices.Contains(models[i].EffortLevels, configuredEffort) {
				models[i].DefaultEffort = ""
				continue
			}
			if configuredModel == "" || models[i].ID == configuredModel {
				models[i].DefaultEffort = configuredEffort
			}
		}
	}
	graceful = true
	return models, nil
}

func codexString(value any) string {
	if s, ok := value.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func codexNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case float64:
		return n, true
	case json.Number:
		v, err := n.Float64()
		return v, err == nil
	case int:
		return float64(n), true
	}
	return 0, false
}

// QuotaWindow is one account usage window.
type QuotaWindow struct {
	Label      string  `json:"label"`
	ID         string  `json:"id,omitempty"`
	UsedRatio  float64 `json:"usedRatio"`
	ResetsAt   string  `json:"resetsAt,omitempty"`
	DurationMs int64   `json:"durationMs,omitempty"`
}

// Quota is the account usage report read from the Codex app-server.
type Quota struct {
	Kind        string
	Reason      string
	Plan        string
	RateLimited bool
	Windows     []QuotaWindow
}

func codexAccountUsage(ctx context.Context, codexPath string, env []string, timeout time.Duration) (Quota, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	session, err := startCodexRPC(runCtx, codexPath, "", env, nil)
	if err != nil {
		return Quota{}, err
	}
	graceful := false
	defer func() { session.shutdown(graceful) }()
	if err := session.initialize(runCtx, "oar"); err != nil {
		return Quota{}, err
	}
	accountRaw, accountErr := session.request(runCtx, "account/read", map[string]any{})
	if accountErr == nil {
		if codexNonSubscriptionAccount(accountRaw) {
			graceful = true
			return Quota{Kind: "unsupported", Reason: "unsupported_auth_mode"}, nil
		}
	}
	raw, err := session.request(runCtx, "account/rateLimits/read", map[string]any{})
	if err != nil {
		quota, classified := classifyCodexUsageError(err)
		if classified {
			graceful = true
			return quota, nil
		}
		return Quota{}, fmt.Errorf("failed to read Codex account usage: %w", err)
	}
	quota, err := projectCodexUsage(raw)
	if err != nil {
		return Quota{}, err
	}
	graceful = true
	return quota, nil
}

func codexNonSubscriptionAccount(raw json.RawMessage) bool {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	account := jsonx.Map(root["account"])
	if kind := jsonx.String(account["type"]); kind == "apiKey" || kind == "amazonBedrock" {
		return true
	}
	if requires, ok := root["requiresOpenaiAuth"].(bool); ok && !requires {
		return true
	}
	return false
}

func classifyCodexUsageError(err error) (Quota, bool) {
	var rpc *codexRPCError
	if !errors.As(err, &rpc) {
		return Quota{}, false
	}
	message := rpc.Message
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "chatgpt authentication required for rate limit reset"):
		return Quota{Kind: "unsupported", Reason: "unsupported_auth_mode"}, true
	case strings.Contains(lower, "authentication required"):
		return Quota{Kind: "reauth_required", Reason: "not_authenticated"}, true
	case rpc.Code == -32601 || strings.Contains(lower, "method not found") ||
		strings.Contains(message, "unknown variant `account/rateLimits/read`"):
		return Quota{Kind: "unsupported", Reason: "endpoint_unavailable"}, true
	}
	return Quota{}, false
}

func projectCodexUsage(raw json.RawMessage) (Quota, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return Quota{}, err
	}
	historical := jsonx.Map(root["rateLimits"])
	indexed := jsonx.Map(root["rateLimitsByLimitId"])
	buckets := []map[string]any{}
	if historical != nil {
		buckets = append(buckets, historical)
	}
	primaryID := codexString(historical["limitId"])
	for _, key := range slices.Sorted(maps.Keys(indexed)) {
		bucket := jsonx.Map(indexed[key])
		if bucket == nil {
			continue
		}
		if primaryID != "" && (primaryID == key || primaryID == codexString(bucket["limitId"])) {
			continue
		}
		buckets = append(buckets, bucket)
	}
	var accountBucket map[string]any
	for _, bucket := range buckets {
		if codexString(bucket["limitId"]) == "codex" {
			accountBucket = bucket
			break
		}
	}
	if accountBucket == nil && historical != nil &&
		codexString(historical["limitId"]) == "" && codexString(historical["limitName"]) == "" {
		accountBucket = historical
	}
	if accountBucket == nil {
		accountBucket = jsonx.Map(indexed["codex"])
	}
	credits := jsonx.Map(accountBucket["credits"])
	creditsAvailable := false
	if credits != nil {
		hasCredits, _ := credits["hasCredits"].(bool)
		unlimited, _ := credits["unlimited"].(bool)
		creditsAvailable = hasCredits || unlimited
	}
	rateLimited := accountBucket != nil && accountBucket["rateLimitReachedType"] != nil &&
		!creditsAvailable
	quota := Quota{Kind: "available", RateLimited: rateLimited, Windows: []QuotaWindow{}}
	for _, bucket := range buckets {
		sourceLabel := codexLabelText(bucket["limitName"])
		if sourceLabel == "" {
			if id := codexLabelText(bucket["limitId"]); id == "codex" {
				sourceLabel = "Codex"
			} else {
				sourceLabel = id
			}
		}
		if quota.Plan == "" {
			quota.Plan = codexLabelText(bucket["planType"])
		}
		limitID := codexLabelText(bucket["limitId"])
		for _, kind := range []string{"primary", "secondary"} {
			candidate := jsonx.Map(bucket[kind])
			if candidate == nil {
				continue
			}
			usedPercent, ok := codexNumber(candidate["usedPercent"])
			if !ok || usedPercent < 0 || usedPercent > 100 {
				continue
			}
			minutes, hasMinutes := codexNumber(candidate["windowDurationMins"])
			durationLabel := codexWindowLabel(minutes, hasMinutes)
			label := durationLabel
			if sourceLabel != "" {
				label = sourceLabel + " · " + durationLabel
			}
			window := QuotaWindow{Label: label, UsedRatio: usedPercent / 100}
			if limitID != "" {
				window.ID = limitID + ":" + kind
			}
			if reset, ok := codexNumber(candidate["resetsAt"]); ok && reset > 0 {
				window.ResetsAt = time.Unix(int64(reset), 0).UTC().Format(time.RFC3339)
			}
			if hasMinutes && minutes > 0 {
				window.DurationMs = int64(minutes) * 60000
			}
			quota.Windows = append(quota.Windows, window)
		}
	}
	if len(quota.Windows) == 0 {
		return Quota{}, errors.New("codex returned no usable account usage windows")
	}
	return quota, nil
}

func codexLabelText(value any) string {
	s := codexString(value)
	if len(s) > 80 {
		return ""
	}
	return s
}

func codexWindowLabel(minutes float64, ok bool) string {
	if !ok || minutes <= 0 {
		return "Usage limit"
	}
	switch {
	case int64(minutes)%(7*24*60) == 0:
		weeks := int64(minutes) / (7 * 24 * 60)
		if weeks == 1 {
			return "1 week"
		}
		return fmt.Sprintf("%d weeks", weeks)
	case int64(minutes)%(24*60) == 0:
		days := int64(minutes) / (24 * 60)
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	case int64(minutes)%60 == 0:
		hours := int64(minutes) / 60
		if hours == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", hours)
	default:
		return fmt.Sprintf("%d minutes", int64(minutes))
	}
}

var errCodexLoginUnsupported = errors.New("codex device code login is unsupported")

// LoginEvent is one browser action emitted by the Codex device-code login.
type LoginEvent struct {
	Kind string
	URL  string
	Code string
}

func codexLogin(ctx context.Context, codexPath string, env []string, cwd string, emit func(LoginEvent) error) error {
	session, err := startCodexRPC(ctx, codexPath, cwd, env, nil)
	if err != nil {
		return err
	}
	graceful := false
	defer func() { session.shutdown(graceful) }()
	if err := session.initialize(ctx, "oar"); err != nil {
		return err
	}
	startedRaw, err := session.request(ctx, "account/login/start", map[string]any{"type": "chatgptDeviceCode"})
	if err != nil {
		if codexLoginUnsupportedError(err) {
			return errCodexLoginUnsupported
		}
		return err
	}
	var started struct {
		LoginID         string `json:"loginId"`
		VerificationURL string `json:"verificationUrl"`
		UserCode        string `json:"userCode"`
	}
	if err := json.Unmarshal(startedRaw, &started); err != nil {
		return fmt.Errorf("codex account/login/start returned invalid JSON: %w", err)
	}
	started.LoginID = strings.TrimSpace(started.LoginID)
	started.VerificationURL = strings.TrimSpace(started.VerificationURL)
	started.UserCode = strings.TrimSpace(started.UserCode)
	if started.LoginID == "" || started.VerificationURL == "" || started.UserCode == "" {
		return errors.New("codex account/login/start returned no device code")
	}
	matching := func(params codexLoginCompleted) bool {
		return params.LoginID == "" || params.LoginID == started.LoginID
	}
	var early *codexLoginCompleted
	for {
		select {
		case n := <-session.notifications:
			if n.Method != "account/login/completed" {
				continue
			}
			var params codexLoginCompleted
			if json.Unmarshal(n.Params, &params) != nil || !matching(params) {
				continue
			}
			early = &params
		default:
			goto emitted
		}
		break
	}
emitted:
	if early != nil {
		if !early.Success {
			return codexLoginRejected(early.Error)
		}
		return codexConfirmLogin(ctx, session)
	}
	if err := emit(LoginEvent{Kind: "device_code", URL: started.VerificationURL, Code: started.UserCode}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-session.done:
			return session.exitError()
		case n := <-session.notifications:
			if n.Method != "account/login/completed" {
				continue
			}
			var params codexLoginCompleted
			if json.Unmarshal(n.Params, &params) != nil || !matching(params) {
				continue
			}
			if !params.Success {
				return codexLoginRejected(params.Error)
			}
			err := codexConfirmLogin(ctx, session)
			if err == nil {
				graceful = true
			}
			return err
		}
	}
}

type codexLoginCompleted struct {
	LoginID string `json:"loginId"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

func codexLoginRejected(detail string) error {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = "codex reported that the sign-in failed"
	}
	return errors.New(detail)
}

func codexLoginUnsupportedError(err error) bool {
	var rpc *codexRPCError
	if !errors.As(err, &rpc) {
		return false
	}
	lower := strings.ToLower(rpc.Message)
	return rpc.Code == -32601 || strings.Contains(lower, "method not found") ||
		strings.Contains(lower, "unknown variant") || strings.Contains(lower, "not supported")
}

func codexConfirmLogin(ctx context.Context, session *codexRPCSession) error {
	readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := session.request(readCtx, "account/read", map[string]any{})
	if err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return nil
	}
	var envelope map[string]any
	if json.Unmarshal(raw, &envelope) != nil {
		return errors.New("codex account/read returned invalid JSON")
	}
	if account, exists := envelope["account"]; !exists || account == nil {
		return errors.New("codex reported success, yet account/read shows no account")
	}
	return nil
}

func runCodexLoginCommand(ctx context.Context, spec cli.Spec, _ codexVirtualCommand, out, errOut io.Writer) int {
	install := detectInstallation(ctx, spec.Env)
	if install.Kind != "available" {
		_, _ = io.WriteString(errOut, "codex is not available on the selected Runner\n")
		return 1
	}
	err := codexLogin(ctx, install.Command, spec.Env, spec.CWD, func(event LoginEvent) error {
		return writeJSONLine(out, map[string]any{"event": map[string]any{
			"kind": event.Kind, "verificationUri": event.URL, "userCode": event.Code,
		}})
	})
	if errors.Is(err, errCodexLoginUnsupported) {
		_ = writeJSONLine(out, map[string]any{"result": map[string]any{
			"runtimeId": RuntimeID, "unsupported": "codex app-server does not support device code sign-in",
			"result": map[string]any{"kind": "unsupported"},
		}})
		return 1
	}
	if err != nil {
		if ctx.Err() != nil {
			return 1
		}
		_ = writeJSONLine(out, map[string]any{"result": map[string]any{
			"runtimeId": RuntimeID, "error": trimErrorDetail(err.Error()),
			"result": map[string]any{"kind": "failed", "reason": trimErrorDetail(err.Error())},
		}})
		_, _ = io.WriteString(errOut, trimErrorDetail(err.Error())+"\n")
		return 1
	}
	if err := writeJSONLine(out, map[string]any{"result": map[string]any{
		"runtimeId": RuntimeID, "result": map[string]any{"kind": "logged_in"},
	}}); err != nil {
		return 1
	}
	return 0
}

func runCodexInstallCommand(ctx context.Context, spec cli.Spec, _ codexVirtualCommand, out, errOut io.Writer) int {
	install := detectInstallation(ctx, spec.Env)
	if install.Kind == "available" {
		if err := writeJSONValue(out, map[string]any{
			"runtimeId": RuntimeID,
			"install":   map[string]any{"kind": "already_installed", "installation": installationObject(install)},
		}); err != nil {
			return 1
		}
		return 0
	}
	if runtime.GOOS == "windows" {
		_ = writeJSONValue(out, map[string]any{
			"runtimeId": RuntimeID, "unsupported": "manual",
			"install": map[string]any{"kind": "unsupported", "reason": "manual"},
		})
		return 0
	}
	script := "curl -fsSL " + codexInstallURL + " | CODEX_NON_INTERACTIVE=1 sh"
	output, exit, err := runCodexInstaller(ctx, spec.Env, script)
	install = detectInstallation(ctx, spec.Env)
	if err == nil && exit == 0 && install.Kind == "available" {
		_ = writeJSONValue(out, map[string]any{
			"runtimeId": RuntimeID,
			"install":   map[string]any{"kind": "installed", "installation": installationObject(install)},
		})
		return 0
	}
	reason := "exit"
	if err != nil {
		reason = trimErrorDetail(err.Error())
	}
	_ = writeJSONValue(out, map[string]any{
		"runtimeId": RuntimeID,
		"install":   map[string]any{"kind": "failed", "reason": reason, "output": trimErrorDetail(output)},
	})
	_, _ = io.WriteString(errOut, "codex install failed: "+trimErrorDetail(output)+"\n")
	return 1
}

func runCodexInstaller(ctx context.Context, env []string, script string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", script) // #nosec G204 -- the installer script is fixed.
	if env != nil {
		cmd.Env = append(append([]string(nil), env...), "CODEX_NON_INTERACTIVE=1")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var buffer lockedBuffer
	cmd.Stdout, cmd.Stderr = &buffer, &buffer
	if err := cmd.Start(); err != nil {
		return "", -1, err
	}
	stop := context.AfterFunc(ctx, func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		}
	})
	err := cmd.Wait()
	stop()
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return buffer.String(), ee.ExitCode(), nil
		}
		if ctx.Err() != nil {
			return buffer.String(), -1, context.Cause(ctx)
		}
		return buffer.String(), -1, err
	}
	return buffer.String(), 0, nil
}
