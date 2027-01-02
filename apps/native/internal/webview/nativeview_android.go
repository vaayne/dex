package webview

import (
	"errors"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

// Options returns the NSGo registration for the workspace view.
func Options() []nsgo.Option {
	return []nsgo.Option{nsgo.Component(dexWebComponent, func(cx *core.NativeContext) core.NativeComponent {
		return androidWorkspace{emit: cx.Emit}
	}), nsgo.Component(dexArtifactPreviewComponent, func(cx *core.NativeContext) core.NativeComponent {
		return androidArtifactPreview{emit: cx.Emit}
	}), androidShellOption()}
}

type androidArtifactPreview struct{ emit func(string, any) }

func (androidArtifactPreview) View() any           { return "io.recally.dex.ArtifactPreviewView" }
func (androidArtifactPreview) SetProp(string, any) {}
func (androidArtifactPreview) Command(string, any) {}
func (androidArtifactPreview) Close()              {}
func (w androidArtifactPreview) ViewEvent(name string, _ []any) {
	if name == "failure" {
		w.emit(name, nil)
	}
}

type androidWorkspace struct{ emit func(string, any) }

func (androidWorkspace) View() any           { return "io.recally.dex.WorkspaceView" }
func (androidWorkspace) SetProp(string, any) {}
func (androidWorkspace) Command(string, any) {}
func (androidWorkspace) Close()              {}

func (w androidWorkspace) ViewEvent(name string, args []any) {
	switch name {
	case "settings", "failure", "blocked", "hostReset", "finished", "authRequired":
		w.emit(name, nil)
	case "external", "localMessage", "localStatic", "hostMessage", "storageMode":
		if len(args) == 1 {
			w.emit(name, args[0])
		}
	}
}

// ClearProfile deletes the workspace's isolated Android WebView Profile when
// MULTI_PROFILE is supported. On shared-storage devices it clears global site
// data only for the active workspace so forgetting another server never signs
// the current workspace out.
func ClearProfile(cx *core.Scope, target string, isCurrent bool, done func(supported bool, err error)) {
	requestAndroidProfileClear(cx, target, isCurrent, func(supported bool, err error) {
		if err != nil {
			done(supported, err)
			return
		}
		if supported {
			done(true, nil)
			return
		}
		if !isCurrent {
			done(false, nil)
			return
		}
		ClearSiteData(cx, target, func(clearErr error) {
			done(false, clearErr)
		})
	})
}

// ClearSiteData removes the previous workspace's sign-in data.
func ClearSiteData(cx *core.Scope, oldOrigin string, done func(error)) {
	// Android shares cookies across ports. Wait for the delete and flush before
	// the next view loads, even if the two servers have the same hostname.
	cx.ClearWebsiteData(func(err error) {
		if err != nil {
			done(err)
			return
		}
		cx.WebCookies(core.WebCookieFilter{URL: oldOrigin + "/api/health"}, func(cookies []core.WebCookie, err error) {
			if err == nil && len(cookies) != 0 {
				err = errors.New("Android did not clear the workspace cookies")
			}
			done(err)
		})
	})
}
