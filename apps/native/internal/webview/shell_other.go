//go:build !android

package webview

func registerShellInstance(_ string, _ func(string, any)) func() { return func() {} }
func onShellAttached(_ string)                                   {}
func onShellProfileCleared(_ string)                             {}
