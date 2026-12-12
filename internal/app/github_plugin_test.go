package app_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json/jsontext"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

// fakeGitHubAPI serves the review list of one PR. It stands in for api.github.com.
type fakeGitHubAPI struct {
	mu       sync.Mutex
	auth     []string
	reviews  string
	requests int
}

func (f *fakeGitHubAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	if r.URL.Path != "/repos/acme/widgets/pulls/7/reviews" || r.URL.Query().Get("page") != "1" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(f.reviews))
}

func (f *fakeGitHubAPI) seen() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests, slices.Clone(f.auth)
}

// githubAPIClient connects requests for https://api.github.com to the local fake.
func githubAPIClient(t *testing.T, srv *httptest.Server) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	var dialer net.Dialer
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func TestUserTracksAGitHubReviewOnceByWebhookAndPoll(t *testing.T) {
	t.Parallel()
	const accessToken = "test-github-plugin-access-token"
	const hookSecret = "synthetic-github-hook-secret-000000000"
	const apiToken = "synthetic-github-api-token"
	review := `{"id":501,"user":{"login":"octo"},"author_association":"MEMBER","state":"APPROVED","body":"Ship it","commit_id":"abc123","submitted_at":"2026-11-21T03:00:00Z","html_url":"https://github.com/acme/widgets/pull/7#pullrequestreview-501"}`
	pending := `{"id":502,"user":{"login":"octo"},"author_association":"MEMBER","state":"PENDING","body":"","commit_id":"abc123","html_url":"https://github.com/acme/widgets/pull/7"}`
	fake := &fakeGitHubAPI{reviews: "[" + review + "," + pending + "]"}
	upstream := httptest.NewTLSServer(fake)
	t.Cleanup(upstream.Close)

	// Given a workspace with the built-in GitHub plugin offered for install.
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir, Token: accessToken, PluginHTTPClient: githubAPIClient(t, upstream), PluginPollCheck: 50 * time.Millisecond})
	conn := controlWriteDB(t, dataDir)
	admin := func(method, path string, body, out any, want int) {
		t.Helper()
		pluginRequest(t, d, method, path, accessToken, body, out, want)
	}
	var list api.PluginList
	admin(http.MethodGet, pluginSettings, nil, &list, http.StatusOK)
	i := slices.IndexFunc(list.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "github" })
	if i < 0 {
		t.Fatalf("the GitHub plugin is not offered: %+v", list.Builtins)
	}
	pkg := list.Builtins[i]
	if !slices.Equal(pkg.Permissions.Origins, []string{"https://api.github.com"}) || len(pkg.Permissions.Events["review.submitted"].May) != 1 || len(pkg.Permissions.Events["check_suite.completed"].May) != 0 {
		t.Fatalf("the Owner must see the network origin and the event rights: %+v", pkg.Permissions)
	}

	// When the Owner confirms the permissions and adds a Source for one repository and PR.
	admin(http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Builtin: new("github"), Digest: pkg.Digest, Permissions: jsontext.Value(taskJSON(t, pkg.Permissions))}, nil, http.StatusOK)
	admin(http.MethodPut, pluginSettings+"/github/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	sources := pluginSettings + "/github/sources"
	settings := api.PluginSourceSettings{Name: "Widgets", Config: api.PluginConfig{"repository": "acme/widgets", "pulls": []int{7}}, HoldUnmatched: true}
	var source api.PluginSource
	admin(http.MethodPost, sources, settings, &source, http.StatusCreated)
	path := sources + "/" + source.Id
	admin(http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": hookSecret}, nil, http.StatusNoContent)
	admin(http.MethodPut, path+"/secrets/token", map[string]string{"value": apiToken}, nil, http.StatusNoContent)
	settings.Enabled = true
	admin(http.MethodPut, path, settings, nil, http.StatusOK)

	// And GitHub sends the same review by webhook while Dex also polls it.
	reviewHook := `{"action":"submitted","repository":{"id":10,"full_name":"acme/widgets"},"pull_request":{"number":7},"review":` + review + `}`
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-1", "pull_request_review", reviewHook, http.StatusNoContent)
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-1", "pull_request_review", reviewHook, http.StatusNoContent)
	githubPluginDelivery(t, d, source.HookPath, "wrong-secret", "delivery-2", "pull_request_review", reviewHook, http.StatusUnauthorized)
	suite := `{"action":"completed","repository":{"id":10,"full_name":"acme/widgets","html_url":"https://github.com/acme/widgets"},"check_suite":{"id":900,"head_sha":"abc123","conclusion":"success","updated_at":"2026-11-21T04:00:00Z","app":{"slug":"ci"},"pull_requests":[{"number":7,"base":{"repo":{"id":10}}}]}}`
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-3", "check_suite", suite, http.StatusNoContent)
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-4", "ping", `{"zen":"Keep it simple."}`, http.StatusNoContent)

	// Then Dex records the review once, with its upstream author, and keeps the CI result as record-only.
	namespace := "github/" + source.Id
	deadline := time.Now().Add(20 * time.Second)
	for count(t, conn, "SELECT count(*) FROM event_receipts WHERE namespace = ? AND receipt_key = 'pull:review:501'", namespace) == 0 {
		if time.Now().After(deadline) {
			requests, _ := fake.seen()
			var last string
			_ = conn.QueryRowContext(t.Context(), "SELECT last_error FROM plugin_sources WHERE id = ?", source.Id).Scan(&last)
			t.Fatalf("the poll did not commit the review page: %d API requests, last error %q", requests, last)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := count(t, conn, "SELECT count(*) FROM events WHERE namespace = ? AND event_type = 'review.submitted'", namespace); n != 1 {
		t.Fatalf("webhook and poll recorded the review %d times", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM events WHERE namespace = ? AND event_type = 'review.submitted' AND author_login = 'octo' AND author_association = 'MEMBER' AND change_key = 'review:501'", namespace); n != 1 {
		t.Fatal("the review lost its author or change key")
	}
	if n := count(t, conn, "SELECT count(*) FROM events WHERE namespace = ? AND event_type = 'check_suite.completed'", namespace); n != 1 {
		t.Fatalf("want one check suite Event, got %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM events WHERE namespace = ?", namespace); n != 2 {
		t.Fatalf("a pending review, a ping, or a bad signature wrote an Event: %d Events", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM event_holds JOIN events ON events.id = event_holds.event_id WHERE events.namespace = ?", namespace); n != 1 {
		t.Fatalf("only the trusted review may wait on Board, got %d holds", n)
	}
	if _, auth := fake.seen(); len(auth) == 0 || auth[0] != "Bearer "+apiToken {
		t.Fatalf("the poll did not use the Source token: %q", auth)
	}

	// When the Owner attaches the held review of PR 7 to one Task and a later review of PR 8 to another.
	attach := func(title string) {
		t.Helper()
		var held api.ListHeldEvents200JSONResponse
		admin(http.MethodGet, "/api/events/held", nil, &held, http.StatusOK)
		if len(held.Events) != 1 || held.Events[0].EventType != "review.submitted" {
			t.Fatalf("want one held review, got %+v", held.Events)
		}
		var task api.TaskSummary
		admin(http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": title}, &task, http.StatusCreated)
		admin(http.MethodPost, "/api/events/held/"+held.Events[0].Id+"/attach", map[string]string{"botId": "default", "taskId": task.Id}, nil, http.StatusNoContent)
	}
	attach("Ship PR 7")
	pr8 := strings.NewReplacer(`"id":501`, `"id":601`, "pull/7", "pull/8").Replace(review)
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-5", "pull_request_review", `{"action":"submitted","repository":{"id":10,"full_name":"acme/widgets"},"pull_request":{"number":8},"review":`+pr8+`}`, http.StatusNoContent)
	attach("Ship PR 8")

	// And CI finishes for both PRs, and an outside author reviews PR 9.
	both := strings.NewReplacer(`"id":900`, `"id":901`, `{"number":7,"base":{"repo":{"id":10}}}`, `{"number":7,"base":{"repo":{"id":10}}},{"number":8,"base":{"repo":{"id":10}}}`).Replace(suite)
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-6", "check_suite", both, http.StatusNoContent)
	outside := strings.NewReplacer(`"id":501`, `"id":701`, `"MEMBER"`, `"NONE"`, "pull/7", "pull/9").Replace(review)
	githubPluginDelivery(t, d, source.HookPath, hookSecret, "delivery-7", "pull_request_review", `{"action":"submitted","repository":{"id":10,"full_name":"acme/widgets"},"pull_request":{"number":9},"review":`+outside+`}`, http.StatusNoContent)

	// Then Dex records both, and neither the CI conflict nor the outside review goes to Board.
	if n := count(t, conn, "SELECT count(*) FROM events WHERE namespace = ? AND (change_key LIKE 'check_suite:901:%' OR change_key = 'review:701')", namespace); n != 2 {
		t.Fatalf("want the CI result and the outside review recorded, got %d", n)
	}
	var held api.ListHeldEvents200JSONResponse
	admin(http.MethodGet, "/api/events/held", nil, &held, http.StatusOK)
	if len(held.Events) != 0 || held.Total != 0 {
		t.Fatalf("a record-only GitHub Event must not go to Board: %+v", held.Events)
	}
}

func githubPluginDelivery(t *testing.T, d *dex, path, secret, delivery, kind, body string, want int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, d.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	req.Header.Set("X-GitHub-Delivery", delivery)
	req.Header.Set("X-GitHub-Event", kind)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	res, err := (&http.Client{Transport: d.srv.Client().Transport}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("%s delivery %s: status %d, want %d", kind, delivery, res.StatusCode, want)
	}
}

func TestUserOnlyChangesGitHubTargetFromASignedPullRequestSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	source := installGitHubTools(t, d, "synthetic-head-source-token")
	const secret = "synthetic-head-webhook-signing-fixture"
	const repo = `"repository":{"id":10,"full_name":"acme/widgets"}`
	path := pluginSettings + "/github/sources/" + source.Id
	d.must(t, http.MethodPut, path+"/secrets/webhookSecret", map[string]string{"value": secret}, nil, http.StatusNoContent)
	d.must(t, http.MethodPut, path, api.PluginSourceSettings{Name: "Widgets", Enabled: true, HoldUnmatched: true,
		Config: api.PluginConfig{"repository": "acme/widgets"}}, nil, http.StatusOK)
	const at = "2026-11-21T03:00:0"
	headA, headB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	snapshot := func(id, sha, stamp string) {
		t.Helper()
		payload := `{"action":"synchronize",` + repo + `,"pull_request":{"number":7,"head":{"sha":"` + sha + `"},"updated_at":"` + stamp + `"}}`
		githubPluginDelivery(t, d, source.HookPath, secret, id, "pull_request", payload, http.StatusNoContent)
	}
	review := func(id, sha, stamp string) {
		t.Helper()
		payload := `{"action":"submitted",` + repo + `,"pull_request":{"number":7},"review":{"id":` + id +
			`,"user":{"login":"octo"},"author_association":"MEMBER","state":"APPROVED","commit_id":"` + sha + `","submitted_at":"` + stamp + `"}}`
		githubPluginDelivery(t, d, source.HookPath, secret, "review-"+id, "pull_request_review", payload, http.StatusNoContent)
	}
	snapshot("head-a", headA, at+"1Z")
	var held api.ListHeldEvents200JSONResponse
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 1 || held.Events[0].EventType != "pull_request.head" {
		t.Fatal("the signed pull request snapshot was not accepted")
	}
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Follow the true GitHub head", "status": "in_progress"}, &task, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/events/held/"+held.Events[0].Id+"/attach", map[string]string{"botId": "default", "taskId": task.Id}, nil, http.StatusNoContent)
	review("502", headA, at+"2Z")
	conn := controlWriteDB(t, dir)
	waitQuiet(t, conn)
	var monitor api.Monitor
	namespace := "github/" + source.Id
	taskToolJSON(t, d, *task.ResponsibleSessionId, "monitor_create", map[string]any{
		"type": "event", "namespace": namespace, "objectType": "pull_request", "objectKey": "7", "eventType": "review.submitted",
		"revision": headA, "deadlineAt": time.Now().Add(time.Hour).UnixMilli(),
	}, &monitor)
	if monitor.State != "fired" {
		t.Fatalf("prior exact A review did not satisfy its condition: %s", monitor.State)
	}
	assertCurrent := func(revision, changeKey string) {
		t.Helper()
		if n := count(t, conn, `SELECT count(*) FROM task_waits w JOIN events e ON e.id=w.resolved_by
			WHERE w.task_id=? AND w.revision=? AND e.change_key=?`, task.Id, revision, changeKey); n != 1 {
			t.Fatal("the current condition did not retain the expected exact-revision proof")
		}
	}
	// Even B's authorized review is merely evidence until the PR state confirms B.
	review("503", headB, at+"3Z")
	assertCurrent(headA, "review:502")
	snapshot("head-b", headB, at+"4Z")
	assertCurrent(headB, "review:503")
	review("504", headA, at+"8Z")
	snapshot("delayed-head-a", headA, at+"1Z")
	assertCurrent(headB, "review:503")
	if n := count(t, conn, `SELECT count(*) FROM events WHERE namespace=? AND head_observed_at>0 AND event_type<>'pull_request.head'`, namespace); n != 0 {
		t.Fatal("GitHub attached head authority to a completion event")
	}
}
