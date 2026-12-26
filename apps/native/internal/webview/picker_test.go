//go:build !js

package webview

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func startPickerView(t *testing.T, platform core.OS, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	if nsgotest.Target() != "" {
		t.Skip("this test supplies native picker events to the headless host")
	}
	env := core.Environment{OS: platform, Idiom: core.IdiomPhone}
	if platform == core.OSMacOS {
		env.Idiom = core.IdiomDesktop
	}
	opts := append([]nsgotest.Option{nsgotest.Environment(env)}, options...)
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return View(cx, Config{Origin: "https://dex.example", InitialPath: "/"}, nil, nil, nil, new(HostController))
	}, opts...)
}

func openPanelResults(app *nsgotest.App) []string {
	var results []string
	for _, command := range app.FindMounted("id:dex-workspace").NativeCommands {
		if command.Name != "openPanelResult" {
			continue
		}
		if value, ok := command.Args.(string); ok {
			results = append(results, value)
		}
	}
	return results
}

func waitOpenPanelResult(t *testing.T, app *nsgotest.App, before int) []string {
	t.Helper()
	app.WaitUntil(5*time.Second, func() bool { return len(openPanelResults(app)) > before })
	results := openPanelResults(app)
	var paths []string
	if err := json.Unmarshal([]byte(results[len(results)-1]), &paths); err != nil {
		t.Fatalf("openPanelResult %q: %v", results[len(results)-1], err)
	}
	return paths
}

func TestIOSAttachmentInputOffersPhotosAndFiles(t *testing.T) {
	app := startPickerView(t, core.OSIOS, nsgotest.PendingAlerts())
	const web = "id:dex-workspace"

	app.PickImages = func(pick nsgotest.ImagePick) []core.PickedFile {
		if pick.Limit <= 1 {
			t.Errorf("photo picker limit = %d, want multiple", pick.Limit)
		}
		return []core.PickedFile{
			{Name: "IMG_0042.jpg", MIME: "image/jpeg", Data: []byte("photo bytes")},
			{Name: "IMG_0042.jpg", MIME: "image/jpeg", Data: []byte("second photo")},
			{Name: "../../escape.png", MIME: "image/png", Data: []byte("third photo")},
		}
	}

	// The first tap offers both sources instead of only the document picker.
	before := len(openPanelResults(app))
	app.Emit(web, "openPanel", true)
	alerts := app.Alerts()
	if len(alerts) != 1 {
		t.Fatalf("alerts = %d, want 1", len(alerts))
	}
	alert := alerts[0]
	if !alert.Sheet || !alert.Cancelable || alert.Title != "Add Attachment" {
		t.Fatalf("picker sheet = %+v, want a cancelable action sheet titled Add Attachment", alert)
	}
	var labels []string
	for _, action := range alert.Actions {
		labels = append(labels, action.Label)
	}
	if len(labels) != 3 || labels[0] != "Photo Library" || labels[1] != "Choose Files" || labels[2] != "Cancel" {
		t.Fatalf("picker labels = %v, want Photo Library, Choose Files, Cancel", labels)
	}
	if alert.Actions[2].Role != core.AlertCancel {
		t.Fatalf("cancel role = %v", alert.Actions[2].Role)
	}

	// Photo Library hands WebKit temporary files named as the picked photos.
	app.Answer(0)
	paths := waitOpenPanelResult(t, app, before)
	wantBases := []string{"IMG_0042.jpg", "IMG_0042-2.jpg", "escape.png"}
	wantData := []string{"photo bytes", "second photo", "third photo"}
	if len(paths) != len(wantBases) {
		t.Fatalf("photo paths = %v, want %d paths", paths, len(wantBases))
	}
	dir := filepath.Dir(paths[0])
	for i, path := range paths {
		if filepath.Base(path) != wantBases[i] {
			t.Errorf("photo name = %q, want %q", filepath.Base(path), wantBases[i])
		}
		if filepath.Dir(path) != dir {
			t.Errorf("photo directory = %q, want %q", filepath.Dir(path), dir)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read picked photo: %v", err)
		}
		if string(data) != wantData[i] {
			t.Errorf("picked photo data = %q, want %q", data, wantData[i])
		}
	}
	if len(app.Picks) != 1 {
		t.Fatalf("photo picks = %d, want 1", len(app.Picks))
	}

	// Choose Files keeps using the document picker and returns its path as-is.
	pickedPath := filepath.Join(t.TempDir(), "notes.pdf")
	if err := os.WriteFile(pickedPath, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(pick nsgotest.FilePick) []core.File {
		if pick.Limit <= 1 {
			t.Errorf("file picker limit = %d, want multiple", pick.Limit)
		}
		return []core.File{{Path: pickedPath}}
	}
	before = len(openPanelResults(app))
	app.Emit(web, "openPanel", true)
	if got := len(app.Alerts()); got != 1 {
		t.Fatalf("alerts before Choose Files = %d, want 1", got)
	}
	app.Answer(1)
	paths = waitOpenPanelResult(t, app, before)
	if len(paths) != 1 || paths[0] != pickedPath {
		t.Fatalf("file paths = %v, want [%s]", paths, pickedPath)
	}
	if len(app.FilePicks) != 1 {
		t.Fatalf("file picks = %d, want 1", len(app.FilePicks))
	}

	// Cancelling the sheet still answers WebKit so the input can open again.
	before = len(openPanelResults(app))
	app.Emit(web, "openPanel", true)
	app.Answer(2)
	paths = waitOpenPanelResult(t, app, before)
	if len(paths) != 0 {
		t.Fatalf("cancelled paths = %v, want empty", paths)
	}
	if len(app.Picks) != 1 || len(app.FilePicks) != 1 {
		t.Fatalf("pickers after cancel = %d photos, %d files, want unchanged", len(app.Picks), len(app.FilePicks))
	}
}

func TestDesktopAttachmentInputOpensFilePickerDirectly(t *testing.T) {
	app := startPickerView(t, core.OSMacOS, nsgotest.PendingAlerts())
	const web = "id:dex-workspace"

	pickedPath := filepath.Join(t.TempDir(), "attachment.txt")
	if err := os.WriteFile(pickedPath, []byte("attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Path: pickedPath}}
	}

	before := len(openPanelResults(app))
	app.Emit(web, "openPanel", false)
	if alerts := app.Alerts(); len(alerts) != 0 {
		t.Fatalf("desktop alerts = %d, want none", len(alerts))
	}
	paths := waitOpenPanelResult(t, app, before)
	if len(paths) != 1 || paths[0] != pickedPath {
		t.Fatalf("desktop paths = %v, want [%s]", paths, pickedPath)
	}
	if len(app.Picks) != 0 || len(app.FilePicks) != 1 {
		t.Fatalf("desktop pickers = %d photos, %d files, want only files", len(app.Picks), len(app.FilePicks))
	}
}
