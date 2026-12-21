// Package runtime defines the provider-independent OAR runtime adapter.
package runtime

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/session"
)

// ErrNotFound means a runtime executable could not be resolved.
var ErrNotFound = errors.New("oar: executable not found")

// Adapter describes one native runtime implementation.
type Adapter interface {
	ID() string
	Declaration(version string) contract.SessionCapabilityDeclaration
	SessionCapabilities() contract.SessionCapabilities
	Start(id, version string) *session.Session
	Resume(id, version string, raw []contract.RawEvent) *session.Session
}

// Registry holds the known runtime adapters in registration order.
type Registry struct {
	adapters []Adapter
}

func NewRegistry(adapters ...Adapter) *Registry {
	return &Registry{adapters: slices.Clone(adapters)}
}

func (r *Registry) Adapters() []Adapter {
	return slices.Clone(r.adapters)
}

func (r *Registry) Adapter(id string) (Adapter, bool) {
	for _, adapter := range r.adapters {
		if adapter.ID() == id {
			return adapter, true
		}
	}
	return nil, false
}

// VersionNumber extracts the first x.y.z semantic version from provider --version output.
func VersionNumber(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return (r < '0' || r > '9') && r != '.'
	})
	for _, field := range fields {
		parts := strings.Split(field, ".")
		if len(parts) < 3 {
			continue
		}
		ok := true
		for _, p := range parts[:3] {
			if _, err := strconv.Atoi(p); err != nil {
				ok = false
				break
			}
		}
		if ok {
			return strings.Join(parts[:3], ".")
		}
	}
	return ""
}

// SemverAtLeast reports v >= want. Unknown versions never satisfy a gate.
func SemverAtLeast(v, want string) bool {
	a := strings.Split(VersionNumber(v), ".")
	b := strings.Split(want, ".")
	if len(a) != 3 || len(b) != 3 {
		return false
	}
	for i := range 3 {
		ai, _ := strconv.Atoi(a[i])
		bi, _ := strconv.Atoi(b[i])
		if ai != bi {
			return ai > bi
		}
	}
	return true
}
