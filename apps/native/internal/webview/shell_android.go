//go:build android

package webview

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func androidShellOption() nsgo.Option {
	return nsgo.Component(dexShellComponent, func(cx *core.NativeContext) core.NativeComponent {
		return androidShell{emit: cx.Emit}
	})
}

type androidShell struct{ emit func(string, any) }

func (androidShell) View() any           { return "io.recally.dex.ShellView" }
func (androidShell) SetProp(string, any) {}
func (androidShell) Command(string, any) {}
func (androidShell) Close()              {}

func (w androidShell) ViewEvent(name string, args []any) {
	switch name {
	case "attached":
		w.emit(name, nil)
	case "localStatic", "shellMessage", "profileCleared":
		if len(args) == 1 {
			w.emit(name, args[0])
		}
	}
}

type registeredShell struct {
	id       uint64
	testID   string
	attached bool
	send     func(string, any)
}

type pendingProfileClear struct {
	id            string
	target        string
	preferConnect bool
	dispatched    bool
	timer         *time.Timer
	done          func(supported bool, err error)
}

type profileClearedEvent struct {
	ID        string `json:"id"`
	Supported bool   `json:"supported"`
	OK        bool   `json:"ok"`
	Error     string `json:"error"`
}

var (
	shellRegistryMu  sync.Mutex
	shellSeq         atomic.Uint64
	registeredShells []*registeredShell
	pendingClears    = map[string]*pendingProfileClear{}
)

func registerShellInstance(testID string, send func(string, any)) func() {
	entry := &registeredShell{id: shellSeq.Add(1), testID: testID, send: send}
	shellRegistryMu.Lock()
	registeredShells = append(registeredShells, entry)
	shellRegistryMu.Unlock()
	return func() {
		shellRegistryMu.Lock()
		for i, item := range registeredShells {
			if item.id == entry.id {
				registeredShells = append(registeredShells[:i], registeredShells[i+1:]...)
				break
			}
		}
		shellRegistryMu.Unlock()
	}
}

func pickShellLocked(preferConnect bool) *registeredShell {
	if preferConnect {
		for i := len(registeredShells) - 1; i >= 0; i-- {
			if registeredShells[i].testID == "workspace-connect-shell" && registeredShells[i].attached {
				return registeredShells[i]
			}
		}
		return nil
	}
	for i := len(registeredShells) - 1; i >= 0; i-- {
		if registeredShells[i].attached {
			return registeredShells[i]
		}
	}
	if len(registeredShells) > 0 {
		return registeredShells[len(registeredShells)-1]
	}
	return nil
}

func onShellAttached(testID string) {
	type dispatch struct {
		send    func(string, any)
		payload string
	}
	var toSend []dispatch
	shellRegistryMu.Lock()
	for i := len(registeredShells) - 1; i >= 0; i-- {
		if registeredShells[i].testID == testID && !registeredShells[i].attached {
			registeredShells[i].attached = true
			break
		}
	}
	for _, pending := range pendingClears {
		if pending.dispatched {
			continue
		}
		target := pickShellLocked(pending.preferConnect)
		if target == nil {
			continue
		}
		payload, err := json.Marshal(struct {
			ID     string `json:"id"`
			Target string `json:"target"`
		}{ID: pending.id, Target: pending.target})
		if err != nil {
			continue
		}
		pending.dispatched = true
		toSend = append(toSend, dispatch{send: target.send, payload: string(payload)})
	}
	shellRegistryMu.Unlock()
	for _, item := range toSend {
		item.send("clearProfile", item.payload)
	}
}

func onShellProfileCleared(raw string) {
	var res profileClearedEvent
	if json.Unmarshal([]byte(raw), &res) != nil || res.ID == "" {
		return
	}
	finishProfileClear(res)
}

func finishProfileClear(res profileClearedEvent) {
	shellRegistryMu.Lock()
	pending, ok := pendingClears[res.ID]
	if ok {
		delete(pendingClears, res.ID)
	}
	shellRegistryMu.Unlock()
	if !ok {
		return
	}
	pending.timer.Stop()
	if !res.OK {
		msg := res.Error
		if msg == "" {
			msg = "Android could not clear the workspace profile"
		}
		pending.done(res.Supported, errors.New(msg))
		return
	}
	pending.done(res.Supported, nil)
}

func requestAndroidProfileClear(cx *core.Scope, target string, preferConnect bool, done func(supported bool, err error)) {
	id := fmt.Sprintf("profile-%d", shellSeq.Add(1))
	payloadBytes, err := json.Marshal(struct {
		ID     string `json:"id"`
		Target string `json:"target"`
	}{ID: id, Target: target})
	if err != nil {
		cx.Post(func() { done(false, err) })
		return
	}
	pending := &pendingProfileClear{
		id:            id,
		target:        target,
		preferConnect: preferConnect,
		done: func(supported bool, err error) {
			cx.Post(func() { done(supported, err) })
		},
	}
	pending.timer = time.AfterFunc(10*time.Second, func() {
		finishProfileClear(profileClearedEvent{
			ID:    id,
			Error: "Android timed out clearing the workspace profile",
		})
	})
	shellRegistryMu.Lock()
	pendingClears[id] = pending
	shell := pickShellLocked(preferConnect)
	if shell != nil {
		pending.dispatched = true
	}
	shellRegistryMu.Unlock()
	if shell != nil {
		shell.send("clearProfile", string(payloadBytes))
	}
}
