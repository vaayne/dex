package outbound

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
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

// queryTailRemote reads the addresses `tailremote status` reports on this
// machine: the Tailnet HTTPS URL, then any Direct LAN/VPN URLs listed under
// the `Direct: enabled` section. Peer URLs elsewhere in the output are not
// this host's addresses and are ignored. Linux hosts report no Direct URLs,
// so they yield at most the Tailnet address.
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
	return parseTailRemoteStatus(string(out))
}

func parseTailRemoteStatus(out string) []DesktopAddress {
	var addresses []DesktopAddress
	seen := map[DesktopAddress]bool{}
	add := func(kind, raw string) {
		address := DesktopAddress{Kind: kind, URL: raw}
		if !validDesktopAddress(address) || seen[address] || len(addresses) >= maxDesktopAddresses {
			return
		}
		seen[address] = true
		addresses = append(addresses, address)
	}
	inDirect := false
	for line := range strings.Lines(out) {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "URL:"):
			inDirect = false
			raw, _ := strings.CutPrefix(trimmed, "URL:")
			add(DesktopAddressTailnet, strings.TrimSpace(raw))
		case strings.HasPrefix(trimmed, "Direct:"):
			inDirect = strings.Contains(trimmed, "enabled") && !strings.Contains(trimmed, "disabled")
		case inDirect && strings.HasPrefix(trimmed, "- "):
			add(DesktopAddressDirect, strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
		case inDirect && trimmed != "":
			inDirect = false
		}
	}
	return addresses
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
