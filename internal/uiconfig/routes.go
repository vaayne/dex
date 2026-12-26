// Package uiconfig holds lightweight cross-platform UI configuration shared by
// native clients, WebAssembly shells, and the embedded React Web Surface.
package uiconfig

import (
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

// RoutesJSON is the canonical workspace route manifest shared by Go and Web.
//
//go:embed routes.json
var RoutesJSON []byte

// RouteOwner identifies which layer renders a matched route.
type RouteOwner string

const (
	RouteOwnerNative   RouteOwner = "native"
	RouteOwnerSurface  RouteOwner = "surface"
	RouteOwnerRedirect RouteOwner = "redirect"
)

// RouteSpec describes a single canonical route, redirect, or alias.
type RouteSpec struct {
	ID      string     `json:"id"`
	Pattern string     `json:"pattern"`
	Owner   RouteOwner `json:"owner"`
	Target  string     `json:"target,omitempty"`
	Search  []string   `json:"search,omitempty"`
}

// RouteManifest is the decoded workspace route table.
type RouteManifest struct {
	Version     int         `json:"version"`
	DefaultPath string      `json:"defaultPath"`
	Routes      []RouteSpec `json:"routes"`
}

// RouteMatch is the result of resolving a path against the manifest.
type RouteMatch struct {
	Path   string
	Spec   RouteSpec
	Params map[string]string
}

var loadManifest = sync.OnceValues(func() (RouteManifest, error) {
	return ParseManifest(RoutesJSON)
})

// Manifest returns the validated embedded workspace route manifest.
func Manifest() RouteManifest {
	m, err := loadManifest()
	if err != nil {
		panic(fmt.Sprintf("uiconfig: invalid embedded routes.json: %v", err))
	}
	return m
}

// ParseManifest decodes and validates a route manifest JSON payload.
func ParseManifest(data []byte) (RouteManifest, error) {
	var m RouteManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return RouteManifest{}, fmt.Errorf("unmarshal routes manifest: %w", err)
	}
	if m.Version != 1 {
		return RouteManifest{}, fmt.Errorf("unsupported routes manifest version %d", m.Version)
	}
	if !strings.HasPrefix(m.DefaultPath, "/") {
		return RouteManifest{}, errors.New("defaultPath must start with '/'")
	}
	seenIDs := make(map[string]struct{}, len(m.Routes))
	seenPatterns := make(map[string]struct{}, len(m.Routes))
	for _, r := range m.Routes {
		if r.ID == "" || !strings.HasPrefix(r.Pattern, "/") {
			return RouteManifest{}, fmt.Errorf("invalid route entry id=%q pattern=%q", r.ID, r.Pattern)
		}
		if _, dup := seenIDs[r.ID]; dup {
			return RouteManifest{}, fmt.Errorf("duplicate route id %q", r.ID)
		}
		seenIDs[r.ID] = struct{}{}
		if _, dup := seenPatterns[r.Pattern]; dup {
			return RouteManifest{}, fmt.Errorf("duplicate route pattern %q", r.Pattern)
		}
		seenPatterns[r.Pattern] = struct{}{}
		switch r.Owner {
		case RouteOwnerNative, RouteOwnerSurface:
		case RouteOwnerRedirect:
			if !strings.HasPrefix(r.Target, "/") {
				return RouteManifest{}, fmt.Errorf("redirect route %q missing target", r.ID)
			}
		default:
			return RouteManifest{}, fmt.Errorf("route %q has unknown owner %q", r.ID, r.Owner)
		}
	}
	return m, nil
}

// Resolve matches rawPath against the manifest, following redirects (at most 4
// hops) while preserving query parameters and fragments.
func (m RouteManifest) Resolve(rawPath string) (RouteMatch, bool) {
	current := normalizeRawPath(rawPath)
	if current == "" {
		return RouteMatch{}, false
	}

	for range 4 {
		u, err := url.Parse(current)
		if err != nil || u.Scheme != "" || u.Host != "" {
			return RouteMatch{}, false
		}
		pathname := cleanPathname(u.Path)
		spec, params, ok := m.matchPathname(pathname)
		if !ok {
			return RouteMatch{}, false
		}
		if spec.Owner != RouteOwnerRedirect {
			return RouteMatch{
				Path:   formatURL(pathname, u.RawQuery, u.Fragment),
				Spec:   spec,
				Params: params,
			}, true
		}
		next, ok := expandRedirect(spec.Target, params, u.RawQuery, u.Fragment)
		if !ok {
			return RouteMatch{}, false
		}
		current = next
	}
	return RouteMatch{}, false
}

// IsSurfacePath reports whether rawPath resolves to a keep-alive Web Surface route.
func (m RouteManifest) IsSurfacePath(rawPath string) bool {
	res, ok := m.Resolve(rawPath)
	return ok && res.Spec.Owner == RouteOwnerSurface
}

// IsNativePath reports whether rawPath resolves to an NSGo-owned route.
func (m RouteManifest) IsNativePath(rawPath string) bool {
	res, ok := m.Resolve(rawPath)
	return ok && res.Spec.Owner == RouteOwnerNative
}

func (m RouteManifest) matchPathname(pathname string) (RouteSpec, map[string]string, bool) {
	pathSegs := splitSegments(pathname)
	for _, spec := range m.Routes {
		patternSegs := splitSegments(spec.Pattern)
		if len(patternSegs) != len(pathSegs) {
			continue
		}
		var params map[string]string
		matched := true
		for i, pat := range patternSegs {
			seg := pathSegs[i]
			if name, isParam := strings.CutPrefix(pat, "$"); isParam {
				if seg == "" || (name == "sessionId" && !isPositiveInt(seg)) {
					matched = false
					break
				}
				if params == nil {
					params = make(map[string]string, 2)
				}
				params[name] = seg
				continue
			}
			if pat != seg {
				matched = false
				break
			}
		}
		if matched {
			return spec, params, true
		}
	}
	return RouteSpec{}, nil, false
}

func expandRedirect(target string, params map[string]string, rawQuery, fragment string) (string, bool) {
	resolved := target
	for k, v := range params {
		resolved = strings.ReplaceAll(resolved, "$"+k, v)
	}
	tu, err := url.Parse(resolved)
	if err != nil {
		return "", false
	}
	q := tu.RawQuery
	if q == "" {
		q = rawQuery
	}
	frag := tu.Fragment
	if frag == "" {
		frag = fragment
	}
	return formatURL(cleanPathname(tu.Path), q, frag), true
}

func normalizeRawPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") || strings.ContainsRune(trimmed, '\\') {
		return ""
	}
	return trimmed
}

func cleanPathname(pathname string) string {
	if pathname == "" || pathname == "/" {
		return "/"
	}
	cleaned := strings.TrimRight(pathname, "/")
	if cleaned == "" {
		return "/"
	}
	return cleaned
}

func splitSegments(pathname string) []string {
	trimmed := strings.Trim(pathname, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func isPositiveInt(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func formatURL(pathname, rawQuery, fragment string) string {
	var b strings.Builder
	b.WriteString(pathname)
	if rawQuery != "" {
		b.WriteByte('?')
		b.WriteString(rawQuery)
	}
	if fragment != "" {
		b.WriteByte('#')
		b.WriteString(fragment)
	}
	return b.String()
}
