package pluginhost

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	esbuild "github.com/evanw/esbuild/pkg/api"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/codemode"
)

const maxSourceFiles = 128
const inspectionTimeout = 2 * time.Second

const readDeclaration = `
const keys = Object.keys;
const encode = JSON.stringify;
const p = (0, eval)(load("pluginScript"));
if (!p || typeof p !== "object") throw new Error("expected a plugin declaration");
const { handlers, ...manifest } = p;
return encode({ manifest,
  webhook: typeof handlers?.webhook === "function", poll: typeof handlers?.poll === "function",
  tools: keys(handlers?.tools ?? {}).filter(k => typeof handlers.tools[k] === "function") });
`

type handlerList struct {
	Webhook bool     `json:"webhook"`
	Poll    bool     `json:"poll"`
	Tools   []string `json:"tools"`
}

func validSourcePath(name string) bool {
	return name != "." && len(name) <= 240 && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00")
}

func sourceLoader(name string) (esbuild.Loader, bool) {
	switch path.Ext(name) {
	case ".ts":
		return esbuild.LoaderTS, true
	case ".js":
		return esbuild.LoaderJS, true
	default:
		return esbuild.LoaderNone, false
	}
}

func buildSource(entry string, files map[string]string) ([]byte, error) {
	if len(files) == 0 || len(files) > maxSourceFiles {
		return nil, errors.New("supply 1 to 128 source files")
	}
	if _, ok := files[entry]; !ok {
		return nil, errors.New("the entry file is missing")
	}
	size := 0
	for name, content := range files {
		_, supported := sourceLoader(name)
		size += len(content)
		if !validSourcePath(name) || !supported || !utf8.ValidString(content) || size > maxPackage {
			return nil, fmt.Errorf("invalid source path, format, or size: %q", name)
		}
	}
	const namespace = "dex-source"
	plugin := esbuild.Plugin{Name: namespace, Setup: func(build esbuild.PluginBuild) {
		build.OnResolve(esbuild.OnResolveOptions{Filter: ".*"}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
			if args.Kind == esbuild.ResolveEntryPoint {
				return esbuild.OnResolveResult{Path: entry, Namespace: namespace}, nil
			}
			if !strings.HasPrefix(args.Path, "./") && !strings.HasPrefix(args.Path, "../") {
				return esbuild.OnResolveResult{}, fmt.Errorf("only relative imports are supported: %q", args.Path)
			}
			name := path.Join(path.Dir(args.Importer), args.Path)
			if validSourcePath(name) {
				for _, candidate := range []string{name, name + ".ts", name + ".js", name + "/index.ts", name + "/index.js"} {
					if _, ok := files[candidate]; ok {
						return esbuild.OnResolveResult{Path: candidate, Namespace: namespace}, nil
					}
				}
			}
			return esbuild.OnResolveResult{}, fmt.Errorf("import %q is outside the source tree or missing", args.Path)
		})
		build.OnLoad(esbuild.OnLoadOptions{Filter: ".*", Namespace: namespace}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
			content := files[args.Path]
			loader, _ := sourceLoader(args.Path)
			return esbuild.OnLoadResult{Contents: &content, Loader: loader}, nil
		})
	}}
	out := esbuild.Build(esbuild.BuildOptions{
		Bundle: true, EntryPoints: []string{entry}, Plugins: []esbuild.Plugin{plugin},
		Format: esbuild.FormatIIFE, GlobalName: "__dexDeclaration", Platform: esbuild.PlatformNeutral,
		Target: esbuild.ES2022, TreeShaking: esbuild.TreeShakingTrue, LogLevel: esbuild.LogLevelSilent,
		TsconfigRaw: "{}",
		Banner:      map[string]string{"js": "var definePlugin = (declaration) => declaration;"},
		Footer:      map[string]string{"js": "__dexDeclaration.default;"},
	})
	if len(out.Errors) != 0 {
		return nil, errors.New(strings.Join(esbuild.FormatMessages(out.Errors[:min(4, len(out.Errors))], esbuild.FormatMessagesOptions{Kind: esbuild.ErrorMessage, TerminalWidth: 120}), ""))
	}
	if len(out.OutputFiles) != 1 || len(out.OutputFiles[0].Contents) > maxPackage {
		return nil, errors.New("compiled script exceeds the size limit or produced multiple outputs")
	}
	return out.OutputFiles[0].Contents, nil
}

