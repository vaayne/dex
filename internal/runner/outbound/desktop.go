package outbound

import (
	"bytes"
	"context"
	"io"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultDesktopPort is the VNC port of display :0, where both macOS Screen
// Sharing and typical headless VNC servers listen.
const DefaultDesktopPort = 5900

const (
	desktopProbeTimeout = 500 * time.Millisecond
	tailRemoteTimeout   = 3 * time.Second
)

var desktopURLPattern = regexp.MustCompile(`https?://[^\s\"'<>]+`)

// DesktopStatus probes the machine desktop live: whether the platform can serve
// a desktop at all, whether a VNC server answers on the loopback port with an
// RFB banner, and whether an externally installed tailremote reports a URL.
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
	status := Desktop{Supported: desktopSupported(), Port: DefaultDesktopPort}
	if !status.Supported {
		status.Hint = "Remote desktop is not supported on this platform. Use a macOS, Windows, or Linux Runner."
		return status
	}
	if banner := probeVNC(ctx, DefaultDesktopPort); banner {
		status.Running = true
	} else {
		status.Hint = desktopHint()
	}
	if withTailRemote {
		status.TailRemoteURL = probeTailRemote(ctx)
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

func desktopHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "No VNC server answered on port 5900. Enable Screen Sharing in System Settings > General > Sharing, then try again."
	case "windows":
		return "No VNC server answered on port 5900. Install and start a VNC server (such as TightVNC) listening on port 5900, then try again."
	default:
		return "No VNC server answered on port 5900. Start one on the loopback port, for example Xvfb with x11vnc -localhost, or wayvnc, then try again."
	}
}

// probeVNC dials the loopback port and reports whether the peer speaks RFB.
func probeVNC(ctx context.Context, port int) bool {
	dialCtx, cancel := context.WithTimeout(ctx, desktopProbeTimeout)
	defer cancel()
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(dialCtx, "tcp", vncAddress(port))
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(desktopProbeTimeout))
	banner := make([]byte, 12)
	if _, err := io.ReadFull(conn, banner); err != nil {
		return false
	}
	return strings.HasPrefix(string(banner), "RFB ")
}

func vncAddress(port int) string {
	return net.JoinHostPort("127.0.0.1", itoa(port))
}

// validVNCPort bounds forwarding to the VNC display range, so a compromised or
// mistaken control side cannot turn the tunnel into arbitrary local forwarding.
func validVNCPort(port int) bool {
	return port >= 5900 && port <= 5999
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

// probeTailRemote asks an externally installed tailremote companion for its URL.
// Dex never bundles tailremote: it only reads the address the tool itself
// reports, and offers it as an optional external link. The answer is cached
// briefly so status polling does not run the companion every few seconds.
func probeTailRemote(ctx context.Context) string {
	tailRemoteCache.mu.Lock()
	if time.Since(tailRemoteCache.at) < tailRemoteCacheTTL {
		url := tailRemoteCache.url
		tailRemoteCache.mu.Unlock()
		return url
	}
	tailRemoteCache.mu.Unlock()

	url := queryTailRemote(ctx)

	if url != "" {
		tailRemoteCache.mu.Lock()
		tailRemoteCache.url = url
		tailRemoteCache.at = time.Now()
		tailRemoteCache.mu.Unlock()
	}
	return url
}

var tailRemoteCache struct {
	mu  sync.Mutex
	url string
	at  time.Time
}

const tailRemoteCacheTTL = time.Minute

func queryTailRemote(ctx context.Context) string {
	path, err := exec.LookPath("tailremote")
	if err != nil {
		return ""
	}
	runCtx, cancel := context.WithTimeout(ctx, tailRemoteTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, path, "status").Output() //nolint:gosec // Companion tool chosen by the machine owner.
	if err != nil {
		return ""
	}
	match := desktopURLPattern.FindAll(bytes.TrimSpace(out), -1)
	if len(match) == 0 {
		return ""
	}
	return string(match[0])
}
