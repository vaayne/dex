//go:build darwin && !tvos && !watchos

package webview

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUserRunsArtifactInAppleViewerWithoutWorkspaceAccess(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "macos" {
		t.Skip("requires real macOS WebKit")
	}
	var arrivals atomic.Int32
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { arrivals.Add(1) }))
	t.Cleanup(outside.Close)
	nsgotest.Start(t, func(*core.Scope) core.Node { return core.Text{Content: "Artifact viewer fixture"} })
	main := func(fn func()) {
		t.Helper()
		done := make(chan struct{})
		if err := dexOnAppleMain(func() { defer close(done); fn() }); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Apple main queue did not complete")
		}
	}
	var preview *dexAppleArtifactPreview
	var err error
	var persistent bool
	main(func() {
		preview, err = makeDexAppleArtifactPreview([]byte(fmt.Sprintf(`<!doctype html><meta http-equiv="refresh" content="0; url=%[1]s/refresh"><style>body { color: rgb(19, 20, 21); }</style><body><input id="f" type="file"><script>
 const base = %[1]q;
 let cookies = false; try { cookies = Boolean(document.cookie); } catch (_) {}
 window.open(base+'/popup');
 document.getElementById('f').click();
 document.body.dataset.result = [getComputedStyle(document.body).color, !window.webkit?.messageHandlers?.dexHost, !window.webkit?.messageHandlers?.dexLocal, self.origin, cookies].join('|');
 window.location.href = base+'/location';
 </script>`, outside.URL)))
		if err == nil {
			store := preview.view.Send(dexSel("configuration")).Send(dexSel("websiteDataStore"))
			persistent = objc.Send[bool](store, dexSel("isPersistent"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { main(preview.close) })
	if persistent {
		t.Fatal("the standalone Artifact viewer uses a persistent site data store")
	}
	const want = "rgb(19, 20, 21)|true|true|null|false"
	ticks := time.NewTicker(50 * time.Millisecond)
	defer ticks.Stop()
	deadline := time.After(10 * time.Second)
	for {
		result := make(chan string, 1)
		main(func() {
			block := objc.NewBlock(func(_ objc.Block, value, err objc.ID) {
				if err != 0 {
					result <- dexGoString(err.Send(dexSel("localizedDescription")))
					return
				}
				result <- dexGoString(value)
			})
			defer block.Release()
			preview.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(`document.body?.dataset.result ?? ''`), block)
		})
		select {
		case got := <-result:
			if strings.HasPrefix(got, "rgb(") && got != want {
				t.Fatalf("security context: %q, want %q", got, want)
			}
			if got == want {
				if n := arrivals.Load(); n != 0 {
					t.Fatalf("artifact navigation made %d outside HTTP requests", n)
				}
				return
			}
			select {
			case <-ticks.C:
			case <-deadline:
				t.Fatalf("inline JS result = %q, want %q (%d outside HTTP requests)", got, want, arrivals.Load())
			}
		case <-deadline:
			t.Fatal("WebKit did not answer JS evaluation")
		}
	}
}
