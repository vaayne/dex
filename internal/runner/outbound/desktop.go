package outbound

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// DefaultDesktopPort is the VNC port of display :0, where both macOS Screen
// Sharing and typical headless VNC servers listen.
const DefaultDesktopPort = 5900

const (
	tailRemoteTimeout = 3 * time.Second
)

var desktopURLPattern = regexp.MustCompile(`https?://[^\s\"'<>]+`)

func DesktopStatus(ctx context.Context) Desktop {
	return desktopStatus(ctx, true)
}

// desktopSnapshot is the light probe reported in Ready at connect time; the
// tailremote companion is only consulted on live status requests, so a slow
// companion cannot delay the session.
func desktopSnapshot(ctx context.Context) Desktop {
	return desktopStatus(ctx, false)
}

func desktopStatus(ctx context.Context, withTailRemote bool) Desktop {
	status := Desktop{Supported: desktopSupported()}
	if !status.Supported {
		status.Hint = "Remote desktop is not supported on this platform. Use a macOS, Windows, or Linux Runner."
		return status
	}
	if withTailRemote {
		status.TailRemoteURL = queryTailRemote(ctx)
		status.Running = status.TailRemoteURL != ""
		if !status.Running {
			status.Hint = "Start TailRemote on this Runner and check tailremote status."
		}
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

func vncAddress(port int) string {
	return net.JoinHostPort("127.0.0.1", itoa(port))
}

// The local TailRemote build accepts no legacy stream ports.
func validVNCPort(int) bool {
	return false
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

func queryTailRemote(ctx context.Context) string {
	runCtx, cancel := context.WithTimeout(ctx, tailRemoteTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "tailremote", "status")
	if runtime.GOOS == "darwin" && errors.Is(cmd.Err, exec.ErrNotFound) {
		cmd = exec.CommandContext(runCtx, "/Applications/TailRemote.app/Contents/MacOS/TailRemote", "status")
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	direct := false
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Direct:") {
			direct = strings.Contains(line, "enabled")
			continue
		}
		if direct && !strings.HasPrefix(line, "- ") {
			direct = false
		}
		if !strings.HasPrefix(line, "URL:") && !direct {
			continue
		}
		raw := desktopURLPattern.FindString(line)
		u, err := url.Parse(raw)
		if err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || direct && u.Query().Has("token")) {
			return raw
		}
	}
	return ""
}
