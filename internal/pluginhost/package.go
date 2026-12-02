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
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/api"
	"github.com/santhosh-tekuri/jsonschema/v6"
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
	// policyTool is an exact model tool name that a toolBefore policy decides.
	policyTool = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,127}$`)
)

// maxPolicyTools bounds the tools of one toolBefore policy.
const maxPolicyTools = 32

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
	if _, err := configSchema(m.Config.Schema); err != nil {
		return bundle{}, fmt.Errorf("config.schema: %w", err)
	}
	for _, tool := range tools(m) {
		if _, err := configSchema(tool.Parameters); err != nil {
			return bundle{}, fmt.Errorf("tool %s parameters: %w", tool.Name, err)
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

func parseManifest(data []byte) (api.PluginManifest, error) {
	var m api.PluginManifest
	if err := json.Unmarshal(data, &m, json.RejectUnknownMembers(true)); err != nil {
		return m, fmt.Errorf("plugin.json: %w", err)
	}
	// The removed Email adapter left Events in email/<sourceId> namespaces, so a JS plugin cannot take its name.
	if m.ApiVersion != 1 || !pluginName.MatchString(m.Name) || m.Name == "email" || !validKey(m.Version) || len(m.Version) > 64 {
		return m, errors.New("use apiVersion 1, an available lowercase name, and a version")
	}
	if m.Config.Schema == nil || !validSet(m.Config.Secrets, secretName.MatchString) {
		return m, errors.New("config requires an object schema and a list of distinct secret names")
	}
	webhook, poll := m.Trigger.Webhook, m.Trigger.Poll
	if webhook == nil && poll == nil || webhook != nil && (webhook.MaxBody < 1 || webhook.MaxBody > maxBody) ||
		poll != nil && (poll.IntervalSeconds < minPollSeconds || poll.IntervalSeconds > maxPollSeconds) {
		return m, errors.New("trigger requires a webhook with maxBody from 1 byte to 1 MiB, a poll every 60 to 86400 seconds, or both")
	}
	if m.Trigger.Events == nil || !validSet(m.Trigger.Objects, validType) || slices.Contains(m.Trigger.Objects, "*") && len(m.Trigger.Objects) != 1 {
		return m, errors.New("trigger requires distinct object types and an events map")
	}
	if m.Fetch != nil && (len(m.Fetch.Origins) > 16 || !validSet(m.Fetch.Origins, validOrigin)) {
		return m, errors.New("fetch requires up to 16 distinct origins in the form https://host or https://host:port")
	}
	for name, rule := range m.Trigger.Events {
		if !validType(name) || !validSet(rule.May, validRight) {
			return m, errors.New("each event type requires a list of distinct rights: createTask or resolveWait")
		}
	}
	if !validSet(hooks(m), func(h api.PluginHook) bool { return h == api.TaskChanged || h == api.ToolBefore }) {
		return m, errors.New("hooks can list task.changed and toolBefore")
	}
	if hasPolicy(m) != (m.ToolBefore != nil) || m.ToolBefore != nil && (len(m.ToolBefore.Tools) == 0 || len(m.ToolBefore.Tools) > maxPolicyTools || !validSet(m.ToolBefore.Tools, policyTool.MatchString)) {
		return m, errors.New("the toolBefore Hook requires toolBefore.tools: 1 to 32 distinct exact tool names, and toolBefore requires the Hook")
	}
	return m, checkTools(m)
}

func hooks(m api.PluginManifest) []api.PluginHook {
	if m.Hooks == nil {
		return []api.PluginHook{}
	}
	return *m.Hooks
}

// hasHook reports whether the manifest declares the task.changed Hook.
func hasHook(m api.PluginManifest) bool { return slices.Contains(hooks(m), api.TaskChanged) }

// hasPolicy reports whether the manifest declares the toolBefore Hook.
func hasPolicy(m api.PluginManifest) bool { return slices.Contains(hooks(m), api.ToolBefore) }

// policyTools are the tool names that the toolBefore Hook decides.
func policyTools(m api.PluginManifest) []string {
	if m.ToolBefore == nil {
		return []string{}
	}
	return m.ToolBefore.Tools
}

func tools(m api.PluginManifest) []api.PluginTool {
	if m.Tools == nil {
		return nil
	}
	return *m.Tools
}

// checkTools accepts at most 16 tools with distinct names, a description, and an object schema.
// Dex owns the sourceId argument, so a schema cannot declare it.
func checkTools(m api.PluginManifest) error {
	list := tools(m)
	names := make([]string, len(list))
	for i, tool := range list {
		names[i] = tool.Name
		description := strings.TrimSpace(tool.Description)
		if !toolName.MatchString(tool.Name) || len(m.Name)+1+len(tool.Name) > 64 || description == "" || len(tool.Description) > 1024 {
			return errors.New("each tool requires a name like file_ticket (up to 32 characters, and up to 64 with the plugin name) and a description up to 1024 bytes")
		}
		properties, ok := tool.Parameters["properties"].(map[string]any)
		_, hasSource := properties["sourceId"]
		data, err := json.Marshal(tool.Parameters)
		if tool.Parameters["type"] != "object" || tool.Parameters["properties"] != nil && !ok || hasSource || err != nil || len(data) > maxToolSchema {
			return errors.New("tool parameters require an object schema up to 16 KiB without a sourceId property")
		}
	}
	if len(list) > maxTools || !validSet(names, func(string) bool { return true }) {
		return errors.New("a plugin can declare up to 16 tools with distinct names")
	}
	return nil
}

func validKey(s string) bool { return s != "" && len(s) <= 512 && strings.TrimSpace(s) == s }

func validType(s string) bool { return validKey(s) && (s == "*" || !strings.ContainsAny(s, "*?[]")) }

func validRight(r api.PluginEventRight) bool { return r == api.CreateTask || r == api.ResolveWait }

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
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" &&
		!u.ForceQuery && u.Fragment == "" && origin(u) == s
}

// origin is the scheme and the lowercase host, with a port only when it is not 443.
func origin(u *url.URL) string {
	host, _ := strings.CutSuffix(strings.ToLower(u.Host), ":443")
	return u.Scheme + "://" + host
}

func permissions(m api.PluginManifest) api.PluginPermissions {
	origins := []string{}
	if m.Fetch != nil {
		origins = m.Fetch.Origins
	}
	names := []string{}
	for _, tool := range tools(m) {
		names = append(names, tool.Name)
	}
	return api.PluginPermissions{Secrets: m.Config.Secrets, Origins: origins, Objects: m.Trigger.Objects, Events: m.Trigger.Events, Tools: names, Hooks: hooks(m), ToolPolicies: policyTools(m)}
}

func sameSet[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[T]bool, len(a))
	for _, x := range a {
		set[x] = true
	}
	return validSet(b, func(x T) bool { return set[x] })
}

func samePermissions(a, b api.PluginPermissions) bool {
	return sameSet(a.Objects, b.Objects) && sameSet(a.Secrets, b.Secrets) && sameSet(a.Origins, b.Origins) && sameSet(a.Tools, b.Tools) && sameSet(a.Hooks, b.Hooks) && sameSet(a.ToolPolicies, b.ToolPolicies) && b.Events != nil &&
		maps.EqualFunc(a.Events, b.Events, func(a, b api.PluginEventPermission) bool { return sameSet(a.May, b.May) })
}

func configSchema(config api.PluginConfig) (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	// No loader: a schema cannot read files or the network.
	const uri = "https://dex.invalid/plugin-config.json"
	if err := compiler.AddResource(uri, map[string]any(config)); err != nil {
		return nil, err
	}
	return compiler.Compile(uri)
}
