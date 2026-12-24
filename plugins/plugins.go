// Package plugins embeds Dex's built-in plugin sources and SDK types.
package plugins

import (
	"embed"
	"io/fs"
	"slices"
	"strings"
)

// SDK holds the TypeScript declarations for Dex's plugin host API.
//
//go:embed sdk.d.ts
var SDK string

//go:embed *.ts
var embedded embed.FS

// File is one built-in plugin TypeScript source embedded in the binary.
type File struct {
	Name   string
	Source []byte
}

// Builtins returns all built-in plugins sorted by name.
func Builtins() []File {
	entries, err := fs.ReadDir(embedded, ".")
	if err != nil {
		return nil
	}
	var out []File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".d.ts") || strings.HasSuffix(name, ".test.ts") {
			continue
		}
		body, err := embedded.ReadFile(name)
		if err != nil {
			continue
		}
		out = append(out, File{Name: strings.TrimSuffix(name, ".ts"), Source: body})
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Source returns the embedded TypeScript source for a built-in plugin by name.
func Source(name string) []byte {
	body, err := embedded.ReadFile(name + ".ts")
	if err != nil {
		return nil
	}
	return body
}
