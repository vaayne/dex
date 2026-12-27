package harness

import (
	"fmt"
	"slices"
	"sync"

	"github.com/vaayne/dex/harness/durable"
)

type Registry interface {
	Install(*durable.Extension) error
	Snapshot() durable.RegistrySnapshot
}

type registry struct {
	mu        sync.RWMutex
	installed []*durable.Extension
}

func CreateRegistry() Registry { return &registry{} }

func (r *registry) Install(extension *durable.Extension) error {
	if extension == nil {
		return fmt.Errorf("nil extension")
	}
	if err := durable.CheckIdentity("Extension name", extension.Name); err != nil {
		return err
	}
	tools := make(map[string]bool)
	for _, tool := range extension.Tools {
		if tool == nil {
			return fmt.Errorf("nil tool in extension %q", extension.Name)
		}
		if err := durable.CheckIdentity("Tool name", tool.Name); err != nil {
			return err
		}
		if tools[tool.Name] {
			return fmt.Errorf("duplicate tool %q in extension %q", tool.Name, extension.Name)
		}
		tools[tool.Name] = true
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if registrySnapshot(r.installed).Extension(extension.Name) != nil {
		return fmt.Errorf("extension %q is already installed", extension.Name)
	}
	r.installed = append(r.installed, extension)
	return nil
}

func (r *registry) Snapshot() durable.RegistrySnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return registrySnapshot(slices.Clone(r.installed))
}

type registrySnapshot []*durable.Extension

func (r registrySnapshot) Installed() []*durable.Extension { return slices.Clone(r) }
func (r registrySnapshot) Extension(name string) *durable.Extension {
	for _, extension := range r {
		if extension.Name == name {
			return extension
		}
	}
	return nil
}
