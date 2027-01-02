//go:build android

package webview

import (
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
	if (name == "localStatic" || name == "shellMessage") && len(args) == 1 {
		w.emit(name, args[0])
	}
}
