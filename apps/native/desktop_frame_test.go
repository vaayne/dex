//go:build !js

package main

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUserRestoresMacWindowWithinTheAvailableDisplay(t *testing.T) {
	t.Parallel()
	if nsgotest.Target() != "" {
		t.Skip("This test supplies the display layout through the headless host.")
	}
	primary := core.DisplayInfo{
		Main: true, VisibleFrame: core.Bounds{Origin: core.Point{Y: 24}, Size: core.Size{Width: 1440, Height: 850}},
	}
	secondary := core.DisplayInfo{
		VisibleFrame: core.Bounds{Origin: core.Point{X: 1440, Y: 24}, Size: core.Size{Width: 1000, Height: 700}},
	}
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Displays: []core.DisplayInfo{primary, secondary}}

	frame := core.WindowFrame{X: 1600, Y: 90, Width: 850, Height: 580, Move: true}
	var storage core.Storage
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		storage = cx.Storage()
		setupMacDesktop(cx, func() bool { return false }, func(string) {}, func() {}, func() {})
		return core.View{}
	}, nsgotest.Environment(env))
	for _, w := range app.Window {
		if w.Action == nsgotest.WindowSetFrame {
			t.Fatalf("first launch placed the window at %+v, want the default", w.Frame)
		}
	}
	env.WindowFrame = frame
	app.SetEnvironment(env)
	env.WindowFrame = core.WindowFrame{X: 1440, Y: 24, Width: 1000, Height: 700, Move: true}
	env.Maximized = true
	app.SetEnvironment(env)
	app.ClickTrayIndex(0, core.MouseButtonRight)
	app.ChoosePopup("Quit Dex")
	saved, ok := storage.GetItem("dex.macWindowFrame")
	if !ok {
		t.Fatal("quitting Dex did not save the last ordinary window frame")
	}

	for _, tc := range []struct {
		name     string
		displays []core.DisplayInfo
		want     core.WindowFrame
		saved    string
	}{
		{"partly outside the second display", []core.DisplayInfo{primary, secondary},
			core.WindowFrame{X: 1590, Y: 90, Width: 850, Height: 580, Move: true}, saved},
		{"after the second display is disconnected", []core.DisplayInfo{primary},
			core.WindowFrame{X: 295, Y: 159, Width: 850, Height: 580, Move: true}, saved},
		{"on a larger second display", []core.DisplayInfo{primary, {
			VisibleFrame: core.Bounds{Origin: core.Point{X: 1440, Y: 24}, Size: core.Size{Width: 1100, Height: 700}},
		}}, frame, saved},
		{"after the second display becomes too narrow", []core.DisplayInfo{primary, {
			VisibleFrame: core.Bounds{Origin: core.Point{X: 1440, Y: 24}, Size: core.Size{Width: 720, Height: 1200}},
		}}, core.WindowFrame{X: 295, Y: 159, Width: 850, Height: 580, Move: true}, saved},
		{"with a saved frame below the minimum near the right and bottom edges", []core.DisplayInfo{primary},
			core.WindowFrame{X: 680, Y: 354, Width: 760, Height: 520, Move: true},
			`{"X":1340,"Y":794,"Width":100,"Height":80,"Move":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env.Displays = tc.displays
			env.WindowFrame = core.WindowFrame{}
			env.Maximized = false
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				if err := cx.Storage().SetItem("dex.macWindowFrame", tc.saved); err != nil {
					t.Fatal(err)
				}
				setupMacDesktop(cx, func() bool { return false }, func(string) {}, func() {}, func() {})
				return core.View{}
			}, nsgotest.Environment(env))
			index := slices.IndexFunc(app.Window, func(w nsgotest.WindowRequest) bool {
				return w.Action == nsgotest.WindowSetFrame
			})
			if index < 0 {
				t.Fatalf("no restored main window frame, want %+v", tc.want)
			}
			if got := app.Window[index].Frame; got != tc.want {
				t.Fatalf("restored main window frame = %+v, want %+v", got, tc.want)
			}
		})
	}
}
