package pluginhost

import (
	"encoding/base64"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

const toolManifest = `{"apiVersion":2,"name":"notes","version":"1",
"tools":{"config":{"schema":{},"secrets":[]},"definitions":%s}}`

const toolScript = `globalThis.dexPlugin = {tools: {file() { return {content: "ok"}; }}};`

func TestUserInstallsOnlyToolsWithAHandlerAndAValidSchema(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	host, err := New(conn, event.New(conn, task.New(conn, func(int64) {})), vaulttest.Open(t, conn, dir), dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	inspect := func(definitions string) (api.PluginPackageView, string, error) {
		archive, err := (Builtin{Manifest: []byte(strings.Replace(toolManifest, "%s", definitions, 1)), Script: []byte(toolScript)}).zip()
		if err != nil {
			t.Fatal(err)
		}
		pkg := base64.StdEncoding.EncodeToString(archive)
		resp, err := host.InspectPlugin(t.Context(), api.InspectPluginRequestObject{Body: &api.PluginPackageInput{Package: &pkg}})
		if err != nil {
			return api.PluginPackageView{}, pkg, err
		}
		return api.PluginPackageView(resp.(api.InspectPlugin200JSONResponse)), pkg, nil
	}
	tool := func(name, parameters string) string {
		return `{"name":"` + name + `","description":"File a ticket.","parameters":` + parameters + `}`
	}
	object := `{"type":"object","properties":{"title":{"type":"string"}}}`
	var many []string
	for i := range 17 {
		many = append(many, tool("t"+strconv.Itoa(i), object))
	}

	// Given invalid declarations, inspection rejects them before installation.
	for _, bad := range []string{
		`[]`,
		`[` + tool("File", object) + `]`,
		`[` + tool("file", object) + `,` + tool("file", object) + `]`,
		`[` + tool("file", `{"type":"string"}`) + `]`,
		`[` + tool("file", `{"type":"object","properties":{"title":{"type":7}}}`) + `]`,
		// Go accepts inline flags that the CLI regular expression compiler rejects.
		`[` + tool("file", `{"type":"object","properties":{"title":{"type":"string","pattern":"(?i)^build"}}}`) + `]`,
		`[` + strings.Join(many, ",") + `]`,
	} {
		if _, _, err := inspect(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tools %s: want an invalid package, got %v", bad, err)
		}
	}

	// When a package declares one function that the script does not implement, installation fails.
	missing, pkg, err := inspect(`[` + tool("file", object) + `,` + tool("close", object) + `]`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &api.InstallPluginJSONRequestBody{
		Package: &pkg, Digest: missing.Digest, Permissions: missing.Permissions,
	}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a missing tool function must fail installation: %v", err)
	}

	// Then a pure Tools package installs after the Owner confirms its tool.
	view, pkg, err := inspect(`[` + tool("file", object) + `]`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &api.InstallPluginJSONRequestBody{
		Package: &pkg, Digest: view.Digest, Permissions: view.Permissions,
	}}); err != nil {
		t.Fatal(err)
	}
}
