package pluginhost

import (
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Pi-in-Go/PiG/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/pluginhost/native"
)

const (
	maxPackage = 5 << 20
	// PackageRequestLimit includes JSON escaping and file paths.
	PackageRequestLimit = 6*maxPackage + 1<<20
	maxBody             = 1 << 20
	minPollSeconds      = 60
	maxPollSeconds      = 86400
	maxTools            = 16
	// maxToolSchema bounds the encoded parameters of one tool. The model gets them in each request.
	maxToolSchema = 16 << 10
)

var (
	pluginName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	// A plugin name has no underscore, so <plugin>_<tool> names cannot collide between plugins.
	toolName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

// Builtin supplies an embedded script or a compiled Go plugin.
type Builtin struct {
	Native           *native.Plugin
	Source           []byte
	Manifest, Script []byte
}

type bundle struct {
	native           *native.Handlers
	view             api.PluginPackageView
	manifest, script []byte
}

func (b Builtin) bundle() (bundle, error) {
	if b.Native != nil {
		return validatedBundle(b.Native.Manifest, nil)
	}
	if len(b.Manifest) == 0 || len(b.Script) == 0 || len(b.Manifest)+len(b.Script) > maxPackage {
		return bundle{}, errors.New("package must contain non-empty manifest and script within 5 MiB")
	}
	return validatedBundle(b.Manifest, b.Script)
}

func validatedBundle(manifest, script []byte) (bundle, error) {
	if !utf8.Valid(script) {
		return bundle{}, errors.New("index.js must be UTF-8")
	}
	m, err := parseManifest(manifest, script == nil)
	if err != nil {
		return bundle{}, err
	}
	if m.Events != nil {
		if _, err := configSchema(m.Events.Config.Schema); err != nil {
			return bundle{}, errors.New("cannot compile the Events config schema")
		}
	}
	if m.Tools != nil {
		if _, err := configSchema(m.Tools.Config.Schema); err != nil {
			return bundle{}, errors.New("cannot compile the Tools config schema")
		}
		for _, tool := range tools(m) {
			if _, err := configSchema(tool.Parameters); err != nil {
				return bundle{}, fmt.Errorf("cannot compile parameters for tool %s", tool.Name)
			}
			// A CLI schema error would prevent the Bot from opening after a grant.
			if _, err := schema.Compile(map[string]any(tool.Parameters), schema.CompileOptions{UnresolvedRefs: schema.UnresolvedRefsReject}); err != nil {
				return bundle{}, fmt.Errorf("cannot compile CLI parameters for tool %s: %w", tool.Name, err)
			}
		}
	}
	return bundle{view: api.PluginPackageView{Manifest: m}, manifest: manifest, script: script}, nil
}

func decodeBase64(encoded string, limit int) ([]byte, error) {
	if len(encoded) > base64.StdEncoding.EncodedLen(limit) {
		return nil, errors.New("Base64 input exceeds the size limit")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) > limit {
		return nil, errors.New("invalid or oversized Base64 input")
	}
	return data, nil
}

// Use plain types to enforce unknown-member checks on manifests with OpenAPI unions.
type eventsManifest api.PluginEventsModule

func parseManifest(data []byte, compiled bool) (api.PluginManifest, error) {
	var raw struct {
		Native     *api.NativePluginInfo        `json:"native"`
		APIVersion api.PluginManifestApiVersion `json:"apiVersion"`
		Name       string                       `json:"name"`
		Version    string                       `json:"version"`
		Events     *eventsManifest              `json:"events"`
		Tools      *api.PluginToolsModule       `json:"tools"`
	}
	if err := json.Unmarshal(data, &raw, json.RejectUnknownMembers(true)); err != nil {
		return api.PluginManifest{}, errors.New("plugin declaration has an invalid or unknown field")
	}
	if compiled != (raw.Native != nil) {
		return api.PluginManifest{}, errors.New("native metadata requires a compiled plugin")
	}
	m := api.PluginManifest{Native: raw.Native, ApiVersion: raw.APIVersion, Name: raw.Name, Version: raw.Version, Events: (*api.PluginEventsModule)(raw.Events), Tools: raw.Tools}
	if m.ApiVersion != 2 || !pluginName.MatchString(m.Name) || !validKey(m.Version) || len(m.Version) > 64 || m.Events == nil && m.Tools == nil {
		return m, errors.New("use apiVersion 2, an available lowercase name, a version, and at least one module")
	}
	if events := m.Events; events != nil {
		if err := checkModuleConfig(events.Config); err != nil {
			return m, err
		}
		if v := events.View; v != nil {
			props, _ := events.Config.Schema["properties"].(map[string]any)
			field, _ := props[v.Primary].(map[string]any)
			if v.Layout != "archive" || field["type"] != "string" || events.Poll == nil {
				return m, errors.New("archive view requires a poll and a string config field")
			}
		}
		webhook, poll := events.Webhook, events.Poll
		if webhook == nil && poll == nil || webhook != nil && (webhook.MaxBody < 1 || webhook.MaxBody > maxBody) ||
			poll != nil && (poll.IntervalSeconds < minPollSeconds || poll.IntervalSeconds > maxPollSeconds) {
			return m, errors.New("the Events module requires a webhook with maxBody from 1 byte to 1 MiB, a poll every 60 to 86400 seconds, or both")
		}
		if fetch := events.Fetch; fetch != nil {
			if poll == nil || fetch.Targets != nil && (len(fetch.Origins) != 0 || fetch.AllowPrivateNetwork != nil) {
				return m, errors.New("events fetch requires a poll and one fetch allowlist")
			}
			if err := checkFetch(eventsFetch(fetch)); err != nil {
				return m, err
			}
		}
	}
	if err := checkTools(m); err != nil {
		return m, err
	}
	if info := m.Native; info != nil {
		if m.Events == nil || m.Events.Poll == nil || m.Events.Webhook != nil || m.Tools == nil || !validSet(info.BulkTools, func(name string) bool { return findTool(m, name) != nil }) {
			return m, errors.New("invalid native plugin capabilities")
		}
		for _, tool := range m.Tools.Definitions {
			if info.ToolAccess[tool.Name] == "" {
				return m, errors.New("missing native tool permissions")
			}
		}
	}
	return m, nil
}

func checkModuleConfig(config api.PluginModuleConfig) error {
	if !validSet(config.Secrets, secretName.MatchString) {
		return errors.New("module requires a list of distinct secret names")
	}
	return checkObjectSchema(config.Schema, false)
}

func tools(m api.PluginManifest) []api.PluginToolDefinition {
	if m.Tools == nil {
		return nil
	}
	return m.Tools.Definitions
}

func checkTools(m api.PluginManifest) error {
	module := m.Tools
	if module == nil {
		return nil
	}
	if err := checkModuleConfig(module.Config); err != nil {
		return err
	}
	if err := checkFetch(module.Fetch); err != nil {
		return err
	}
	list := tools(m)
	names := make([]string, len(list))
	for i, tool := range list {
		names[i] = tool.Name

		if !toolName.MatchString(tool.Name) || len(m.Name)+1+len(tool.Name) > 64 || strings.TrimSpace(tool.Description) == "" || len(tool.Description) > 1024 {
			return errors.New("each tool requires a name like file_ticket (up to 32 characters, and up to 64 with the plugin name) and a description up to 1024 bytes")
		}
		if err := checkObjectSchema(tool.Parameters, true); err != nil {
			return fmt.Errorf("tool %s parameters: %w", tool.Name, err)
		}
	}
	if len(list) == 0 || len(list) > maxTools || !validSet(names, func(string) bool { return true }) {
		return errors.New("the Tools module requires 1 to 16 tools with distinct names")
	}
	return nil
}

func checkFetch(fetch *api.PluginToolsFetch) error {
	if fetch != nil {
		origins := make([]string, 0, len(fetch.Origins))
		for _, target := range fetch.Origins {
			origins = append(origins, target.Origin)
			if len(target.Methods) == 0 || !validSet(target.Methods, func(method api.PluginToolsFetchOriginsMethods) bool {
				return slices.Contains(fetchMethods, string(method))
			}) {
				return errors.New("fetch requires a distinct method allowlist for each origin")
			}
		}
		if len(origins) < 1 || len(origins) > 16 || !validSet(origins, func(origin string) bool { return validFetchOrigin(origin, privateNetwork(fetch.AllowPrivateNetwork)) }) {
			return errors.New("fetch requires 1 to 16 distinct origins; HTTP requires allowPrivateNetwork")
		}
	}
	return nil
}

func checkObjectSchema(schema api.PluginConfig, requireObjectType bool) error {
	data, err := json.Marshal(schema)
	if err != nil || len(data) > maxToolSchema || schema == nil || requireObjectType && schema["type"] != "object" {
		return errors.New("use an object schema up to 16 KiB")
	}
	return nil
}

func validKey(s string) bool { return s != "" && len(s) <= 512 && strings.TrimSpace(s) == s }

func validType(s string) bool { return validKey(s) && !strings.ContainsAny(s, "*?[]") }

func validSet[T comparable](set []T, valid func(T) bool) bool {
	if set == nil {
		return false
	}
	seen := make(map[T]bool, len(set))
	for _, x := range set {
		if seen[x] || !valid(x) {
			return false
		}
		seen[x] = true
	}
	return true
}

func validFetchOrigin(s string, allowPrivate bool) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || allowPrivate && u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" &&
		!u.ForceQuery && u.Fragment == "" && fetchOrigin(u) == s
}

