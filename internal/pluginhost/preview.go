package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/recally-io/dex/internal/api"
)

// toolCallPreview is the full call of a plugin tool that the Owner approves.
type toolCallPreview struct {
	Tool string `json:"tool"`
	// Arguments are the effective arguments of the call, with sourceId.
	Arguments map[string]any `json:"arguments"`
	Plugin    struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Digest  string `json:"digest"`
	} `json:"plugin"`
	Source struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"source"`
	// Config is the plugin config with the Source config over it: the config that the call gets.
	Config api.PluginConfig `json:"config"`
	// Secrets are the names of the secrets that the call gets. Their values are never shown.
	Secrets []string `json:"secrets"`
	// FetchOrigins are the origins that the plugin may reach.
	FetchOrigins []string `json:"fetchOrigins"`
}

// ToolPreview returns the full call of a plugin tool for the Owner: the effective arguments, and
// the plugin, Source and config that choose its target. It names the secrets of the call but holds
// no secret value. Characters that a person cannot see, such as non-ASCII spaces and format
// characters, are JSON escapes, so the text shows them and still decodes to the same call.
// ok is false when Dex cannot show the call in full: the call has no enabled Source of the plugin,
// or the plugin or Source changed after the policies decided the call.
func (s *Service) ToolPreview(ctx context.Context, tool string, arguments map[string]any, b ToolBinding) (string, bool, error) {
	if s == nil || b.SourceID == "" {
		return "", false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := s.q.GetSourceState(ctx, b.SourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if state.PluginSource.PluginName != b.Plugin || state.Digest != b.Digest || state.PluginGeneration != b.Generation || state.PluginSource.Generation != b.SourceGeneration {
		return "", false, nil
	}
	manifest, err := parseManifest([]byte(state.Manifest))
	if err != nil {
		return "", false, err
	}
	wide, err := decodeConfig(state.PluginConfig)
	if err != nil {
		return "", false, err
	}
	narrow, err := decodeConfig(state.PluginSource.Config)
	if err != nil {
		return "", false, err
	}
	p := toolCallPreview{Tool: tool, Arguments: arguments, Config: mergeConfig(wide, narrow), Secrets: manifest.Config.Secrets}
	p.Plugin.Name, p.Plugin.Version, p.Plugin.Digest = b.Plugin, manifest.Version, state.Digest
	p.Source.ID, p.Source.Name = state.PluginSource.ID, state.PluginSource.Name
	if manifest.Fetch != nil {
		p.FetchOrigins = manifest.Fetch.Origins
	}
	data, err := json.Marshal(p, json.Deterministic(true), jsontext.WithIndentPrefix(""), jsontext.WithIndent("  "))
	if err != nil {
		return "", false, fmt.Errorf("tool call preview: %w", err)
	}
	return visibleJSON(data), true, nil
}

// visibleJSON escapes each character of JSON text that a person cannot see or tell apart: ASCII
// DEL, and non-ASCII characters other than letters, digits, punctuation and symbols. Such characters
// occur only in strings, where a \u escape has the same value.
func visibleJSON(data []byte) string {
	var b strings.Builder
	b.Grow(len(data))
	for _, r := range string(data) {
		switch {
		case r == '\n' || r >= ' ' && r < 0x7f:
			b.WriteRune(r)
		case r > 0x7f && unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S):
			b.WriteRune(r)
		case r > 0xffff:
			r1, r2 := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}
