package outbound_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func TestUserSeesRunnerDesktopStatus(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Supported {
		t.Fatalf("desktop not supported on this platform: %+v", status)
	}
	if status.Running {
		t.Fatal("desktop reported running without TailRemote")
	}
	if status.Hint == "" {
		t.Fatal("no hint describing how to enable the desktop server")
	}
}

func TestUserSeesRunningDesktopAndTailRemoteLink(t *testing.T) {
	// Given a companion tailremote binary that reports a running desktop URL.
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'URL:       https://runner.example.ts.net:7443/'\n"
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running {
		t.Fatal("expected TailRemote")
	}
	if !strings.Contains(status.TailRemoteURL, "https://runner.example.ts.net:7443") {
		t.Fatal("unexpected Viewer URL")
	}
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if status.Hostname != hostname {
		t.Fatalf("desktop hostname = %q, want this machine %q", status.Hostname, hostname)
	}
}

func TestUserDesktopStatusDropsUnusableRunnerHostname(t *testing.T) {
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), wireHandler(func(callCtx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
			if req.Method != outbound.MethodDesktopStatus {
				return
			}
			status := outbound.Desktop{Supported: true, Running: true, Hostname: "bad\nhost name", TailRemoteURL: "https://runner.example.ts.net:7443/"}
			_ = conn.Reply(callCtx, req.ID, &status)
		}))
		defer func() { _ = conn.Close() }()
		_ = conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Capabilities: []string{outbound.CapDesktopStatus}})
		<-conn.DisconnectNotify()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Hostname != "" {
		t.Fatalf("unusable hostname reached the server: %q", status.Hostname)
	}
	if !status.Running || status.TailRemoteURL == "" {
		t.Fatalf("valid desktop fields lost with the bad hostname: %+v", status)
	}
}

func TestUserChoosesBetweenTailnetAndDirectDesktopAddresses(t *testing.T) {
	// Given a host reporting both a Tailscale HTTPS URL and Direct LAN URLs,
	// plus a peer URL that must never be mistaken for this host's address.
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'Status:   Ready'\n" +
		"echo 'URL:      https://runner.example.ts.net:7443/'\n" +
		"echo 'Direct:   enabled (port 7444)'\n" +
		"echo '  - http://192.168.1.42:7444/t/A3K9M7'\n" +
		"echo '  - http://192.168.1.42:7444/t/A3K9M7'\n" +
		"echo 'Displays: none'\n" +
		"echo 'Peers:'\n" +
		"echo '  macbook (online): https://macbook.example.ts.net:7443'\n"
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []outbound.DesktopAddress{
		{Kind: outbound.DesktopAddressTailnet, URL: "https://runner.example.ts.net:7443/"},
		{Kind: outbound.DesktopAddressDirect, URL: "http://192.168.1.42:7444/t/A3K9M7"},
	}
	if len(status.Addresses) != len(want) {
		t.Fatalf("desktop addresses = %+v, want %+v", status.Addresses, want)
	}
	for i := range want {
		if status.Addresses[i] != want[i] {
			t.Fatalf("desktop address %d = %+v, want %+v", i, status.Addresses[i], want[i])
		}
	}
	if !status.Running || status.TailRemoteURL != want[0].URL {
		t.Fatalf("status = %+v, want running with the Tailnet URL as the legacy field", status)
	}
}

func TestUserSeesDirectDesktopWhenTailnetURLUnavailable(t *testing.T) {
	// Given a Direct-only host: no Tailscale HTTPS URL, legacy token link.
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo 'Status:   Action required'\n" +
		"echo 'URL:      (unavailable)'\n" +
		"echo 'Direct:   enabled (port 7444)'\n" +
		"echo '  - http://192.168.1.42:7444/?token=0123456789abcdef0123456789abcdef'\n"
	if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	client, _ := connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || status.TailRemoteURL != "" || len(status.Addresses) != 1 ||
		status.Addresses[0].Kind != outbound.DesktopAddressDirect ||
		!strings.Contains(status.Addresses[0].URL, "token=") {
		t.Fatalf("status = %+v, want one Direct address and no legacy Tailnet URL", status)
	}
}

