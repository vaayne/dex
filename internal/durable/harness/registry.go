package harness

import (
	"fmt"
	"slices"
	"sync"

	"github.com/vaayne/dex/internal/durable"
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
	for _, existing := range registrySnapshot(r.installed).Tasks() {
		for _, task := range extension.Tasks {
			if existing.Kind() == task.Kind() {
				return fmt.Errorf("task %q is already installed", task.Kind())
			}
		}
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
func (r registrySnapshot) Tools() []durable.RegistryTool {
	var all []durable.RegistryTool
	for _, extension := range r {
		for _, tool := range extension.Tools {
			all = append(all, durable.RegistryTool{Extension: extension, Tool: tool})
		}
	}
	return all
}
func (r registrySnapshot) Sections() []durable.RegistrySection {
	var all []durable.RegistrySection
	for _, extension := range r {
		for _, section := range extension.Sections {
			all = append(all, durable.RegistrySection{Extension: extension, Section: section})
		}
	}
	return all
}
func (r registrySnapshot) Tasks() []durable.AnyTask {
	var all []durable.AnyTask
	for _, extension := range r {
		all = append(all, extension.Tasks...)
	}
	return all
}
func (r registrySnapshot) Task(kind string) durable.AnyTask {
	for _, extension := range r {
		for _, task := range extension.Tasks {
			if task.Kind() == kind {
				return task
			}
		}
	}
	return nil
}