func (s *Service) compileSource(ctx context.Context, entry string, files map[string]string) (bundle, error) {
	code, err := buildSource(entry, files)
	if err != nil {
		return bundle{}, err
	}
	raw, err := json.Marshal(string(code))
	if err != nil {
		return bundle{}, err
	}
	result, err := s.inspectSandbox.Execute(ctx, readDeclaration, codemode.ExecuteOptions{
		Store: map[string]jsonv1.RawMessage{"pluginScript": raw},
	})
	if err != nil {
		return bundle{}, err
	}
	if !result.OK || len(result.Value) > maxPackage {
		return bundle{}, errors.New("could not read the default Plugin declaration within the inspection limits")
	}
	var encoded string
	var declaration struct {
		Manifest jsonv1.RawMessage `json:"manifest"`
		handlerList
	}
	if json.Unmarshal(result.Value, &encoded) != nil || json.Unmarshal([]byte(encoded), &declaration) != nil {
		return bundle{}, errors.New("invalid default Plugin declaration")
	}
	// The runtime evaluates the same compiled source. Only its handlers are used.
	script := append([]byte("globalThis.dexPlugin = (0, eval)("), raw...)
	script = append(script, []byte(")?.handlers;")...)
	manifest, err := normalizeSourceDeclaration(declaration.Manifest)
	if err != nil {
		return bundle{}, err
	}
	pkg, err := validatedBundle(manifest, script)
	if err != nil {
		return bundle{}, err
	}
	if err := validateHandlerList(pkg.view.Manifest, declaration.handlerList); err != nil {
		return bundle{}, err
	}
	return pkg, nil
}

func validateHandlerList(m api.PluginManifest, h handlerList) error {
	if m.Events != nil && (m.Events.Webhook != nil && !h.Webhook || m.Events.Poll != nil && !h.Poll) {
		return errors.New("provide a function for each declared event handler")
	}
	for _, tool := range tools(m) {
		if !slices.Contains(h.Tools, tool.Name) {
			return fmt.Errorf("provide a handler for tool %q", tool.Name)
		}
	}
	return nil
}

// normalizeSourceDeclaration maps the source notation to the manifest format.
func normalizeSourceDeclaration(data []byte) ([]byte, error) {
	var declaration map[string]jsontext.Value
	if err := json.Unmarshal(data, &declaration); err != nil {
		return nil, errors.New("invalid plugin declaration")
	}
	for _, name := range []string{"events", "tools"} {
		raw := declaration[name]
		if len(raw) == 0 || raw.Kind() == 'n' {
			continue
		}
		var module map[string]jsontext.Value
		if err := json.Unmarshal(raw, &module); err != nil {
			return nil, fmt.Errorf("invalid %s declaration", name)
		}
		// Existing source files can contain the retired approval field.
		if name == "tools" && module["definitions"].Kind() == '[' {
			var definitions []map[string]jsontext.Value
			if err := json.Unmarshal(module["definitions"], &definitions); err != nil {
				return nil, err
			}
			for _, tool := range definitions {
				delete(tool, "approval")
			}
			defs, err := json.Marshal(definitions, json.Deterministic(true))
			if err != nil {
				return nil, err
			}
			module["definitions"] = defs
		}
		fetch := module["fetch"]
		private := module["allowPrivateNetwork"]
		if len(private) != 0 && (len(fetch) == 0 || fetch.Kind() != '[') {
			return nil, errors.New("module allowPrivateNetwork requires an array of fetch permissions")
		}
		if len(fetch) != 0 && fetch.Kind() == '[' {
			permission := map[string]jsontext.Value{"origins": fetch}
			if len(private) != 0 {
				permission["allowPrivateNetwork"] = private
				delete(module, "allowPrivateNetwork")
			}
			encoded, err := json.Marshal(permission, json.Deterministic(true))
			if err != nil {
				return nil, err
			}
			if name == "events" {
				encoded, err = json.Marshal(map[string]jsontext.Value{"origins": jsontext.Value("[]"), "targets": encoded}, json.Deterministic(true))
				if err != nil {
					return nil, err
				}
			}
			module["fetch"] = encoded
		}
		encoded, err := json.Marshal(module, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		declaration[name] = encoded
	}
	return json.Marshal(declaration, json.Deterministic(true), jsontext.ReorderRawObjects(true))
}
