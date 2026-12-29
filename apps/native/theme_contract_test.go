package main

import (
	"math"
	"testing"

	tokens "github.com/vaayne/dex/apps/native/internal/theme"
)

func TestTouchThemeMeetsDesignContract(t *testing.T) {
	sizes := tokens.Touch()
	if sizes.Target < 44 {
		t.Fatalf("touch target %v, want >= 44", sizes.Target)
	}
	if sizes.RowMin < 52 {
		t.Fatalf("row minimum %v, want >= 52", sizes.RowMin)
	}
	if sizes.FieldHeight < 40 {
		t.Fatalf("field height %v, want >= 40", sizes.FieldHeight)
	}
	if sizes.Body < 16 {
		t.Fatalf("body size %v, want >= 16", sizes.Body)
	}
}

func TestConcentricRadiusTiersMeetDesignContract(t *testing.T) {
	pointer := tokens.Pointer()
	if pointer.RadiusRow != 6 || pointer.RadiusField != 8 || pointer.RadiusGroup != 12 || pointer.RadiusPill != 999 {
		t.Fatalf("pointer radii = (%v, %v, %v, %v), want (6, 8, 12, 999)",
			pointer.RadiusRow, pointer.RadiusField, pointer.RadiusGroup, pointer.RadiusPill)
	}
	touch := tokens.Touch()
	if touch.RadiusRow != 10 || touch.RadiusField != 12 || touch.RadiusGroup != 16 || touch.RadiusPill != 999 {
		t.Fatalf("touch radii = (%v, %v, %v, %v), want (10, 12, 16, 999)",
			touch.RadiusRow, touch.RadiusField, touch.RadiusGroup, touch.RadiusPill)
	}
}

func TestUserCanReadNativeThemeColors(t *testing.T) {
	t.Parallel()
	luminance := func(color uint32) float64 {
		var sum float64
		for i, weight := range [...]float64{0.2126, 0.7152, 0.0722} {
			channel := float64((color>>(16-8*i))&0xff) / 255
			if channel <= 0.04045 {
				channel /= 12.92
			} else {
				channel = math.Pow((channel+0.055)/1.055, 2.4)
			}
			sum += channel * weight
		}
		return sum
	}

	for _, theme := range []struct {
		name   string
		colors tokens.Colors
	}{
		{"light", tokens.Light()},
		{"dark", tokens.Dark()},
	} {
		t.Run(theme.name, func(t *testing.T) {
			c := theme.colors
			for _, pair := range []struct {
				name   string
				fg, bg uint32
			}{
				{"Foreground/Card", c.Foreground, c.Card},
				{"MutedForeground/Background", c.MutedForeground, c.Background},
				{"PrimaryForeground/Primary", c.PrimaryForeground, c.Primary},
				{"PrimaryForeground/PrimaryHover", c.PrimaryForeground, c.PrimaryHover},
				{"PrimaryForeground/PrimaryPressed", c.PrimaryForeground, c.PrimaryPressed},
			} {
				fg, bg := luminance(pair.fg), luminance(pair.bg)
				ratio := (max(fg, bg) + 0.05) / (min(fg, bg) + 0.05)
				if ratio < 4.5 {
					t.Errorf("%s contrast %.3f:1, want >= 4.5:1", pair.name, ratio)
				}
			}
		})
	}
}
