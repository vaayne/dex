//go:build !js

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

	"github.com/vaayne/dex/apps/native/internal/webview"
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
	remote := &workspaceClient{origin: server.URL}
	data, mime, _, err := remote.DownloadArtifactLimited(t.Context(), "", id, 1, "", byteLimit)
	if len(data) != byteLimit || mime != "text/html" || err != nil {
		t.Fatalf("at limit: %q %q %v", data, mime, err)
	}
	if data, _, _, err := remote.DownloadArtifactLimited(t.Context(), "", id, 2, "", byteLimit); data != nil || !errors.Is(err, webview.ErrArtifactTooLarge) {
		t.Fatalf("streamed oversize: %q %v", data, err)
	}
	for _, version := range []int{4, 5} {
		if data, _, _, err := remote.DownloadArtifactLimited(t.Context(), "", id, version, "", byteLimit); data != nil || err == nil {
			t.Errorf("version %d: %q %v", version, data, err)
		}
	}
	if redirects.Load() != 0 {
		t.Error("redirect was followed")
	}

	local := &workspaceClient{local: handler}
	if _, _, _, err := local.DownloadArtifactLimited(t.Context(), "", id, 6, "", byteLimit); !errors.Is(err, webview.ErrArtifactTooLarge) {
		t.Fatalf("declared oversize: %v", err)
	}
	select {
	case err := <-declaredWrite:
		if err == nil {
			t.Fatal("declared oversize was drained instead of closing the response")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("local handler did not stop writing after the rejected headers")
	}
}
