package outbound

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"
)

func DesktopStatus(ctx context.Context) Desktop {
	status := Desktop{Supported: desktopSupported(), Hostname: localHostname()}
	if !status.Supported {
		status.Hint = "Remote desktop is not supported on this platform. Use a macOS, Windows, or Linux Runner."
		return status
	}
	status.TailRemoteURL = queryTailRemote(ctx)
	status.Running = status.TailRemoteURL != ""
	if !status.Running {
		status.Hint = "Start TailRemote on this Runner and check tailremote status."
	}
	return status
}

func desktopSupported() bool {
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
		return true
	default:
		return false
	}
}

func queryTailRemote(ctx context.Context) string {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "tailremote", "status")
	if runtime.GOOS == "darwin" && errors.Is(cmd.Err, exec.ErrNotFound) {
		cmd = exec.CommandContext(runCtx, "/Applications/TailRemote.app/Contents/MacOS/TailRemote", "status")
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(out)) {
		if raw, ok := strings.CutPrefix(strings.TrimSpace(line), "URL:"); ok && validViewerURL(strings.TrimSpace(raw)) {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

// Direct links contain bearer credentials. Only expose a bare HTTPS origin.
func validViewerURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		(u.Path == "" || u.EscapedPath() == "/") && !strings.ContainsAny(raw, "?#")
}

// DesktopStatus asks the machine for its live desktop status.
func (c *Client) DesktopStatus(ctx context.Context) (Desktop, error) {
	var status Desktop
	if !c.Info().HasCapability(CapDesktopStatus) {
		return Desktop{Hint: "Update dex-agent on this Runner to enable remote desktop."}, nil
	}
	if err := c.Call(ctx, MethodDesktopStatus, &PathParams{}, &status); err != nil {
		return Desktop{}, err
	}
	if !validViewerURL(status.TailRemoteURL) {
		status.TailRemoteURL = ""
		status.Running = false
	}
	status.Hostname = usableHostname(status.Hostname)
	return status, nil
}

func localHostname() string {
	hostname, err := os.Hostname()
	if err != nil {
		return ""
	}
	return usableHostname(hostname)
}

// usableHostname drops names that cannot travel safely in a status reply or
// a user-agent token: blanks, whitespace or control characters, and anything
// longer than a DNS name.
func usableHostname(hostname string) string {
	hostname = strings.TrimSpace(hostname)
	if hostname == "" || len(hostname) > 253 || strings.ContainsFunc(hostname, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return ""
	}
	return hostname
}
