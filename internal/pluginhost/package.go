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
)

var (
	pluginName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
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
	if _, err := configSchema(m.Config.Schema); err != nil {
		return bundle{}, fmt.Errorf("config.schema: %w", err)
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
	if m.ApiVersion != 1 || !pluginName.MatchString(m.Name) || m.Name == "github" || m.Name == "email" || !validKey(m.Version) || len(m.Version) > 64 {
		return m, errors.New("use apiVersion 1, an available lowercase name, and a version")
	}
	if m.Config.Schema == nil || !validSet(m.Config.Secrets, secretName.MatchString) {
		return m, errors.New("config requires an object schema and a list of distinct secret names")
	}
	if m.Trigger.Webhook.MaxBody < 1 || m.Trigger.Webhook.MaxBody > maxBody || m.Trigger.Events == nil ||
		!validSet(m.Trigger.Objects, validType) || slices.Contains(m.Trigger.Objects, "*") && len(m.Trigger.Objects) != 1 {
		return m, errors.New("trigger requires maxBody from 1 byte to 1 MiB, distinct object types, and an events map")
	}
	for name, rule := range m.Trigger.Events {
		if !validType(name) || !validSet(rule.May, validRight) {
			return m, errors.New("each event type requires a list of distinct rights: createTask or resolveWait")
		}
	}
	return m, nil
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

func permissions(m api.PluginManifest) api.PluginPermissions {
	return api.PluginPermissions{Secrets: m.Config.Secrets, Objects: m.Trigger.Objects, Events: m.Trigger.Events}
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
	return sameSet(a.Objects, b.Objects) && sameSet(a.Secrets, b.Secrets) && b.Events != nil &&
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
