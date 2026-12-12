package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/recally-io/dex/apps/native/internal/webview"
)

func TestUserDownloadsOnlyBoundedArtifactBytesWithoutFollowingRedirects(t *testing.T) {
	t.Parallel()
	const id = "3ed71055-80e8-4da6-89f6-5d270676eedb"
	const path = "/api/artifacts/" + id + "/versions/"
	const byteLimit = 8
	var redirects atomic.Int32
	declaredWrite := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case path + "1": // At limit, even without a Content-Length.
			w.(http.Flusher).Flush()
			fmt.Fprint(w, strings.Repeat("x", byteLimit))
		case path + "2": // More than the limit on a streamed response.
			w.(http.Flusher).Flush()
			fmt.Fprint(w, strings.Repeat("x", byteLimit+1))
		case path + "3":
			w.Header().Set("Content-Length", "9")
			w.WriteHeader(http.StatusOK)
			// If the client reads the body instead of prechecking, it will see an
			// incomplete-body error rather than the deterministic size error.
		case path + "4":
			http.Redirect(w, r, "/unexpected", http.StatusFound)
		case path + "5":
			w.WriteHeader(http.StatusPartialContent)
		case path + "6": // Local handler gets canceled without draining its body.
			w.Header().Set("Content-Length", "9")
			_, err := fmt.Fprint(w, "123456789")
			declaredWrite <- err
		default:
			redirects.Add(1)
		}
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	for _, tc := range []struct {
		name   string
		client *workspaceClient
	}{
		{"Remote", &workspaceClient{origin: server.URL}},
		{"Local", &workspaceClient{local: handler}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, mime, _, err := tc.client.DownloadArtifactLimited(t.Context(), "", id, 1, "", byteLimit)
			if len(data) != byteLimit || mime != "text/html" || err != nil {
				t.Fatalf("at limit: %q %q %v", data, mime, err)
			}
			for _, version := range []int{2, 3} {
				data, _, _, err := tc.client.DownloadArtifactLimited(t.Context(), "", id, version, "", byteLimit)
				if data != nil || !errors.Is(err, webview.ErrArtifactTooLarge) {
					t.Errorf("version %d: %q %v", version, data, err)
				}
			}
			for _, version := range []int{4, 5} {
				data, _, _, err := tc.client.DownloadArtifactLimited(t.Context(), "", id, version, "", byteLimit)
				if data != nil || err == nil {
					t.Errorf("version %d: %q %v", version, data, err)
				}
			}
			if n := redirects.Load(); n != 0 {
				t.Errorf("redirect was followed %d times", n)
			}
			if tc.name == "Local" {
				_, _, _, err := tc.client.DownloadArtifactLimited(t.Context(), "", id, 6, "", byteLimit)
				if !errors.Is(err, webview.ErrArtifactTooLarge) {
					t.Errorf("declared oversize: %v", err)
				}
				select {
				case writeErr := <-declaredWrite:
					if writeErr == nil {
						t.Error("declared oversize was drained instead of closing the response")
					}
				case <-time.After(5 * time.Second):
					t.Error("local handler did not stop writing after the rejected headers")
				}
			}
		})
	}
}
