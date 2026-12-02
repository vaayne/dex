package pluginhost

import (
	"encoding/json/v2"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
)

const toolManifest = `{"apiVersion":1,"name":"notes","version":"1","config":{"schema":{},"secrets":[]},
"trigger":{"webhook":{"maxBody":1024},"objects":["ticket"],"events":{}},"tools":%s}`

const toolScript = `globalThis.dexPlugin = { webhook() { return { response: { status: 204 }, events: [] }; }, tools: { file() { return { content: "ok" }; } } };`

func TestOwnerInstallsOnlyPluginToolsWithAHandlerAndAValidSchema(t *testing.T) {
	h := newPollHost(t)
	tool := func(name, parameters string) string {
		return `{"name":"` + name + `","description":"File a ticket.","parameters":` + parameters + `}`
	}
	object := `{"type":"object","properties":{"title":{"type":"string"}}}`
	var many []string
	for i := range 17 {
		many = append(many, tool("t"+strconv.Itoa(i), object))
	}

	// Given manifests with invalid tool declarations.
	for _, bad := range []string{
		`[` + tool("File", object) + `]`,
		`[` + tool("file-ticket", object) + `]`,
		`[` + tool("file", object) + `,` + tool("file", object) + `]`,
		`[` + tool("file", `{"type":"string"}`) + `]`,
		`[` + tool("file", `{"type":"object","properties":{"sourceId":{"type":"string"}}}`) + `]`,
		`[` + tool("file", `{"type":"object","properties":{"title":{"type":7}}}`) + `]`,
		`[` + tool(strings.Repeat("a", 33), object) + `]`,
		`[{"name":"file","parameters":` + object + `}]`,
		`[` + strings.Join(many, ",") + `]`,
	} {
		// When the Owner inspects the package, Dex rejects it before it runs the script.
		if _, err := h.inspect(strings.Replace(toolManifest, "%s", bad, 1), toolScript); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tools %s: want an invalid package, got %v", bad, err)
		}
	}

	// When a declared tool has no function in the script, install fails.
	missing := strings.Replace(toolManifest, "%s", `[`+tool("file", object)+`,`+tool("close", object)+`]`, 1)
	pkg, err := h.inspect(missing, toolScript)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.InstallPlugin(t.Context(), pkg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a missing tool function must fail the install: %v", err)
	}

	// Then a valid tool is part of the permissions that the Owner confirms.
	valid := strings.Replace(toolManifest, "%s", `[`+tool("file", object)+`]`, 1)
	pkg, err = h.inspect(valid, toolScript)
	if err != nil {
		t.Fatal(err)
	}
	var confirmed struct {
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal(pkg.Body.Permissions, &confirmed); err != nil || !slices.Equal(confirmed.Tools, []string{"file"}) {
		t.Fatalf("the permissions must name the tools: %s %v", pkg.Body.Permissions, err)
	}
	unconfirmed := *pkg.Body
	unconfirmed.Permissions = []byte(strings.Replace(string(pkg.Body.Permissions), `"tools":["file"]`, `"tools":[]`, 1))
	if _, err := h.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &unconfirmed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("an unconfirmed tool must fail the install: %v", err)
	}
	h.install(valid, toolScript)
}