// origin is the scheme and the lowercase host, with a port only when it is not 443.
func origin(u *url.URL) string {
	host, _ := strings.CutSuffix(strings.ToLower(u.Host), ":443")
	return u.Scheme + "://" + host
}

func toolPermissions(m api.PluginManifest) api.PluginToolsPermissions {
	module := m.Tools
	out := api.PluginToolsPermissions{Fetch: module.Fetch, Secrets: module.Config.Secrets, Tools: []string{}}
	for _, tool := range module.Definitions {
		out.Tools = append(out.Tools, tool.Name)
	}
	return out
}

func privateNetwork(p *bool) bool { return p != nil && *p }

func eventsFetch(fetch *api.PluginEventsFetch) *api.PluginToolsFetch {
	if fetch == nil {
		return nil
	}
	if fetch.Targets != nil {
		return fetch.Targets
	}
	out := &api.PluginToolsFetch{AllowPrivateNetwork: fetch.AllowPrivateNetwork}
	for _, origin := range fetch.Origins {
		out.Origins = append(out.Origins, struct {
			Methods []api.PluginToolsFetchOriginsMethods `json:"methods"`
			Origin  string                               `json:"origin"`
		}{Methods: []api.PluginToolsFetchOriginsMethods{"GET", "HEAD"}, Origin: origin})
	}
	return out
}

type localSchemaLoader struct{}

func (localSchemaLoader) Load(string) (any, error) {
	return nil, errors.New("external schema references are disabled")
}

func configSchema(config api.PluginConfig) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(localSchemaLoader{})
	const uri = "https://dex.invalid/plugin-config.json"
	if err := compiler.AddResource(uri, map[string]any(config)); err != nil {
		return nil, err
	}
	return compiler.Compile(uri)
}
