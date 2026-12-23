package pluginhost

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Pi-in-Go/PiG/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/vaayne/dex/internal/api"
)

const (
	maxPackage = 5 << 20
	maxZip     = maxPackage + 128<<10
	// PackageRequestLimit includes Base64 expansion and the confirmed permissions.
	PackageRequestLimit = (maxZip*4+2)/3 + maxPackage + 64<<10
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

// Builtin supplies one embedded package without an import from the host to the plugin.
type Builtin struct {
	Manifest, Script []byte
}

type bundle struct {
	view                      api.PluginPackageView
	archive, manifest, script []byte
}

func (b Builtin) zip() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, file := range []struct {
		name string
		data []byte
	}{{"plugin.json", b.Manifest}, {"index.js", b.Script}} {
		w, err := zw.Create(file.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func unpack(archive []byte) (bundle, error) {
	manifest, script, err := packageFiles(archive)
	if err != nil {
		return bundle{}, err
	}
	if !utf8.Valid(script) {
		return bundle{}, errors.New("index.js must be UTF-8")
	}
	m, err := parseManifest(manifest)
	if err != nil {
		return bundle{}, err
	}
	if m.Sources != nil {
		if _, err := configSchema(m.Sources.Config.Schema); err != nil {
			return bundle{}, errors.New("cannot compile the Sources config schema")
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
	digest := sha256.Sum256(archive)
	return bundle{view: api.PluginPackageView{Manifest: m, Digest: hex.EncodeToString(digest[:]), Permissions: permissions(m)}, archive: archive, manifest: manifest, script: script}, nil
}

func packageFiles(archive []byte) (manifest, script []byte, err error) {
	if len(archive) > maxZip {
		return nil, nil, errors.New("ZIP exceeds the upload limit")
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, nil, fmt.Errorf("open ZIP: %w", err)
	}
	if len(zr.File) != 2 {
		return nil, nil, errors.New("ZIP must contain only plugin.json and index.js")
	}
	remaining := int64(maxPackage)
	for _, f := range zr.File {
		var dst *[]byte
		switch f.Name {
		case "plugin.json":
			dst = &manifest
		case "index.js":
			dst = &script
		default:
			return nil, nil, errors.New("ZIP must contain only plugin.json and index.js")
		}
		if *dst != nil || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 {
			return nil, nil, fmt.Errorf("ZIP must contain one non-empty regular %s", f.Name)
		}
		if f.UncompressedSize64 > uint64(remaining) {
			return nil, nil, errors.New("unpacked package exceeds 5 MiB")
		}
		r, err := f.Open()
		if err != nil {
			return nil, nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(r, remaining+1))
		if err := errors.Join(readErr, r.Close()); err != nil {
			return nil, nil, err
		}
		remaining -= int64(len(data))
		if remaining < 0 {
			return nil, nil, errors.New("unpacked package exceeds 5 MiB")
		}
		*dst = data
	}
	return manifest, script, nil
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
type sourceManifest api.PluginSourcesModule

func parseManifest(data []byte) (api.PluginManifest, error) {
	var raw struct {
		APIVersion api.PluginManifestApiVersion `json:"apiVersion"`
		Name       string                       `json:"name"`
		Version    string                       `json:"version"`
		Sources    *sourceManifest              `json:"sources"`
		Tools      *api.PluginToolsModule       `json:"tools"`
	}
	if err := json.Unmarshal(data, &raw, json.RejectUnknownMembers(true)); err != nil {
		return api.PluginManifest{}, errors.New("plugin.json has an invalid or unknown field")
	}
	m := api.PluginManifest{ApiVersion: raw.APIVersion, Name: raw.Name, Version: raw.Version, Sources: (*api.PluginSourcesModule)(raw.Sources), Tools: raw.Tools}
	if m.ApiVersion != 2 || !pluginName.MatchString(m.Name) || m.Name == "email" || !validKey(m.Version) || len(m.Version) > 64 || m.Sources == nil && m.Tools == nil {
		return m, errors.New("use apiVersion 2, an available lowercase name, a version, and at least one module")
	}
	if sources := m.Sources; sources != nil {
		if err := checkModuleConfig(sources.Config); err != nil {
			return m, err
		}
		webhook, poll := sources.Webhook, sources.Poll
		if webhook == nil && poll == nil || webhook != nil && (webhook.MaxBody < 1 || webhook.MaxBody > maxBody) ||
			poll != nil && (poll.IntervalSeconds < minPollSeconds || poll.IntervalSeconds > maxPollSeconds) {
			return m, errors.New("the Sources module requires a webhook with maxBody from 1 byte to 1 MiB, a poll every 60 to 86400 seconds, or both")
		}
		if fetch := sources.Fetch; fetch != nil && (poll == nil || len(fetch.Origins) < 1 || len(fetch.Origins) > 16 || !validSet(fetch.Origins, validOrigin)) {
			return m, errors.New("the Sources fetch configuration requires a poll and 1 to 16 distinct HTTPS origins")
		}
	}
	return m, checkTools(m)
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
	if fetch := module.Fetch; fetch != nil {
		origins := make([]string, 0, len(fetch.Origins))
		for _, target := range fetch.Origins {
			origins = append(origins, target.Origin)
			if len(target.Methods) == 0 || !validSet(target.Methods, func(method api.PluginToolsFetchOriginsMethods) bool {
				return slices.Contains(fetchMethods, string(method))
			}) {
				return errors.New("the Tools fetch configuration requires a distinct method allowlist for each origin")
			}
		}
		if len(origins) < 1 || len(origins) > 16 || !validSet(origins, validOrigin) {
			return errors.New("the Tools fetch configuration requires 1 to 16 distinct HTTPS origins")
		}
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

// validOrigin accepts only the canonical form, so the confirmed text is the text that the host compares.
func validOrigin(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" &&
		!u.ForceQuery && u.Fragment == "" && origin(u) == s
}

// origin is the scheme and the lowercase host, with a port only when it is not 443.
func origin(u *url.URL) string {
	host, _ := strings.CutSuffix(strings.ToLower(u.Host), ":443")
	return u.Scheme + "://" + host
}

func permissions(m api.PluginManifest) api.PluginPermissions {
	var out api.PluginPermissions
	if m.Sources != nil {
		out.Sources = &struct {
			Fetch   *api.PluginSourcesFetch `json:"fetch,omitempty"`
			Secrets []string                `json:"secrets"`
		}{Fetch: m.Sources.Fetch, Secrets: m.Sources.Config.Secrets}
	}
	if m.Tools != nil {
		names := make([]string, 0, len(m.Tools.Definitions))
		for _, tool := range tools(m) {
			names = append(names, tool.Name)
		}
		out.Tools = &api.PluginToolsPermissions{Fetch: m.Tools.Fetch, Secrets: m.Tools.Config.Secrets, Tools: names}
	}
	return out
}

func samePermissions(a, b api.PluginPermissions) bool {
	return subsetSources(a, b) && subsetSources(b, a) && subsetTools(a, b) && subsetTools(b, a)
}

func subsetSources(a, b api.PluginPermissions) bool {
	if a.Sources == nil {
		return true
	}
	if b.Sources == nil || !subset(a.Sources.Secrets, b.Sources.Secrets) {
		return false
	}
	return a.Sources.Fetch == nil || b.Sources.Fetch != nil && subset(a.Sources.Fetch.Origins, b.Sources.Fetch.Origins)
}

func subsetTools(a, b api.PluginPermissions) bool {
	if a.Tools == nil {
		return true
	}
	if b.Tools == nil || !subset(a.Tools.Secrets, b.Tools.Secrets) || !subset(a.Tools.Tools, b.Tools.Tools) {
		return false
	}
	if a.Tools.Fetch == nil {
		return true
	}
	if b.Tools.Fetch == nil {
		return false
	}
	for _, target := range a.Tools.Fetch.Origins {
		index := slices.IndexFunc(b.Tools.Fetch.Origins, func(t struct {
			Methods []api.PluginToolsFetchOriginsMethods `json:"methods"`
			Origin  string                               `json:"origin"`
		}) bool {
			return t.Origin == target.Origin
		})
		if index < 0 || !subset(target.Methods, b.Tools.Fetch.Origins[index].Methods) {
			return false
		}
	}
	return true
}

func subset[T comparable](a, b []T) bool {
	for _, item := range a {
		if !slices.Contains(b, item) {
			return false
		}
	}
	return true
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
