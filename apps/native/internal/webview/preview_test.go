package webview

import "testing"

func TestUserSeesOnlyTheVisiblePartOfTheNativePreview(t *testing.T) {
	t.Parallel()
	frame := PreviewRect{X: -10, Y: -30, Width: 200, Height: 240}
	clip := PreviewRect{Y: 20, Width: 160, Height: 100}
	for _, tc := range []struct {
		name          string
		flipped       bool
		visible, page PreviewRect
	}{
		{"UIKit", true, PreviewRect{0, 20, 150, 90}, PreviewRect{-10, -50, 200, 240}},
		{"AppKit", false, PreviewRect{0, 0, 150, 90}, PreviewRect{-10, -100, 200, 240}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			visible, page, ok := previewLayout(frame, &clip, 150, 110, tc.flipped)
			if !ok || visible != tc.visible || page != tc.page {
				t.Fatalf("visible=%+v page=%+v ok=%v", visible, page, ok)
			}
			if _, _, ok := previewLayout(frame, nil, 150, 110, tc.flipped); ok {
				t.Fatal("an offscreen or covered preview intercepts input")
			}
		})
	}
}

func TestUserCanPreviewHTMLOnlyOnIOSWithTheFilePickerVeto(t *testing.T) {
	t.Parallel()
	for version, want := range map[string]bool{
		"17.7.2": false, "18.0": false, "18.3.2": false, "18.4": true, "18.4.1": true, "26.5": true,
		"": false, "26": false, "26.unknown": false, "26.5.beta": false,
	} {
		if got := iosPreviewSupported(version); got != want {
			t.Errorf("iOS %q capability = %t, want %t", version, got, want)
		}
	}
}