func TestUserDiscoversWaylandDesktopAddresses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux split status output")
	}

	// Given the Linux CLI status and Direct status formats from TailRemote v2.5.1.
	const tailnet = "https://runner.example.ts.net:7443/"
	const direct = "http://192.0.2.42:7444/t/FIXTURE"
	const vpn = "http://198.51.100.42:7444/t/FIXTURE"
	primary := "TailRemote 2.5.1 (linux/wayland)\nStatus:     Running\nURL:        %s\nDirect:     %s\nDisplays:   none\nSessions:   none"
	supplement := "Direct:   enabled (port 7444)\nToken:    FIXTURE\nURLs:\n  - " + direct + "\n  - " + direct + "\n  - " + vpn
	tail := outbound.DesktopAddress{Kind: outbound.DesktopAddressTailnet, URL: tailnet}
	lan := outbound.DesktopAddress{Kind: outbound.DesktopAddressDirect, URL: direct}
	other := outbound.DesktopAddress{Kind: outbound.DesktopAddressDirect, URL: vpn}
	for _, tc := range []struct {
		name, status, directStatus, after string
		want                              []outbound.DesktopAddress
	}{
		{"both networks", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), supplement, "", []outbound.DesktopAddress{tail, lan, other}},
		{"Direct only", fmt.Sprintf(primary, "(unavailable)", "enabled (port 7444)"), supplement, "", []outbound.DesktopAddress{lan, other}},
		{"settings file in working directory", fmt.Sprintf(primary, "(unavailable)", "enabled (port 7444)"), supplement, "", []outbound.DesktopAddress{lan, other}},
		{"Tailnet only", fmt.Sprintf(primary, tailnet, "disabled"), supplement, "", []outbound.DesktopAddress{tail}},
		{"old CLI", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), supplement, "exit 1", []outbound.DesktopAddress{tail}},
		{"offline config", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), strings.Replace(supplement, "7444)", "7444; starts on next `tailremote start`)", 1), "", []outbound.DesktopAddress{tail}},
		{"Host disappears", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), supplement, "", []outbound.DesktopAddress{tail}},
		{"no live host", "Status: Not running\nDirect: enabled (port 7444)", supplement, "", nil},
		{"peer only", "Status: Running\nPeers:\n  URL: " + tailnet + "\n  Direct: enabled (port 7444)", supplement, "", nil},
		{"disabled supplement", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), strings.Replace(supplement, "enabled", "disabled", 1), "", []outbound.DesktopAddress{tail}},
		{"later sections", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), "Direct: enabled (port 7444)\nURLs:\n  - " + direct + "\nPeers:\n  - " + vpn + "\n  URL: https://peer.example.ts.net/", "", []outbound.DesktopAddress{tail, lan}},
		{"invalid address", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), "Direct: enabled (port 7444)\nURLs:\n  - http://127.0.0.1:7444/t/FIXTURE\n  - http://192.0.2.42:7444/t/FIXTURE#fragment", "", []outbound.DesktopAddress{tail}},
		{"timed out", fmt.Sprintf(primary, tailnet, "enabled (port 7444)"), supplement, "exec /bin/sleep 30", []outbound.DesktopAddress{tail}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			directPrefix := ""
			if tc.name == "Host disappears" {
				// The CLI can fall back to saved settings without an offline marker.
				directPrefix = `[ -f "$TAILREMOTE_SETTINGS_PATH" ] || exit 0`
			}
			settings := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(settings, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "local.key"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.name == "settings file in working directory" {
				t.Chdir(dir)
				settings = "settings.json"
				// A bare settings filename must keep the CLI's bare key lookup.
				directPrefix = `[ "$TAILREMOTE_SETTINGS_PATH" = "." ] || exit 1`
			}
			t.Setenv("TAILREMOTE_SETTINGS_PATH", settings)
			t.Setenv("TAILREMOTE_HOST_PORT", "7552")
			script := fmt.Sprintf(`#!/bin/sh
case "$*" in
status)
cat <<'PRIMARY'
%s
PRIMARY
;;
"direct status")
[ -z "$TAILREMOTE_HOST_PORT" ] || exit 1
[ -f "$(dirname "$TAILREMOTE_SETTINGS_PATH")/local.key" ] || exit 1
%s
cat <<'DIRECT'
%s
DIRECT
%s
;;
*) exit 2 ;;
esac
`, tc.status, directPrefix, tc.directStatus, tc.after)
			if err := os.WriteFile(filepath.Join(dir, "tailremote"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

			// When Local and a connected outbound Runner report their desktop.
			local := outbound.DesktopStatus(t.Context())
			client, _ := connect(t)
			remote, err := client.DesktopStatus(t.Context())
			if err != nil {
				t.Fatal(err)
			}

			// Then both entry points report only the expected addresses.
			for _, got := range []struct {
				name   string
				status outbound.Desktop
			}{{"Local", local}, {"outbound", remote}} {
				if !slices.Equal(got.status.Addresses, tc.want) || got.status.Running != (len(tc.want) != 0) {
					t.Errorf("%s: got %d desktop addresses, want %d with the expected kinds and URLs", got.name, len(got.status.Addresses), len(tc.want))
				}
			}
		})
	}
}

