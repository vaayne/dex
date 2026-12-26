//go:build !js

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/mobile"
)

func TestUserReceivesOnlyFilesWithinShareBudget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := func(name string, size int64) mobile.SharedItem {
		t.Helper()
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		return mobile.SharedItem{Path: path, Name: name, MIME: "application/pdf"}
	}

	first := file("first.pdf", 6<<20)
	second := file("second.pdf", 4<<20)
	over := file("too-large.pdf", 1)
	batch := readSharedDraft([]mobile.SharedItem{{Text: "https://example.com"}, first, second, over})
	if len(batch.Files) != 2 || len(batch.Files[0].Data)+len(batch.Files[1].Data) != 10<<20 ||
		!strings.Contains(batch.Text, "https://example.com") || !strings.Contains(batch.Text, "too-large.pdf") {
		t.Fatalf("unexpected share: %d files, text %q", len(batch.Files), batch.Text)
	}

	items := make([]mobile.SharedItem, 10, 11)
	for i := range items {
		items[i] = over
	}
	batch = readSharedDraft(append(items, file("eleventh.pdf", 1)))
	if len(batch.Files) != 10 || !strings.Contains(batch.Text, "eleventh.pdf") {
		t.Fatalf("unexpected share: %d files, text %q", len(batch.Files), batch.Text)
	}
}
