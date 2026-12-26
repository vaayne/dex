//go:build !js

package main

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
)

func canCheckAppUpdates(cx *core.Scope) bool {
	m := updater.CapabilityOf(cx).Managed
	return m == updater.ManagedSelf || m == updater.ManagedPage
}
