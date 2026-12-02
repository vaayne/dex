package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"
)

func startMacDesktop(t *testing.T, view func(*core.Scope) core.Node, opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("This test uses the headless menu bar and window model.")
	}
	return nsgotest.Start(t, view, append(opts, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))...)
}

func TestUserClosesAndRestoresMacWorkspace(t *testing.T) {
	t.Setenv("DEX_DATA_DIR", t.TempDir())
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, localWorkspaceTarget); err != nil {
			t.Fatal(err)
		}
		return root(cx)
	})
	workspace := app.WaitFor("id:dex-workspace", 15*time.Second).ID

	if app.CloseWindow() {
		t.Fatal("closing the main window destroyed it instead of hiding it")
	}
	if len(app.Window) == 0 || app.Window[len(app.Window)-1].Action != nsgotest.WindowHide {
		t.Fatal("closing the main window did not hide it")
	}
	if app.Quits != 0 {
		t.Fatal("closing the main window quit Dex")
	}

	app.ClickTrayTitle("Dex", core.MouseButtonLeft)
	if app.Window[len(app.Window)-1].Action != nsgotest.WindowOrderFront {
		t.Fatal("clicking Dex in the menu bar did not restore the main window")
	}
	if got := app.Find("id:dex-workspace").ID; got != workspace {
		t.Fatal("restoring the main window replaced the active workspace")
	}
}

func startMacRemoteWorkspace(t *testing.T, onQuitRequest func(*core.QuitRequest)) *nsgotest.App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		if err := cx.Storage().SetItem(savedOriginKey, server.URL); err != nil {
			t.Fatal(err)
		}
		if onQuitRequest != nil {
			cx.OnQuitRequest(onQuitRequest)
		}
		return root(cx)
	})
	app.WaitFor("id:dex-workspace", 15*time.Second)
	return app
}

func TestUserSwitchesMacWorkspaceFromTray(t *testing.T) {
	t.Parallel()
	app := startMacRemoteWorkspace(t, nil)
	if app.CloseWindow() {
		t.Fatal("the main window must stay open for the tray menu to restore it")
	}

	app.ClickTrayTitle("Dex", core.MouseButtonRight)
	app.ChoosePopup("Switch Workspace")

	if len(app.Window) == 0 || app.Window[len(app.Window)-1].Action != nsgotest.WindowOrderFront {
		t.Fatal("Switch Workspace did not restore the main window")
	}
	app.Find("text:Switch Workspace")
	app.Press("role:button Back to workspace")
	app.Find("id:dex-workspace")
}

func TestUserQuitsDexFromMacTray(t *testing.T) {
	t.Parallel()
	var requests int
	app := startMacRemoteWorkspace(t, func(*core.QuitRequest) { requests++ })

	app.ClickTrayTitle("Dex", core.MouseButtonRight)
	app.ChoosePopup("Quit Dex")

	if requests != 1 || app.Quits != 1 {
		t.Fatalf("Quit Dex sent %d quit requests and quit %d times, want one of each", requests, app.Quits)
	}
}

func TestUserChecksForUpdatesOnlyInSelfManagedBuilds(t *testing.T) {
	t.Parallel()
	for _, managed := range []core.UpdaterManaged{core.UpdaterSelf, core.UpdaterDevelopment, core.UpdaterStore} {
		app := startMacDesktop(t, func(cx *core.Scope) core.Node {
			setupMacDesktop(cx, func() {}, func() {})
			return core.View{}
		}, nsgotest.UpdaterState(core.UpdaterState{Managed: managed}))
		app.ClickTrayTitle("Dex", core.MouseButtonRight)
		const label = "Check for Updates…"
		present := slices.ContainsFunc(app.PopupMenu, func(item nsgotest.MenuItem) bool { return item.Label == label })
		if present != (managed == core.UpdaterSelf) {
			t.Fatalf("updater %v: menu item present=%t", managed, present)
		}
		if present {
			app.ChoosePopup(label)
			if !slices.Equal(app.UpdateChecks, []bool{false}) {
				t.Fatalf("update checks: %v, want one interactive check", app.UpdateChecks)
			}
		}
	}
}

func desktopArtifactFixture(t *testing.T) (data, path string) {
	t.Helper()
	data = t.TempDir()
	dir := filepath.Join(data, "agents", "default", "artifacts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(path, []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	return data, path
}

func TestUserRevealsOnlyLocalMacArtifacts(t *testing.T) {
	t.Parallel()
	data, path := desktopArtifactFixture(t)
	app := startMacDesktop(t, func(cx *core.Scope) core.Node {
		local := &localWorkspace{dataDir: data}
		return ui.Button{Text: "Reveal", OnPress: func() {
			msg := hostMessage{Op: "revealArtifact", BotID: "default", Name: "report.pdf"}
			openDesktopArtifact(cx, "https://other.example", local, msg)
			openDesktopArtifact(cx, localWorkspaceTarget, local, msg)
			msg.Name = "../report.pdf"
			openDesktopArtifact(cx, localWorkspaceTarget, local, msg)
		}}
	})
	app.Press("role:button Reveal")
	if !slices.Equal(app.RevealedFiles, []string{path}) {
		t.Fatalf("revealed paths: %v, want only %s", app.RevealedFiles, path)
	}
}

func TestUserPreviewsOnlyLocalMacArtifactsWhenQuickLookIsAvailable(t *testing.T) {
	t.Parallel()
	data, path := desktopArtifactFixture(t)
	root := core.NewRoot(core.RootOptions{})
	t.Cleanup(root.Dispose)
	tree := core.NewTree(root, core.ApproxTextEngine{})
	tree.Resize(core.Size{Width: 480, Height: 640}, core.Geometry{})
	mac := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}
	tree.SetEnvironment(mac)
	var view *core.Scope
	tree.Mount(func(cx *core.Scope) core.Node {
		view = cx
		return core.View{}
	})
	tree.Commit()
	local := &localWorkspace{dataDir: data}
	msg := hostMessage{Op: "quickLookArtifact", BotID: "default", Name: "report.pdf"}
	openDesktopArtifact(view, localWorkspaceTarget, local, msg)
	if batch := tree.Commit(); batch != nil {
		for _, item := range batch.Items {
			if item.QuickLook != nil {
				t.Fatal("the workspace opened Quick Look without platform support")
			}
		}
	}
	mac.CanQuickLook = true
	tree.SetEnvironment(mac)
	tree.Commit()
	openDesktopArtifact(view, "https://other.example", local, msg)
	openDesktopArtifact(view, localWorkspaceTarget, local, msg)
	var previews []string
	if batch := tree.Commit(); batch != nil {
		for _, item := range batch.Items {
			if item.QuickLook != nil {
				previews = append(previews, item.QuickLook.Paths...)
			}
		}
	}
	if !slices.Equal(previews, []string{path}) {
		t.Fatalf("previewed paths: %v, want only %s", previews, path)
	}
}

func TestUserOnLinuxHasNoDexTray(t *testing.T) {
	t.Parallel()
	// Use a platform with a main window and tray support.
	cx := core.NewRoot(core.RootOptions{Windows: &core.WindowOptions{Width: 480, Height: 640}})
	t.Cleanup(cx.Dispose)
	tree := core.NewTree(cx, core.ApproxTextEngine{})
	tree.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop})
	tree.Mount(core.AppRoot(func(cx *core.Scope) { cx.SetMainView(root) }))

	batch := tree.Commit()
	if batch == nil {
		t.Fatal("the headless platform did not open the main window")
	}
	for _, item := range batch.Items {
		if item.Tray != nil {
			t.Fatal("Dex registered a tray on Linux")
		}
	}
}