func TestUserDesktopStatusDropsInvalidAddressesAndSynthesizesLegacyURL(t *testing.T) {
	// Given an agent replying with malformed addresses.
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), wireHandler(func(callCtx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
			if req.Method != outbound.MethodDesktopStatus {
				return
			}
			status := outbound.Desktop{Supported: true, Running: true, Addresses: []outbound.DesktopAddress{
				{Kind: outbound.DesktopAddressDirect, URL: "https://192.168.1.42:7444/t/A3K9M7"},
				{Kind: outbound.DesktopAddressDirect, URL: "http://192.168.1.42:7444/t/A3K9M7#frag"},
				{Kind: outbound.DesktopAddressDirect, URL: "http://192.168.1.42:7444/?token=x&admin=1"},
				{Kind: outbound.DesktopAddressDirect, URL: "http://runner.example.ts.net:7444/t/A3K9M7"},
				{Kind: outbound.DesktopAddressDirect, URL: "http://127.0.0.1:7444/t/A3K9M7"},
				{Kind: outbound.DesktopAddressTailnet, URL: "https://user@runner.example.ts.net:7443/"},
				{Kind: "carrier-pigeon", URL: "https://runner.example.ts.net:7443/"},
			}}
			_ = conn.Reply(callCtx, req.ID, &status)
		}))
		defer func() { _ = conn.Close() }()
		_ = conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Capabilities: []string{outbound.CapDesktopStatus}})
		<-conn.DisconnectNotify()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Running || len(status.Addresses) != 0 {
		t.Fatalf("invalid addresses survived: %+v", status)
	}
}

func TestUserDesktopStatusKeepsLegacyURLFromOldAgent(t *testing.T) {
	// Given an older agent that reports only the single TailRemoteURL.
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), wireHandler(func(callCtx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
			if req.Method != outbound.MethodDesktopStatus {
				return
			}
			status := outbound.Desktop{Supported: true, Running: true, TailRemoteURL: "https://runner.example.ts.net:7443/"}
			_ = conn.Reply(callCtx, req.ID, &status)
		}))
		defer func() { _ = conn.Close() }()
		_ = conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Capabilities: []string{outbound.CapDesktopStatus}})
		<-conn.DisconnectNotify()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Addresses) != 1 || status.Addresses[0].Kind != outbound.DesktopAddressTailnet ||
		status.Addresses[0].URL != "https://runner.example.ts.net:7443/" {
		t.Fatalf("status = %+v, want the legacy URL kept as a Tailnet address", status)
	}
}

type discardStreamHandler struct{}

func (discardStreamHandler) Handle(_ context.Context, _ *jsonrpc2.Conn, _ *jsonrpc2.Request) {}

func TestUserGetsUpgradeHintFromOldAgentWithoutTailRemote(t *testing.T) {
	client, _ := connectWith(t, func(ctx context.Context, socket *websocket.Conn, _ string) {
		conn := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, socket), discardStreamHandler{})
		defer func() { _ = conn.Close() }()
		// An old agent: ready with no capabilities.
		_ = conn.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64"})
		<-conn.DisconnectNotify()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	status, err := client.DesktopStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Supported || !strings.Contains(status.Hint, "Update dex-agent") {
		t.Fatalf("status = %+v, want unsupported with update hint", status)
	}
}
