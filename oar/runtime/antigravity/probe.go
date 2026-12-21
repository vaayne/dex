package antigravity

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/vaayne/dex/oar/cli"
)

const (
	installURL                 = "https://antigravity.google/cli/install.sh"
	authURLInstructions        = "Open this URL and sign in with Google, then paste the code the page shows (or its full address)."
	loginPromptMessage         = "Paste the authorization code, or the full URL of the page you land on"
	loginDefaultTimeout        = 15 * time.Minute
	defaultCommandTimeout      = 15 * time.Second
	defaultStatusTimeout       = 30 * time.Second
	defaultUsageTimeout        = 30 * time.Second
	defaultInstallCommandLimit = 10 * time.Minute
)

var (
	signedOutPattern  = regexp.MustCompile(`(?i)Please sign in\b`)
	loginPromptRegex  = regexp.MustCompile(`Then paste the authorization code\b`)
	loginURLFullRegex = regexp.MustCompile(`^(https://accounts\.google\.com/\S+)$`)
)

// Installation reports one probed Antigravity installation.
type Installation struct {
	Kind             string
	Via              string
	Command          string
	Version          string
	Code             string
	Reason           string
	InstalledVersion string
	RequiredVersion  string
}

type authStatus struct {
	Kind             string
	Detail           string
	Code             string
	InstalledVersion string
	RequiredVersion  string
}

func installationObject(install Installation) map[string]any {
	out := map[string]any{"kind": install.Kind}
	for key, value := range map[string]string{
		"via": install.Via, "command": install.Command, "version": install.Version,
		"code": install.Code, "reason": install.Reason,
		"installedVersion": install.InstalledVersion, "requiredVersion": install.RequiredVersion,
	} {
		if value != "" {
			out[key] = value
		}
	}
	return out
}

func installationRow(install Installation) map[string]any {
	return map[string]any{"runtimeId": RuntimeID, "installation": installationObject(install)}
}

func antigravityCapabilities() map[string]any {
	decl := Declaration("")
	refused := make(map[string]string, len(decl.RefusedSessionOptions))
	for option, reason := range decl.RefusedSessionOptions {
		refused[string(option)] = reason
	}
	return map[string]any{
		"images":                true,
		"mcpTransports":         []string{"stdio", "http"},
		"refusedSessionOptions": refused,
	}
}

func detectInstallation(ctx context.Context, env []string) Installation {
	if pinned, ok := envValue(env, executableOverrideEnv); ok && pinned != "" {
		located := locateExecutable(pinned, env)
		if located == "" {
			return Installation{Kind: "not_found"}
		}
		return probeInstallation(ctx, located, env)
	}
	candidates := []string{Executable}
	if runtime.GOOS == "windows" {
		candidates = []string{"agy.exe", "agy"}
	}
	found := make([]string, 0, 2)
	for _, name := range candidates {
		if path, err := cli.LookupExecutable(name, env); err == nil {
			found = append(found, path)
		}
	}
	if home := environmentHome(env); home != "" {
		var fallback string
		if runtime.GOOS == "windows" {
			local := home
			if value, ok := envValue(env, "LOCALAPPDATA"); ok && value != "" {
				local = value
			}
			fallback = local + string(os.PathSeparator) + "agy" + string(os.PathSeparator) + "bin" + string(os.PathSeparator) + "agy.exe"
		} else {
			fallback = home + "/.local/bin/" + Executable
		}
		if isExecutableFile(fallback) && !containsPath(found, fallback) {
			found = append(found, fallback)
		}
	}
	if len(found) == 0 {
		return Installation{Kind: "not_found"}
	}
	var firstRefusal, versionRefusal *Installation
	for _, candidate := range found {
		result := probeInstallation(ctx, candidate, env)
		if result.Kind == "available" {
			return result
		}
		if firstRefusal == nil {
			refusal := result
			firstRefusal = &refusal
		}
		if result.Code == "version_unsupported" && versionRefusal == nil {
			refusal := result
			versionRefusal = &refusal
		}
	}
	if versionRefusal != nil {
		return *versionRefusal
	}
	if firstRefusal != nil {
		return *firstRefusal
	}
	return Installation{Kind: "not_found"}
}

func containsPath(paths []string, want string) bool { return slices.Contains(paths, want) }

