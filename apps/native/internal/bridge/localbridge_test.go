package bridge

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/apps/web"
	"github.com/recally-io/dex/internal/app"
)

func TestUserLocalWorkspaceServesUIAndFiles(t *testing.T) {
	t.Parallel()
	bridge := startTestBridge(t)
	page, err := bridge.serveStatic(t.Context(), http.MethodGet, AppleOrigin+"/", nil)
	if err != nil || page.Status != http.StatusOK || !bytes.Contains(page.Body, []byte(`id="root"`)) {
		t.Fatalf("open workspace: status %d, error %v", page.Status, err)
	}
	asset := regexp.MustCompile(`src="(/assets/[^" ]+\.js)"`).FindSubmatch(page.Body)
	if len(asset) != 2 {
		t.Fatal("workspace did not include its script")
	}
	android, err := bridge.serveStatic(t.Context(), http.MethodGet, localAndroidOrigin+"/", nil)
	shim, module := bytes.Index(android.Body, []byte(localBridgeJS)), bytes.Index(android.Body, asset[0])
	if err != nil || android.Status != http.StatusOK || shim < 0 || module < shim || bytes.Contains(page.Body, []byte(localBridgeJS)) {
		t.Fatalf("Android must run the shim before the app; Apple uses WKUserScript (status %d, error %v)", android.Status, err)
	}
	js, err := bridge.serveStatic(t.Context(), http.MethodGet, localAndroidOrigin+string(asset[1]), nil)
	if err != nil || js.Status != http.StatusOK || !strings.Contains(js.Headers.Get("Content-Type"), "javascript") || len(js.Body) == 0 {
		t.Fatalf("load script: status %d, headers %v, error %v", js.Status, js.Headers, err)
	}

	bot := localTestBot(t, bridge)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "test.bin")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 0xff, 1, 0x80}
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	path := "/api/bots/" + bot + "/uploads"
	result := fetchLocal(t, bridge, http.MethodPost, path, body.Bytes(), form.FormDataContentType(), http.StatusCreated)
	var upload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(result.Body, &upload); err != nil || upload.ID == "" {
		t.Fatalf("upload response: %s, %v", result.Body, err)
	}
	got, err := bridge.serveStatic(t.Context(), http.MethodGet, path+"/"+upload.ID, nil)
	if err != nil || got.Status != http.StatusOK || !bytes.Equal(got.Body, data) {
		t.Fatalf("download upload: status %d, body %q, error %v", got.Status, got.Body, err)
	}
	fetchLocal(t, bridge, http.MethodDelete, "/api/bots/"+bot+"/channels/telegram", nil, "", http.StatusOK)
}

func TestUserEditsLocalWorkspaceAndReceivesEvents(t *testing.T) {
	t.Parallel()
	bridge := startTestBridge(t)
	bot := localTestBot(t, bridge)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	chunks, ended := make(chan string, 8), make(chan error, 1)
	if err := bridge.openSSE(ctx, "changes", "/api/events/stream", "", func(chunk []byte) {
		select {
		case chunks <- string(chunk):
		case <-ctx.Done():
		}
	}, func(err error) { ended <- err }); err != nil {
		t.Fatal(err)
	}
	defer bridge.closeSSE("changes")
	wait := func(want string) {
		t.Helper()
		for {
			select {
			case got := <-chunks:
				if strings.Contains(got, want) {
					return
				}
			case err := <-ended:
				t.Fatalf("stream ended before %q: %v", want, err)
			case <-ctx.Done():
				t.Fatalf("waiting for %q: %v", want, ctx.Err())
			}
		}
	}
	wait("event: ready\n")
	task := fetchLocal(t, bridge, http.MethodPost, "/api/tasks", []byte(`{"title":"First title","assigneeBotId":"`+bot+`"}`), "application/json", http.StatusCreated)
	wait("event: invalidate\n")
	var created struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(task.Body, &created); err != nil || created.Key == "" {
		t.Fatalf("create task: %s, %v", task.Body, err)
	}
	patch := fetchLocal(t, bridge, http.MethodPatch, "/api/tasks/"+created.Key, []byte(`{"title":"New title"}`), "application/json", http.StatusOK)
	if !bytes.Contains(patch.Body, []byte(`"New title"`)) {
		t.Fatalf("patch task: %s", patch.Body)
	}
	bridge.closeSSE("changes")
	select {
	case err := <-ended:
		if err != nil || ctx.Err() != nil {
			t.Fatalf("stream did not stop on explicit close: %v (parent: %v)", err, ctx.Err())
		}
	case <-ctx.Done():
		t.Fatal("stream did not stop on explicit close")
	}
}

