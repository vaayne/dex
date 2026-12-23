package pluginhost

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/vault/vaulttest"
	"github.com/vaayne/dex/plugins/github"
)

func TestUserReviewDiffReadsOnlyTheBoundGitHubRevision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const secret = "synthetic-review-token"
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const origin = "api.github.com"
	const repo = "/repos/owner/repo"
	var seen atomic.Int32
	var mode atomic.Value
	mode.Store("")
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		if r.Method != http.MethodGet || r.Host != origin || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("review sent an unexpected request")
		}
		switch r.URL.Path {
		case repo + "/pulls/7":
			currentHead := head
			if mode.Load() == "stale" || mode.Load() == "moved" && seen.Load() == 3 {
				currentHead = base
			}
			fmt.Fprintf(w, `{"number":7,"state":"open","head":{"sha":%q},"base":{"sha":%q,"repo":{"full_name":"owner/repo"}}}`, currentHead, base)
		case repo + "/compare/" + base + "..." + head:
			if r.Header.Get("Accept") != "application/vnd.github.diff" {
				t.Error("review did not request a diff")
			}
			switch mode.Load() {
			case "oversized":
				fmt.Fprint(w, "diff --git "+strings.Repeat("x", maxReviewDiff))
			case "redirect":
				http.Redirect(w, r, githubReviewOrigin+repo+"/other", http.StatusFound)
			default:
				fmt.Fprintf(w, "diff --git a/file b/file\n+%s\n", secret)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	client := upstream.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	transport.TLSClientConfig.ServerName = "example.com"
	client.Transport = transport
	t.Cleanup(transport.CloseIdleConnections)
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	vault := vaulttest.Open(t, conn, dir)
	s, err := New(t.Context(), conn, nil, vault, dir, []Builtin{{Manifest: github.Manifest, Script: github.Script}}, client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Given a cited review from a subscription to the exact built-in package.
	if err := sqlc.New(conn).CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "bot", Name: "Bot", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	pkg := s.builtins["github"]
	exec(`INSERT INTO plugins(name, package, digest, manifest, sources_enabled) VALUES ('github', ?, ?, ?, 1)`,
		pkg.archive, pkg.view.Digest, string(pkg.manifest))
	exec(`INSERT INTO sources(id, plugin_name, name, enabled, config, bot_id, mode)
		VALUES ('source', 'github', 'GitHub', 1, '{"repository":"owner/repo"}', 'bot', 'realtime')`)
	exec(`INSERT INTO events(id, source_id, namespace, change_key, event_type, objects, revision, content, source_url, occurred_at, received_at, disposition)
		VALUES ('event','source','source:source','key','pull_request.review_requested','[{"type":"pull_request","key":"7"}]',?,'','https://github.com/owner/repo/pull/7',1,1,'unmatched')`, head)
	if err := vault.PutCredential(ctx, sqlc.New(conn), credentialName("source"), `{"token":"`+secret+`"}`); err != nil {
		t.Fatal(err)
	}

	// When the authorized research asks for the diff, the reflected token is redacted.
	diff, err := s.ReadReviewDiff(ctx, "bot", "source", "event")
	if err != nil || !strings.Contains(diff, "+[secret]") || strings.Contains(diff, secret) {
		t.Fatalf("expected a redacted diff, got length=%d err=%v", len(diff), err)
	}
	if seen.Load() != 3 {
		t.Fatalf("expected two PR checks and one pinned diff, got %d", seen.Load())
	}
	for _, tc := range []struct {
		mode     string
		requests int32
	}{
		{"stale", 1},
		{"moved", 3},
		{"oversized", 2},
		{"redirect", 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			mode.Store(tc.mode)
			seen.Store(0)
			if diff, err := s.ReadReviewDiff(ctx, "bot", "source", "event"); err == nil || diff != "" {
				t.Fatal("returned a diff from an unverifiable response")
			}
			if got := seen.Load(); got != tc.requests {
				t.Fatalf("got %d upstream requests, want %d", got, tc.requests)
			}
		})
	}
	seen.Store(0)

	// Then an invalid scope or injected path produces no upstream requests.
	for _, tc := range []struct {
		name, bot, source, event, change string
	}{
		{"other Bot", "other", "source", "event", ""},
		{"other Source", "bot", "other", "event", ""},
		{"injected URL", "bot", "source", "event", `UPDATE events SET source_url = 'https://evil.example/owner/repo/pull/7'`},
		{"injected PR", "bot", "source", "event", `UPDATE events SET source_url = 'https://github.com/owner/repo/pull/7', objects = '[{"type":"pull_request","key":"7?redirect=x"}]'`},
		{"moved repository", "bot", "source", "event", `UPDATE events SET objects = '[{"type":"pull_request","key":"7"}]'; UPDATE sources SET config = '{"repository":"owner/other"}'`},
		{"collect-only Source", "bot", "source", "event", `UPDATE sources SET config = '{"repository":"owner/repo"}', mode = 'collect'`},
		{"disabled Source", "bot", "source", "event", `UPDATE sources SET mode = 'realtime', enabled = 0`},
		{"other installed package", "bot", "source", "event", `UPDATE sources SET enabled = 1; UPDATE plugins SET digest = 'other'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.change != "" {
				exec(tc.change)
			}
			if _, err := s.ReadReviewDiff(ctx, tc.bot, tc.source, tc.event); err == nil || seen.Load() != 0 {
				t.Fatalf("out-of-scope read reached upstream or succeeded: %v, %v", seen.Load(), err)
			}
		})
	}
}