func probeInstallation(ctx context.Context, path string, env []string) Installation {
	probeEnv := antigravityEnvironment(env)
	helpCtx, helpCancel := context.WithTimeout(ctx, 30*time.Second)
	help := runExecutable(helpCtx, path, "", probeEnv, "--help")
	helpCancel()
	combined := help.Stdout + "\n" + help.Stderr
	if help.Err != nil || help.ExitCode != 0 || !helpIdentity.MatchString(combined) {
		return Installation{Kind: "unsupported", Via: "executable", Command: path, Code: "unrecognized_executable",
			Reason: fmt.Sprintf("%s did not identify as Antigravity CLI (agy)", path)}
	}
	versionCtx, versionCancel := context.WithTimeout(ctx, 30*time.Second)
	versionRun := runExecutable(versionCtx, path, "", probeEnv, "--version")
	versionCancel()
	if versionRun.Err != nil || versionRun.ExitCode != 0 {
		return Installation{Kind: "unsupported", Via: "executable", Command: path, Code: "version_unsupported",
			Reason:          "Antigravity requires a stable agy CLI 1.5.0 or newer with native ACP; this installation reports no readable version",
			RequiredVersion: minVersion}
	}
	raw := strings.TrimSpace(versionRun.Stdout)
	version := readAntigravityVersion(raw)
	if !isAcceptedStableVersion(version) {
		installed := raw
		if installed == "" {
			installed = version
		}
		reason := fmt.Sprintf("Antigravity requires a stable agy CLI %s or newer with native ACP; this installation reports %s", minVersion, cmp.Or(installed, "an unrecognized CLI version"))
		install := Installation{Kind: "unsupported", Via: "executable", Command: path, Code: "version_unsupported", Reason: reason, RequiredVersion: minVersion}
		if installed != "" {
			install.InstalledVersion = installed
		}
		return install
	}
	return Installation{Kind: "available", Via: "executable", Command: path, Version: version}
}

func antigravityAuthStatus(ctx context.Context, install Installation, env []string, timeout time.Duration) authStatus {
	if timeout <= 0 {
		timeout = defaultStatusTimeout
	}
	if install.Kind != "available" {
		return authStatus{Kind: "unknown", Detail: "Antigravity is not available"}
	}
	if !antigravityUsesDefaultState(env) {
		return authStatus{Kind: "unknown", Detail: defaultStateQueryUnavailable()}
	}
	if !isAcceptedStableVersion(install.Version) {
		reason := fmt.Sprintf("Antigravity requires a stable agy CLI %s or newer with native ACP; this installation reports %s", minVersion, cmp.Or(install.Version, "an unrecognized CLI version"))
		return authStatus{Kind: "unknown", Code: "version_unsupported", Detail: reason, InstalledVersion: install.Version, RequiredVersion: minVersion}
	}
	statusCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := runExecutable(statusCtx, install.Command, "", antigravityEnvironment(env), "models")
	if result.Err != nil || context.Cause(statusCtx) != nil {
		if errors.Is(context.Cause(statusCtx), context.DeadlineExceeded) {
			return authStatus{Kind: "unknown", Detail: "Antigravity auth status timed out"}
		}
		return authStatus{Kind: "unknown", Detail: "Antigravity authentication status could not be read"}
	}
	combined := result.Stdout + "\n" + result.Stderr
	if result.ExitCode == 0 {
		return authStatus{Kind: "logged_in"}
	}
	if result.ExitCode == 1 && signedOutPattern.MatchString(combined) {
		return authStatus{Kind: "logged_out"}
	}
	lines := strings.Split(strings.TrimSpace(combined), "\n")
	detail := ""
	if n := len(lines); n > 0 {
		detail = strings.TrimSpace(lines[n-1])
	}
	if detail == "" {
		detail = fmt.Sprintf("agy models exited with code %d", result.ExitCode)
	}
	return authStatus{Kind: "unknown", Detail: trimErrorDetail(detail)}
}

