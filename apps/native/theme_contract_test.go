package main

import (
	"testing"

	tokens "github.com/recally-io/dex/apps/native/internal/theme"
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
