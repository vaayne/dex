//go:build !darwin || tvos || watchos

package webview

// SupportsHTMLPreview reports whether the native workspace has an isolated preview view.
func SupportsHTMLPreview() bool { return false }
