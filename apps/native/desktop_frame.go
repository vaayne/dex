//go:build !js

package main

import (
	"encoding/json/v2"
	"log/slog"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

const macWindowFrameKey = "dex.macWindowFrame"

func rememberMacWindowFrame(cx *core.Scope, w *core.Window) {
	store := cx.Storage()
	var lastNormal core.WindowFrame
	var restore bool
	if encoded, ok := store.GetItem(macWindowFrameKey); ok {
		restore = json.Unmarshal([]byte(encoded), &lastNormal) == nil && normalMacWindowFrame(lastNormal)
	}

	cx.Effect(func() {
		frame := w.Frame()
		ordinary := !desktop.Maximized(cx) && !desktop.FullScreen(cx)
		if restore {
			frame, ok := macWindowFrameOnDisplay(lastNormal, desktop.Monitors(cx))
			if !ok {
				return
			}
			restore = false
			lastNormal = frame
			w.SetFrame(frame)
			return
		}
		// Keep the preceding frame when the user quits from a zoomed or full-screen window.
		if ordinary && normalMacWindowFrame(frame) {
			lastNormal = frame
		}
	})
	desktop.OnQuitRequest(cx, func(*desktop.QuitRequest) {
		if !normalMacWindowFrame(lastNormal) {
			return
		}
		encoded, err := json.Marshal(lastNormal)
		if err == nil {
			err = store.SetItem(macWindowFrameKey, string(encoded))
		}
		if err != nil {
			slog.Warn("Could not save the macOS window frame", "error", err)
		}
	})
}

func normalMacWindowFrame(frame core.WindowFrame) bool {
	return frame.Move && frame.Width > 0 && frame.Height > 0
}

func macWindowFrameOnDisplay(frame core.WindowFrame, displays []core.DisplayInfo) (core.WindowFrame, bool) {
	fitsMinimum := func(display core.DisplayInfo) bool {
		size := display.VisibleFrame.Size
		return size == mainWindowConstraints.Clamp(size)
	}
	hasFittingDisplay := slices.ContainsFunc(displays, fitsMinimum)
	var primary, closest core.Bounds
	var largestOverlap core.Points
	for _, display := range displays {
		area := display.VisibleFrame
		if area.Size.Width <= 0 || area.Size.Height <= 0 || (hasFittingDisplay && !fitsMinimum(display)) {
			continue
		}
		if display.Main || primary.Size.Width == 0 {
			primary = area
		}
		width := min(frame.X+frame.Width, area.Origin.X+area.Size.Width) - max(frame.X, area.Origin.X)
		height := min(frame.Y+frame.Height, area.Origin.Y+area.Size.Height) - max(frame.Y, area.Origin.Y)
		overlap := max(width, 0) * max(height, 0)
		if overlap > largestOverlap {
			largestOverlap, closest = overlap, area
		}
	}
	// Match the host's minimum before positioning so it cannot expand the frame past the screen edge.
	size := mainWindowConstraints.Clamp(core.Size{Width: frame.Width, Height: frame.Height})
	frame.Width, frame.Height = size.Width, size.Height
	if largestOverlap > 0 {
		return frame.Within(closest), true
	}
	if primary.Size.Width == 0 {
		return frame, false
	}
	frame.Move = false
	frame = frame.Within(primary)
	frame.Move = true
	return frame, true
}
