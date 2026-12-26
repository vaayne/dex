//go:build !js

package main

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
)

const (
	maxShareFiles = 10
	maxShareBytes = 10 << 20
)

type sharedDraft struct {
	BotID string       `json:"botId,omitempty"`
	Text  string       `json:"text"`
	Files []sharedFile `json:"files,omitzero"`
}

type sharedFile struct {
	Name string `json:"name"`
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

func readSharedDraft(items []mobile.SharedItem) sharedDraft {
	var draft sharedDraft
	var text, skipped []string
	remaining := int64(maxShareBytes)
	for _, item := range items {
		if item.Text != "" {
			text = append(text, item.Text)
		}
		if item.Path == "" {
			continue
		}
		name := cmp.Or(item.Name, filepath.Base(item.Path))
		if len(draft.Files) < maxShareFiles {
			data, ok := readSharedFile(item.Path, remaining)
			remaining -= int64(len(data))
			if ok {
				draft.Files = append(draft.Files, sharedFile{Name: name, MIME: item.MIME, Data: data})
				continue
			}
		}
		skipped = append(skipped, name)
	}
	if len(skipped) != 0 {
		text = append(text, "Skipped files: "+strings.Join(skipped, ", ")+".")
	}
	draft.Text = strings.Join(text, "\n\n")
	return draft
}

func readSharedFile(path string, remaining int64) ([]byte, bool) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // NSGo supplies a path to its private share cache.
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, remaining))
	if err != nil {
		return data, false
	}
	// NSGo gives us cache copies. Do not attach a partial file if a copy changes.
	after, err := file.Stat()
	return data, err == nil && int64(len(data)) == after.Size()
}

func playHostHaptic(cx *core.Scope, name string) {
	if platform := cx.Env().OS(); platform != core.OSIOS && platform != core.OSAndroid {
		return
	}
	var effect mobile.Haptic
	switch name {
	case "selection":
		effect = mobile.HapticSelection
	case "light":
		effect = mobile.HapticLight
	case "medium":
		effect = mobile.HapticMedium
	case "success":
		effect = mobile.HapticSuccess
	case "warning":
		effect = mobile.HapticWarning
	case "error":
		effect = mobile.HapticError
	default:
		return
	}
	mobile.PlayHaptic(cx, effect)
}