func writeJSONValue(out io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

func writeJSONLine(out io.Writer, value any) error { return writeJSONValue(out, value) }

// RunVirtual runs one Antigravity probe command and writes its output.
func RunVirtual(ctx context.Context, spec cli.Spec, input cli.VirtualCommand, out, errOut io.Writer) int {
	command := input
	if command.Timeout <= 0 {
		command.Timeout = defaultCommandTimeout
	}
	if command.CWD == "" {
		command.CWD = spec.CWD
	}
	fail := func(err error) int {
		if err != nil {
			_, _ = io.WriteString(errOut, trimErrorDetail(err.Error())+"\n")
		}
		return 1
	}
	env := spec.Env
	switch command.Name {
	case "installation":
		install := detectInstallation(ctx, env)
		row := installationRow(install)
		if install.Kind == "available" {
			row["capabilities"] = antigravityCapabilities()
		}
		if err := writeJSONValue(out, []map[string]any{row}); err != nil {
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
		models, err := antigravityListModels(ctx, install, command.CWD, env, command.Timeout)
		if err != nil {
			if isAntigravityAuthError(err) {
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
			if model.DefaultEffort != "" {
				item["defaultEffort"] = model.DefaultEffort
			}
			if model.EffortUnavailableReason != "" {
				item["effortUnavailableReason"] = model.EffortUnavailableReason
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
		status := antigravityAuthStatus(ctx, install, env, command.Timeout)
		statusRow := map[string]any{"kind": status.Kind}
		if status.Detail != "" {
			statusRow["detail"] = status.Detail
		}
		if status.Code != "" {
			statusRow["code"] = status.Code
		}
		if status.InstalledVersion != "" {
			statusRow["installedVersion"] = status.InstalledVersion
		}
		if status.RequiredVersion != "" {
			statusRow["requiredVersion"] = status.RequiredVersion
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
		usage, err := antigravityAccountUsage(ctx, install, env, command.Timeout)
		if err != nil {
			return fail(err)
		}
		payload := quotaPayload(usage)
		row := map[string]any{"runtimeId": RuntimeID, "accountUsage": payload}
		if err := writeJSONValue(out, []map[string]any{row}); err != nil {
			return fail(err)
		}
		return 0
	case "account login":
		return runAntigravityLoginCommand(ctx, spec, command, out, errOut)
	case "install":
		return runAntigravityInstallCommand(ctx, spec, command, out, errOut)
	}
	return fail(fmt.Errorf("oar: unsupported command %q", command.Name))
}

func isAntigravityAuthError(err error) bool {
	if err == nil {
		return false
	}
	var rpc *acpRPCError
	if errors.As(err, &rpc) && rpc.Code == -32000 {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "authentication required") ||
		strings.Contains(text, "please sign in") ||
		strings.Contains(text, "login required") ||
		strings.Contains(text, "not authenticated")
}

func runAntigravityInstallCommand(ctx context.Context, spec cli.Spec, _ cli.VirtualCommand, out, errOut io.Writer) int {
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
	script := "curl -fsSL " + installURL + " | bash"
	output, exit, err := runInstaller(ctx, spec.Env, script)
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
	_, _ = io.WriteString(errOut, "antigravity install failed: "+trimErrorDetail(output)+"\n")
	return 1
}

func runInstaller(ctx context.Context, env []string, script string) (string, int, error) {
	limit := defaultInstallCommandLimit
	runCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "sh", "-c", script) // #nosec G204 -- the installer script is fixed.
	if env != nil {
		cmd.Env = antigravityEnvironment(env)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var buffer lockedBuffer
	cmd.Stdout, cmd.Stderr = &buffer, &buffer
	err := cmd.Run()
	if err == nil {
		return buffer.String(), 0, nil
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return buffer.String(), ee.ExitCode(), nil
	}
	if runCtx.Err() != nil {
		return buffer.String(), -1, context.Cause(runCtx)
	}
	return buffer.String(), -1, err
}

func runAntigravityLoginCommand(ctx context.Context, spec cli.Spec, command cli.VirtualCommand, out, errOut io.Writer) int {
	install := detectInstallation(ctx, spec.Env)
	if install.Kind != "available" {
		_, _ = io.WriteString(errOut, "antigravity is not available on the selected Runner\n")
		return 1
	}
	timeout := loginDefaultTimeout
	if command.Timeout > 0 && command.Timeout != defaultCommandTimeout {
		timeout = command.Timeout
	}
	loginCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append([]string{"acp", "--login"}, antigravityStateArgs(spec.Env)...)
	cmd := exec.CommandContext(loginCtx, install.Command, args...) // #nosec G204 -- command is the resolved fixed agy executable.
	cmd.Dir = spec.CWD
	cmd.Env = antigravityEnvironment(spec.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_, _ = io.WriteString(errOut, trimErrorDetail(err.Error())+"\n")
		return 1
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_, _ = io.WriteString(errOut, trimErrorDetail(err.Error())+"\n")
		return 1
	}
	stop := func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	emittedURL := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if match := loginURLFullRegex.FindString(line); match != "" && !emittedURL {
			emittedURL = true
			if err := writeJSONLine(out, map[string]any{"event": map[string]any{
				"kind": "auth_url", "url": match, "instructions": authURLInstructions,
			}}); err != nil {
				stop()
				return 1
			}
			continue
		}
		if loginPromptRegex.MatchString(line) {
			_ = writeJSONLine(out, map[string]any{"prompt": map[string]any{
				"kind": "manual_code", "message": loginPromptMessage,
			}})
			stop()
			return 0
		}
	}
	err = cmd.Wait()
	if loginCtx.Err() != nil {
		return 1
	}
	if err == nil {
		status := antigravityAuthStatus(ctx, install, spec.Env, 20*time.Second)
		if status.Kind == "logged_in" {
			_ = writeJSONLine(out, map[string]any{"result": map[string]any{
				"runtimeId": RuntimeID, "result": map[string]any{"kind": "logged_in"},
			}})
			return 0
		}
		err = errors.New("agy acp --login exited without a login")
	}
	detail := trimErrorDetail(cmp.Or(stderr.String(), err.Error()))
	_ = writeJSONLine(out, map[string]any{"result": map[string]any{
		"runtimeId": RuntimeID, "error": detail,
		"result": map[string]any{"kind": "failed", "reason": detail},
	}})
	_, _ = io.WriteString(errOut, detail+"\n")
	return 1
}

func quotaPayload(usage Quota) map[string]any {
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
			if window.Scope != "" {
				item["scope"] = map[string]any{"kind": "models", "name": window.Scope}
			}
			windows = append(windows, item)
		}
		payload["windows"] = windows
		if usage.HasCredits {
			payload["credits"] = map[string]any{"available": usage.CreditsAvailable, "balance": usage.CreditsBalance}
		}
	}
	return payload
}