func TestUserLocalWorkspaceIsolatesHTMLFromTheWorkspaceBridge(t *testing.T) {
	t.Parallel()
	const approvalPolicy = "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	const page = "<!doctype html><html><head><title>Report</title></head><body>Version</body></html>"
	const png = "\x89PNG\r\n\x1a\n"
	const previewPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; form-action 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'"

	// Given migrated files and a pending channel approval.
	dir := t.TempDir()
	legacy := filepath.Join(dir, "agents", "default", "artifacts")
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"report.html": page, "image.html": png} {
		if err := os.WriteFile(filepath.Join(legacy, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	bridge := startTestBridgeIn(t, dir)
	approvalPath := requestLocalChannelApproval(t, bridge)
	listed := fetchLocal(t, bridge, http.MethodGet, "/api/artifacts", nil, "", http.StatusOK)
	var list struct {
		Artifacts []struct {
			FileName string `json:"fileName"`
			URL      string `json:"url"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(listed.Body, &list); err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]string)
	for _, a := range list.Artifacts {
		paths[a.FileName] = a.URL
	}
	if paths["report.html"] == "" || paths["image.html"] == "" {
		t.Fatalf("expected migrated artifacts: %s", listed.Body)
	}

	// When each native host loads the workspace, approval, fixed Version and legacy link.
	for _, origin := range []string{AppleOrigin, localAndroidOrigin} {
		static := func(path string) Response {
			t.Helper()
			got, err := bridge.serveStatic(t.Context(), http.MethodGet, origin+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got.Headers.Get("X-Dex-Spa-Index") != "" {
				t.Errorf("%s: internal header reached WebView", path)
			}
			return got
		}
		frame := "frame-src dex-artifact:"
		if origin == localAndroidOrigin {
			frame = "frame-src 'none'"
		}
		spa := static("/")
		if spa.Status != http.StatusOK || !strings.HasPrefix(spa.Headers.Get("Content-Security-Policy"), frame+";") || bytes.Contains(spa.Body, []byte(localBridgeJS)) != (origin == localAndroidOrigin) {
			t.Errorf("%s: SPA response %d %v", origin, spa.Status, spa.Headers)
		}
		approval := static(approvalPath)
		if approval.Status != http.StatusOK || !bytes.Contains(approval.Body, []byte("Confirm channel change")) || bytes.Contains(approval.Body, []byte(localBridgeJS)) || !slices.Equal(approval.Headers.Values("Content-Security-Policy"), []string{approvalPolicy}) {
			t.Errorf("%s: channel approval response changed: %d %v", origin, approval.Status, approval.Headers)
		}
		for _, path := range []string{paths["report.html"], "/api/bots/default/artifacts/report.html"} {
			html := static(path)
			if html.Status != http.StatusForbidden || len(html.Body) != 0 || !slices.Equal(html.Headers.Values("Content-Security-Policy"), []string{previewPolicy}) {
				t.Errorf("%s%s: static HTML response %d %v", origin, path, html.Status, html.Headers)
			}
		}
		image := static(paths["image.html"])
		if image.Status != http.StatusOK || image.Headers.Get("Content-Type") != "image/png" || string(image.Body) != png || !slices.Equal(image.Headers.Values("Content-Security-Policy"), []string{previewPolicy}) {
			t.Errorf("%s: static image response %d %v", origin, image.Status, image.Headers)
		}
	}

	// Then the fetch operation still delivers the original HTML as data for Source/Save.
	events := make(chan string, 1)
	bridge.HandleMessage(t.Context(), `{"op":"fetch","id":"report","method":"GET","url":"`+paths["report.html"]+`"}`, false, func(name string, data any) {
		if script, ok := data.(string); ok && name == "eval" {
			events <- script
		}
	})
	select {
	case event := <-events:
		var args []jsontext.Value
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(event, "window.__dexLocalReceive?.(..."), ")")), &args); err != nil || len(args) != 3 {
			t.Fatalf("fetch event: %s (%v)", event, err)
		}
		var response Response
		if err := json.Unmarshal(args[2], &response); err != nil || response.Status != http.StatusOK || string(response.Body) != page || response.Headers.Get("Content-Security-Policy") != previewPolicy {
			t.Errorf("fetched HTML: %d %v %v", response.Status, response.Headers, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("No fetch reply")
	}
}

func TestUserBoundsLocalArtifactPreviewBeforeTransport(t *testing.T) {
	t.Parallel()
	const path = "/api/artifacts/019570b9-3897-7485-914b-3b70cfe6391e/versions/1"
	const header = "X-Dex-Artifact-Preview-Limit"
	const chunk = 64 << 10
	for _, tc := range []struct {
		name       string
		limit      int
		dataSize   int
		announced  string
		status     int
		media      string
		static     bool
		wantStatus int
		wantWrites int
	}{
		{name: "exact inline limit", limit: 512 << 10, dataSize: 512 << 10, status: 200, media: "text/html", wantStatus: 200, wantWrites: 8},
		{name: "understated inline bytes", limit: 512 << 10, dataSize: 1 << 20, announced: "7", status: 200, media: "Text/HTML; charset=utf-8", wantStatus: 413, wantWrites: 8},
		{name: "viewer cap", limit: 5 << 20, dataSize: 6 << 20, status: 200, media: "text/html", wantStatus: 413, wantWrites: 80},
		{name: "announced oversize", limit: 5 << 20, dataSize: 6 << 20, announced: "6291456", status: 200, media: "text/html", wantStatus: 413},
		{name: "partial", limit: 512 << 10, dataSize: 1 << 20, status: 206, media: "text/html", wantStatus: 206},
		{name: "other media", limit: 512 << 10, dataSize: 1 << 20, status: 200, media: "image/png", wantStatus: 200},
		{name: "direct document", static: true, dataSize: 1 << 20, status: 200, media: "text/html", wantStatus: 403},
		{name: "ordinary download unaffected", dataSize: 1 << 20, status: 200, media: "text/html", wantStatus: 200, wantWrites: 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			bridge := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(header) != "" {
					t.Error("preview limit header reached the workspace HTTP handler")
				}
				w.Header().Set("Content-Type", tc.media)
				if tc.announced != "" {
					w.Header().Set("Content-Length", tc.announced)
				}
				w.WriteHeader(tc.status)
				data := bytes.Repeat([]byte("x"), chunk)
				for range tc.dataSize / chunk {
					if _, err := w.Write(data); err != nil {
						break
					}
					writes++
				}
			}))
			var got Response
			var err error
			if tc.static {
				got, err = bridge.serveStatic(t.Context(), http.MethodGet, AppleOrigin+path, nil)
			} else {
				var headers http.Header
				if tc.limit != 0 {
					headers = http.Header{header: {fmt.Sprint(tc.limit)}}
				}
				got, err = bridge.fetch(t.Context(), localRequest{Method: http.MethodGet, URL: path, Header: headers})
			}
			wantBytes := 0
			if tc.wantStatus == http.StatusOK {
				wantBytes = tc.wantWrites * chunk
			}
			if err != nil || got.Status != tc.wantStatus || len(got.Body) != wantBytes || writes != tc.wantWrites {
				t.Errorf("status %d (want %d), bytes %d (want %d), accepted writes %d (want %d), error %v", got.Status, tc.wantStatus, len(got.Body), wantBytes, writes, tc.wantWrites, err)
			}
		})
	}
}

func requestLocalChannelApproval(t *testing.T, bridge *Bridge) string {
	t.Helper()
	bot := fetchLocal(t, bridge, http.MethodPost, "/api/bots", []byte(`{"name":"Review","provider":"faux","modelId":"tool"}`), "application/json", http.StatusCreated)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(bot.Body, &created); err != nil || created.ID == "" {
		t.Fatalf("create review bot: %s (%v)", bot.Body, err)
	}
	base := "/api/bots/" + created.ID + "/sessions"
	session := fetchLocal(t, bridge, http.MethodPost, base, nil, "", http.StatusCreated)
	var chat struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(session.Body, &chat); err != nil || chat.ID == 0 {
		t.Fatalf("create review session: %s (%v)", session.Body, err)
	}
	path := fmt.Sprintf("%s/%d", base, chat.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	request := regexp.MustCompile(`/channel-approvals/[0-9a-f-]{36}`)
	paths := make(chan string, 1)
	if err := bridge.openSSE(ctx, "approval", path+"/events", "", func(chunk []byte) {
		if approval := request.Find(chunk); len(approval) > 0 {
			select {
			case paths <- string(approval):
			default:
			}
		}
	}, func(error) {}); err != nil {
		t.Fatal(err)
	}
	defer bridge.closeSSE("approval")
	message := []byte(`{"id":"` + uuid.NewV7().String() + `","text":"channel_request_change {\"operation\":\"clear_notification_target\"}"}`)
	fetchLocal(t, bridge, http.MethodPost, path+"/messages", message, "application/json", http.StatusAccepted)
	select {
	case approval := <-paths:
		return approval
	case <-ctx.Done():
		t.Fatalf("no pending channel approval: %v", ctx.Err())
		return ""
	}
}

func startTestBridge(t *testing.T) *Bridge {
	t.Helper()
	return startTestBridgeIn(t, t.TempDir())
}

func startTestBridgeIn(t *testing.T, dir string) *Bridge {
	t.Helper()
	instance, err := app.Start(t.Context(), app.Config{
		DataDir: dir, Home: dir, FakeModel: true, ToolEnv: map[string]string{"HOME": dir}, WebHandler: web.Handler(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return New(instance.Handler())
}

func fetchLocal(t *testing.T, bridge *Bridge, method, path string, body []byte, contentType string, want int) Response {
	t.Helper()
	response, err := bridge.fetch(t.Context(), localRequest{Method: method, URL: path, Body: body, Header: http.Header{
		"Content-Type": {contentType}, "Origin": {"null"}, "Sec-Fetch-Site": {"cross-site"},
	}})
	if err != nil || response.Status != want {
		t.Fatalf("%s %s: status %d, want %d; body %s; %v", method, path, response.Status, want, response.Body, err)
	}
	return response
}

func localTestBot(t *testing.T, bridge *Bridge) string {
	t.Helper()
	result := fetchLocal(t, bridge, http.MethodGet, "/api/bots", nil, "", http.StatusOK)
	var list struct {
		Bots []struct {
			ID string `json:"id"`
		} `json:"bots"`
	}
	if err := json.Unmarshal(result.Body, &list); err != nil || len(list.Bots) != 1 || list.Bots[0].ID == "" {
		t.Fatalf("list bots: %s, %v", result.Body, err)
	}
	return list.Bots[0].ID
}
