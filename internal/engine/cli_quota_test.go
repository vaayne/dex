package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/internal/durable/env/node"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func newCLIRunner(t *testing.T, loginPath string) *runner.Manager {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	now := time.Now().UnixMilli()
	if _, err := q.CreateRunner(t.Context(), sqlc.CreateRunnerParams{
		ID: "remote", Name: "Remote", Kind: string(runner.KindRunner), Config: "{}", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: t.TempDir(), Queries: q})
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
		if err != nil {
			return
		}
		_ = mgr.Runners().Accept(r.Context(), "remote", token, c)
	}))
	t.Cleanup(server.Close)
	code, err := mgr.Runners().IssueCode(t.Context(), "remote")
	if err != nil {
		t.Fatal(err)
	}
	token, err := mgr.Runners().Enroll(t.Context(), "remote", code)
	if err != nil {
		t.Fatal(err)
	}
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	header := http.Header{"Authorization": []string{"Bearer " + token}}
	socket, _, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: header, Subprotocols: []string{outbound.Version}}) //nolint:bodyclose
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = outbound.ServeWithInfo(context.WithoutCancel(t.Context()), socket, node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: work}), outbound.Ready{CLIHostKey: "remote-host"}, loginPath)
	}()
	t.Cleanup(func() {
		_ = socket.CloseNow()
		<-served
	})
	if _, err := mgr.Runners().WaitConnection(t.Context(), "remote"); err != nil {
		t.Fatal(err)
	}

	return mgr
}

func TestUserIgnoresExpiredQuotaDuringProbeBackoff(t *testing.T) {
	t.Parallel()
	checked := time.Date(2026, time.December, 25, 8, 0, 0, 0, time.UTC)
	var cache quotaCache
	cache.record(CLIQuota{
		Supported: true,
		Windows:   []CLIQuotaWindow{{UsedPercent: 100, ResetsAt: checked.Add(time.Hour).Format(time.RFC3339)}},
	}, nil, checked.UnixMilli())
	now := checked.Add(10 * time.Minute)
	cache.record(CLIQuota{}, errors.New("probe failed"), now.UnixMilli())
	if !cache.fresh(now.UnixMilli(), "current") {
		t.Fatal("expected the quota provider to be in backoff")
	}
	if reason := cache.snapshot.Blocked(now, 95); reason != "" {
		t.Fatalf("an expired quota report blocked the next turn: %s", reason)
	}
	if reason := cache.snapshot.Blocked(now.Add(-time.Millisecond), 95); reason == "" {
		t.Fatal("a still-current 100% quota report did not block the turn")
	}
}

func TestUserKeepsFreshAccountLimitAfterAWindowResets(t *testing.T) {
	t.Parallel()
	checked := time.Date(2026, time.December, 25, 10, 1, 0, 0, time.UTC)
	now := checked.Add(time.Minute)
	q := CLIQuota{
		Supported: true, RateLimited: true, CheckedAt: checked.UnixMilli(),
		Windows: []CLIQuotaWindow{
			{Label: "Model", UsedPercent: 100, ResetsAt: checked.Add(-time.Minute).Format(time.RFC3339)},
			{Label: "Account", UsedPercent: 20},
		},
	}
	if got := q.Blocked(now, 95); got != "account quota is exhausted" {
		t.Errorf("fresh account limit = %q", got)
	}
	if got := q.Blocked(checked.Add(currentQuotaTTL), 95); got != "" {
		t.Errorf("expired account limit = %q", got)
	}
	q.RateLimited = false
	if got := q.Blocked(now, 95); got != "" {
		t.Errorf("reset window without account limit = %q", got)
	}
}

func TestUserQuotaThresholdIncludesExactRatios(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for _, tc := range []struct {
		threshold    int
		equal, below string
	}{
		{29, "0.29", "0.289999"},
		{57, "0.57", "0.569999"},
		{58, "0.58", "0.579999"},
	} {
		for _, ratio := range []string{tc.equal, tc.below} {
			var account oarAccount
			if err := json.Unmarshal([]byte(`{"kind":"available","windows":[{"usedRatio":`+ratio+`}]}`), &account); err != nil {
				t.Fatal(err)
			}
			q, err := parseOARQuota(account, false)
			if err != nil {
				t.Fatal(err)
			}
			q.CheckedAt = now.UnixMilli()
			if got := q.Blocked(now, tc.threshold); (got != "") != (ratio == tc.equal) {
				t.Errorf("threshold %d, used ratio %s: %q", tc.threshold, ratio, got)
			}
		}
	}
}
