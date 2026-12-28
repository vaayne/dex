package outbound

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
)

const maxDesktopAddresses = 8

func DesktopStatus(ctx context.Context) Desktop {
	status := Desktop{Supported: desktopSupported(), Hostname: localHostname()}
	if !status.Supported {
		status.Hint = "Remote desktop is not supported on this platform. Use a macOS, Windows, or Linux Runner."
		return status
	}
	status.Addresses = queryTailRemote(ctx)
	for _, address := range status.Addresses {
		if address.Kind == DesktopAddressTailnet {
			status.TailRemoteURL = address.URL
			break
		}
	}
	status.Running = len(status.Addresses) > 0
	if !status.Running {
		status.Hint = "Start TailRemote on this Runner and check `tailremote status`. " +
			"The Tailnet address needs Tailscale HTTPS; a LAN address needs Direct Network (`tailremote direct on`)."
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

// queryTailRemote reads the local Host addresses within one discovery deadline.
func queryTailRemote(ctx context.Context) []DesktopAddress {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "tailremote", "status")
	if runtime.GOOS == "darwin" && errors.Is(cmd.Err, exec.ErrNotFound) {
		cmd = exec.CommandContext(runCtx, "/Applications/TailRemote.app/Contents/MacOS/TailRemote", "status")
	}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	addresses, needsDirect := parseTailRemoteStatus(string(out), false)
	if runtime.GOOS != "linux" || !needsDirect || slices.ContainsFunc(addresses, func(address DesktopAddress) bool {
		return address.Kind == DesktopAddressDirect
	}) {
		return addresses
	}
	direct := exec.CommandContext(runCtx, cmd.Path, "direct", "status") //nolint:gosec // Reuse the executable resolved for the first status command.
	// Linux "status" uses the default control port. Query the same port
	// and prevent the CLI from reading saved credentials if the Host stops.
	direct.Env = append(direct.Environ(), "TAILREMOTE_HOST_PORT=", "TAILREMOTE_SETTINGS_PATH="+tailRemoteLiveSettingsPath())
	out, err = direct.Output()
	if err != nil {
		return addresses
	}
	extra, _ := parseTailRemoteStatus(string(out), true)
	return validatedDesktopAddresses(Desktop{Addresses: append(addresses, extra...)})
}

// TailRemote v2.5.1 reads local.key beside its settings file. Point the
// CLI at the directory itself to keep live authentication and reject
// settings reads, which require a regular file.
func tailRemoteLiveSettingsPath() string {
	if path := os.Getenv("TAILREMOTE_SETTINGS_PATH"); path != "" {
		if dir, _, ok := strings.CutLast(path, "/"); ok && dir != "" {
			return dir + "/."
		}
		// Keep the bare local.key lookup to avoid changing cwd permissions.
		return "."
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir + "/tailremote/."
	}
	if home := os.Getenv("HOME"); home != "" {
		return home + "/.config/tailremote/."
	}
	// With no config directory, keep the CLI from finding a key in its cwd.
	return os.DevNull + "/."
}

func parseTailRemoteStatus(out string, directOnly bool) (addresses []DesktopAddress, needsDirect bool) {
	running, enabled, inDirect, inList := false, false, false, false
	for line := range strings.Lines(out) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "Peers:") {
			break
		}
		key, value, _ := strings.Cut(trimmed, ":")
		value = strings.TrimSpace(value)
		switch {
		case key == "Direct" && !inDirect:
			enabled = (value == "enabled" || strings.HasPrefix(value, "enabled (")) &&
				!strings.Contains(value, "starts on next")
			if directOnly && !enabled {
				return nil, false
			}
			inDirect = enabled
			inList = false
		case inDirect && !inList && key == "Token":
			continue
		case inDirect && !inList && trimmed == "URLs:":
			inList = true
		case inDirect && strings.HasPrefix(trimmed, "- "):
			inList = true
			addresses = append(addresses, DesktopAddress{Kind: DesktopAddressDirect, URL: strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))})
		case directOnly:
			// A later section cannot add addresses to the local Direct list.
			return validatedDesktopAddresses(Desktop{Addresses: addresses}), false
		default:
			inDirect = false
			switch key {
			case "Status":
				running = value == "Running"
			case "URL":
				addresses = append(addresses, DesktopAddress{Kind: DesktopAddressTailnet, URL: value})
			}
		}
	}
	return validatedDesktopAddresses(Desktop{Addresses: addresses}), running && enabled
}

func validDesktopAddress(address DesktopAddress) bool {
	switch address.Kind {
	case DesktopAddressTailnet:
		return validViewerURL(address.URL)
	case DesktopAddressDirect:
		return validDirectViewerURL(address.URL)
	default:
		return false
	}
}

// The Tailnet address is a bare HTTPS origin: no credentials, query, or
// fragment ever applies to it.
func validViewerURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		(u.Path == "" || u.EscapedPath() == "/") && !strings.ContainsAny(raw, "?#")
}

// Direct links carry the host's bearer token, so only the two shapes the
// official host itself prints are accepted: a short-token path
// (`/t/<token>`) or a legacy single `?token=` query, on an IP-literal
// LAN/VPN address over plain HTTP. The token authenticates the viewing
// device directly with the host; Dex never logs it or shows it as text.
func validDirectViewerURL(raw string) bool {
	if strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if u.RawQuery == "" {
		for _, prefix := range []string{"/t/", "/T/"} {
			if token, ok := strings.CutPrefix(u.EscapedPath(), prefix); ok {
				return validDirectToken(token)
			}
		}
		return false
	}
	if u.EscapedPath() != "" && u.EscapedPath() != "/" {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 {
		return false
	}
	tokens := query["token"]
	return len(tokens) == 1 && validDirectToken(tokens[0])
}

func validDirectToken(token string) bool {
	if len(token) < 4 || len(token) > 128 {
		return false
	}
	for _, r := range token {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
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
	status.Addresses = validatedDesktopAddresses(status)
	status.TailRemoteURL = ""
	for _, address := range status.Addresses {
		if address.Kind == DesktopAddressTailnet {
			status.TailRemoteURL = address.URL
			break
		}
	}
	status.Running = status.Supported && len(status.Addresses) > 0
	if !status.Supported {
		status.Addresses = nil
		status.TailRemoteURL = ""
	}
	status.Hostname = usableHostname(status.Hostname)
	return status, nil
}

// validatedDesktopAddresses keeps only well-formed addresses a (possibly
// newer or older) agent reported, synthesizing the Tailnet entry from the
// legacy single-URL field when an old agent knows no structured list.
func validatedDesktopAddresses(status Desktop) []DesktopAddress {
	var addresses []DesktopAddress
	seen := map[DesktopAddress]bool{}
	for _, address := range status.Addresses {
		if !validDesktopAddress(address) || seen[address] || len(addresses) >= maxDesktopAddresses {
			continue
		}
		seen[address] = true
		addresses = append(addresses, address)
	}
	if len(addresses) == 0 && validViewerURL(status.TailRemoteURL) {
		addresses = append(addresses, DesktopAddress{Kind: DesktopAddressTailnet, URL: status.TailRemoteURL})
	}
	return addresses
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
