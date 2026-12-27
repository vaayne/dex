package harness

import (
	"fmt"
	"slices"
	"sync"

	"github.com/vaayne/dex/harness/durable"
)

type Registry interface {
	Uninstall(*durable.Extension)
	Subscribe(func()) func()
	Install(*durable.Extension) error
	Snapshot() durable.RegistrySnapshot
}

type registry struct {
	mu        sync.RWMutex
	installed []*durable.Extension
	listeners map[*func()]struct{}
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
	if err := r.add(extension); err != nil {
		r.mu.Unlock()
		return err
	}
	r.notify()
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

func (r *registry) add(ext *durable.Extension) error {
	snapshot := registrySnapshot(r.installed)
	if snapshot.Extension(ext.Name) != nil {
		return fmt.Errorf("extension %q is already installed", ext.Name)
	}
	seen := map[string]bool{}
	for _, task := range ext.Tasks {
		def, ok := task.(*TaskDefinition)
		if !ok || def == nil || def.Name == "" || def.Revision < 1 || def.Start == nil || len(def.Phases) == 0 {
			return fmt.Errorf("invalid task in extension %q", ext.Name)
		}
		if err := durable.CheckIdentity("Task kind", def.Name); err != nil {
			return err
		}
		if seen[def.Name] || snapshot.Task(def.Name) != nil {
			return fmt.Errorf("duplicate task %q", def.Name)
		}
		seen[def.Name] = true
	}
	r.installed = append(r.installed, ext)
	return nil
}

func (r *registry) Uninstall(ext *durable.Extension) {
	r.mu.Lock()
	i := slices.Index(r.installed, ext)
	if i < 0 {
		r.mu.Unlock()
		return
	}
	r.installed = slices.Delete(r.installed, i, i+1)
	r.notify()
}

func (r *registry) Subscribe(fn func()) func() {
	r.mu.Lock()
	if r.listeners == nil {
		r.listeners = make(map[*func()]struct{})
	}
	r.listeners[&fn] = struct{}{}
	r.mu.Unlock()
	return func() { r.mu.Lock(); delete(r.listeners, &fn); r.mu.Unlock() }
}

// Release the lock before listeners read the published snapshot.
func (r *registry) notify() {
	listeners := make([]func(), 0, len(r.listeners))
	for fn := range r.listeners {
		listeners = append(listeners, *fn)
	}
	r.mu.Unlock()
	for _, fn := range listeners {
		fn()
	}
}

func (r registrySnapshot) Tasks() []durable.AnyTask {
	tasks := []durable.AnyTask{GenerationTask, ToolTask, CompactionTask}
	for _, ext := range r {
		tasks = append(tasks, ext.Tasks...)
	}
	return tasks
}
func (r registrySnapshot) Task(kind string) durable.AnyTask {
	for _, task := range r.Tasks() {
		if task.Kind() == kind {
			return task
		}
	}
	return nil
}
